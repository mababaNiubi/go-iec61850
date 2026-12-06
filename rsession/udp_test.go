// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/mababaNiubi/go-iec61850/data"
	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/sv"
)

func loopUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func addr(conn *net.UDPConn) netip.AddrPort { return conn.LocalAddr().(*net.UDPAddr).AddrPort() }

func newWindow(t *testing.T) *ReplayWindow {
	t.Helper()
	w, err := NewReplayWindow(ReplayState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func loopPeer(t *testing.T, kind Service, appID uint16) (*Sender, *Receiver, *net.UDPConn, *ReplayWindow) {
	t.Helper()
	tx, rx := loopUDP(t), loopUDP(t)
	key := Key{ID: 17, Secret: bytes.Repeat([]byte{0x42}, 32)}
	s, err := NewSender(tx, SenderConfig{Remote: addr(rx), Service: kind, APPID: appID, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	w := newWindow(t)
	r, err := NewReceiver(rx, ReceiverConfig{Peer: addr(tx), Service: kind, APPID: appID,
		Keys: []ReceiveKey{{Key: key, Replay: w}}})
	if err != nil {
		t.Fatal(err)
	}
	return s, r, tx, w
}

func sampleGOOSE() goose.PDU {
	return goose.PDU{GoCBRef: "TestLD/LLN0$GO$Events", DataSet: "TestLD/LLN0$ds",
		GoID: "r-goose", ConfRev: 3, StateNumber: 1, TimeAllowedToLive: 100,
		Values: []data.Value{data.Integer(73)}}
}

func TestUDPRejectsBeforeChangingReplay(t *testing.T) {
	s, r, tx, window := loopPeer(t, GOOSE, 0x1001)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	apdu, err := goose.EncodePDU(sampleGOOSE())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SendAPDU(ctx, apdu); err != nil {
		t.Fatal(err)
	}
	received, err := r.Receive(ctx)
	if err != nil || received.Goose == nil || received.Number != 0 {
		t.Fatalf("first receive: %+v, %v", received, err)
	}
	initial := window.Snapshot()
	header := received.Header
	header.Number = 40000
	encodeFrom := func(h Header, body, secret []byte) []byte {
		t.Helper()
		out, err := Encode(Packet{Header: h, APDU: body}, secret)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	sendBad := func(sock *net.UDPConn, packet []byte, cause error) {
		t.Helper()
		if _, err := sock.WriteToUDPAddrPort(packet, s.cfg.Remote); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Receive(ctx); !errors.Is(err, cause) {
			t.Fatalf("rejection %v, want %v", err, cause)
		}
		if got := window.Snapshot(); got != initial {
			t.Fatalf("rejected packet updated replay state: %+v", got)
		}
	}
	sendBad(loopUDP(t), encodeFrom(header, apdu, s.cfg.Key.Secret), ErrRoute)
	sendBad(tx, encodeFrom(header, apdu, bytes.Repeat([]byte{0x41}, 32)), ErrAuthentication)
	sendBad(tx, encodeFrom(header, []byte{0x61, 0}, s.cfg.Key.Secret), ErrMalformed)
	simulation := header
	simulation.Simulation = true
	sendBad(tx, encodeFrom(simulation, apdu, s.cfg.Key.Secret), ErrSimulation)
	unknown := header
	unknown.KeyID++
	sendBad(tx, encodeFrom(unknown, apdu, s.cfg.Key.Secret), ErrKeyUnavailable)
	sendBad(tx, encodeFrom(received.Header, apdu, s.cfg.Key.Secret), ErrReplay)
	sendBad(tx, bytes.Repeat([]byte{0x42}, r.cfg.MaxDatagram+1), ErrSize)
	if err = s.SendAPDU(ctx, apdu); err != nil {
		t.Fatal(err)
	}
	received, err = r.Receive(ctx)
	if err != nil || received.Number != 1 {
		t.Fatalf("valid low number after rejected high number: %+v, %v", received, err)
	}
}

func TestReplayRestoreOutOfOrderAndWrap(t *testing.T) {
	ctx := context.Background()
	stored := ReplayState{}
	w, err := NewReplayWindow(ReplayState{}, func(_ context.Context, state ReplayState) error {
		stored = state
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []uint32{90, 93, 91} {
		if err = w.accept(ctx, number); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := NewReplayWindow(stored, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []uint32{93, 91, 29} {
		if err = restored.accept(ctx, number); !errors.Is(err, ErrReplay) {
			t.Fatalf("accepted duplicate or old sequence %d: %v", number, err)
		}
	}
	for _, number := range []uint32{92, math.MaxUint32} {
		if err = restored.accept(ctx, number); err != nil {
			t.Fatal(err)
		}
	}
	if err = restored.accept(ctx, 0); !errors.Is(err, ErrReplay) {
		t.Fatalf("accepted wrap under the old key: %v", err)
	}
	badStore, err := NewReplayWindow(stored, func(context.Context, ReplayState) error {
		return errors.New("checkpoint unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = badStore.accept(ctx, 94); err == nil || badStore.Snapshot() != stored {
		t.Fatal("failed checkpoint advanced the replay window")
	}
}

func TestSendCheckpointAndReadCancellation(t *testing.T) {
	tx, rx := loopUDP(t), loopUDP(t)
	key := Key{ID: 4, Secret: bytes.Repeat([]byte{0x47}, 32)}
	var next uint64
	s, err := NewSender(tx, SenderConfig{Remote: addr(rx), Service: GOOSE, Key: key,
		FirstSequence: math.MaxUint32, SaveNext: func(_ context.Context, n uint64) error { next = n; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err = s.SendGOOSE(ctx, sampleGOOSE()); err != nil || next != math.MaxUint32+1 {
		t.Fatalf("last send: next=%d, %v", next, err)
	}
	if err = s.SendGOOSE(ctx, sampleGOOSE()); !errors.Is(err, ErrSequenceExhausted) {
		t.Fatalf("send wrapped its number: %v", err)
	}
	r, err := NewReceiver(rx, ReceiverConfig{Peer: addr(tx), Service: GOOSE,
		Keys: []ReceiveKey{{Key: key, Replay: newWindow(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := r.Receive(ctx); err != nil || v.Number != math.MaxUint32 {
		t.Fatalf("received last number %+v: %v", v, err)
	}
	readCtx, stop := context.WithCancel(ctx)
	read := make(chan error, 1)
	go func() { _, err := r.Receive(readCtx); read <- err }()
	stop()
	if err := <-read; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read returned %v", err)
	}
	// A cancelled read must release the socket and leave no stale deadline.
	second, err := NewSender(tx, SenderConfig{Remote: addr(rx), Service: GOOSE,
		Key: Key{ID: key.ID, Secret: key.Secret}, FirstSequence: 0})
	if err != nil {
		t.Fatal(err)
	}
	// Use a new receive key epoch in production. This fixture sends the old
	// number deliberately to confirm the retained window is still active.
	if err = second.SendGOOSE(ctx, sampleGOOSE()); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Receive(ctx); !errors.Is(err, ErrReplay) {
		t.Fatalf("read deadline or replay state lost after cancellation: %v", err)
	}
}

func TestKeyRotationKeepsApplicationState(t *testing.T) {
	tx, rx := loopUDP(t), loopUDP(t)
	oldKey := Key{ID: 17, Secret: bytes.Repeat([]byte{0x42}, 32)}
	newKey := Key{ID: 18, Secret: bytes.Repeat([]byte{0x43}, 32)}
	expired := Key{ID: 19, Secret: bytes.Repeat([]byte{0x44}, 32), ValidUntil: time.Now().Add(-time.Hour)}
	oldWindow, newWindow, expiredWindow := newWindow(t), newWindow(t), newWindow(t)
	s, err := NewSender(tx, SenderConfig{Remote: addr(rx), Service: GOOSE, APPID: 0x1001, Key: oldKey,
		FirstSequence: 33, KeyTime: 10, NextKeyTime: 15})
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReceiver(rx, ReceiverConfig{Peer: addr(tx), Service: GOOSE, APPID: 0x1001,
		Keys: []ReceiveKey{{oldKey, oldWindow}, {newKey, newWindow}, {expired, expiredWindow}}})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := s.NewGOOSEPublisher(goose.PDUPublisherConfig{PDU: sampleGOOSE()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := s.RotateKey(ctx, expired, nil); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("activate expired key: %v", err)
	}
	if err := pub.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := r.Read(ctx)
	if err != nil || first.KeyID != oldKey.ID || first.Number != 33 || first.Goose.SequenceNumber != 0 {
		t.Fatalf("old epoch: %+v, %v", first, err)
	}
	var checkpoint uint64
	if err := s.RotateKey(ctx, newKey, func(_ context.Context, next uint64) error {
		checkpoint = next
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RotateKey(ctx, oldKey, nil); !errors.Is(err, ErrKeyReuse) {
		t.Fatalf("reuse old key ID: %v", err)
	}
	if err := pub.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	second, err := r.Read(ctx)
	if err != nil || second.KeyID != newKey.ID || second.Number != 0 || second.KeyTime != 0 ||
		second.Goose.StateNumber != first.Goose.StateNumber || second.Goose.SequenceNumber != 1 || checkpoint != 1 {
		t.Fatalf("new epoch: %+v, checkpoint=%d, %v", second, checkpoint, err)
	}
	if oldWindow.Snapshot().Highest != 33 || newWindow.Snapshot() != (ReplayState{Bitmap: 1}) {
		t.Fatal("rotation changed the previous replay window")
	}
	apdu, err := goose.EncodePDU(sampleGOOSE())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Encode(Packet{Header: Header{Service: GOOSE, KeyID: expired.ID, APPID: 0x1001}, APDU: apdu}, expired.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.WriteToUDPAddrPort(raw, addr(rx)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Receive(ctx); !errors.Is(err, ErrKeyUnavailable) || expiredWindow.Snapshot() != (ReplayState{}) {
		t.Fatalf("receive under expired key: %v", err)
	}
}

func TestGOOSEPublisherAndSubscriberOverUDP(t *testing.T) {
	s, r, _, _ := loopPeer(t, GOOSE, 0x1001)
	initial := sampleGOOSE()
	pub, err := s.NewGOOSEPublisher(goose.PDUPublisherConfig{PDU: initial, MinTime: 10 * time.Millisecond, MaxTime: 60 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := goose.NewPDUSubscriber(goose.SubscriptionConfig{GoCBRef: initial.GoCBRef, DataSet: initial.DataSet, ConfRev: initial.ConfRev})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	done := make(chan error, 1)
	go func() { done <- r.RunGOOSE(ctx, sub) }()
	defer func() { cancel(); <-done }()
	if err := pub.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-sub.Events():
		if e.Kind == goose.Expired || e.Frame.PDU.StateNumber != 1 || e.Frame.PDU.SequenceNumber != 0 ||
			!e.Frame.PDU.Values[0].Equal(data.Integer(73)) {
			t.Fatalf("unexpected GOOSE event %+v", e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if changed, err := pub.Update([]data.Value{data.Integer(74)}); err != nil || !changed {
		t.Fatalf("update: %t, %v", changed, err)
	}
	if err := pub.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-sub.Events():
		if e.Kind == goose.Expired || e.Frame.PDU.StateNumber != 2 || !e.Frame.PDU.Values[0].Equal(data.Integer(74)) {
			t.Fatalf("unexpected change event %+v", e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case e := <-sub.Events():
		if e.Kind != goose.Expired {
			t.Fatalf("expected TAL expiry, got %+v", e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestSVPublisherAndSubscriberOverUDP(t *testing.T) {
	s, r, _, _ := loopPeer(t, SV, 0x4001)
	asdu := func(count uint16, value uint32) sv.ASDU {
		return sv.ASDU{SVID: "TestSV", SampleCount: count, ConfRev: 3, SampleSync: 2,
			Data: binary.BigEndian.AppendUint32(nil, value)}
	}
	pdu := sv.PDU{ASDUs: []sv.ASDU{asdu(16, 735), asdu(17, 736)}}
	pub, err := s.NewSVPublisher(sv.PDUPublisherConfig{PDU: pdu, CounterModulus: 80})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := sv.NewPDUSubscriber(sv.SubscriptionConfig{SVID: "TestSV", ConfRev: 3,
		DataLength: 4, CounterModulus: 80, RequireGlobalSync: true, Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	done := make(chan error, 1)
	go func() { done <- r.RunSV(ctx, sub) }()
	defer func() { cancel(); <-done }()
	for i := 0; i < 2; i++ {
		if err := pub.Publish(ctx); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 2; j++ {
			select {
			case e := <-sub.Events():
				if e.ASDU.SampleCount != uint16(16+i*2+j) ||
					!bytes.Equal(e.ASDU.Data, binary.BigEndian.AppendUint32(nil, uint32(735+j))) {
					t.Fatalf("unexpected sample %+v", e)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
}

// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/sv"
)

var (
	ErrRoute             = errors.New("rsession: datagram does not match the configured peer or stream")
	ErrKeyUnavailable    = errors.New("rsession: key is unknown or outside its validity period")
	ErrKeyReuse          = errors.New("rsession: key ID already used by this sender")
	ErrSimulation        = errors.New("rsession: simulation traffic discarded")
	ErrSequenceExhausted = errors.New("rsession: sequence exhausted; rotate the key")
)

// Key identifies a locally provisioned HMAC key. Secret is copied by endpoint
// constructors. ValidFrom is inclusive and ValidUntil is exclusive; a zero
// timestamp leaves that end of the interval open.
type Key struct {
	ID                    uint32
	Secret                []byte
	ValidFrom, ValidUntil time.Time
}

func (k Key) active(now time.Time) bool {
	return (k.ValidFrom.IsZero() || !now.Before(k.ValidFrom)) &&
		(k.ValidUntil.IsZero() || now.Before(k.ValidUntil))
}

func (k Key) clone() (Key, error) {
	if k.ID == 0 {
		return Key{}, fmt.Errorf("rsession: key ID must be nonzero")
	}
	if err := validateSecret(k.Secret); err != nil {
		return Key{}, err
	}
	if !k.ValidFrom.IsZero() && !k.ValidUntil.IsZero() && !k.ValidFrom.Before(k.ValidUntil) {
		return Key{}, fmt.Errorf("rsession: empty key validity interval")
	}
	k.Secret = bytes.Clone(k.Secret)
	return k, nil
}

// SenderConfig selects a destination, one stream and an active key. Simulation
// marks every datagram. Set MaxDatagram to the usable UDP payload size on the
// path. Zero selects DefaultMaxDatagramSize. KeyTime and NextKeyTime are
// informational wire fields and default to zero.
type SenderConfig struct {
	Remote      netip.AddrPort
	Service     Service
	APPID       uint16
	Key         Key
	KeyTime     uint32
	NextKeyTime int16
	LengthMode  LengthMode
	Simulation  bool
	MaxDatagram int
	// FirstSequence is zero for a fresh key. Restore the saved next number
	// when reopening a sender with the existing key. MaxUint32+1 is exhausted.
	FirstSequence uint64
	// SaveNext optionally commits the next sequence before sending. The
	// callback must not reenter the sender.
	SaveNext func(context.Context, uint64) error
}

// Sender serializes authenticated writes to a stream. The caller owns conn
// and must give this sender exclusive use of its write deadline. One sender
// owns the sequence space of its sender/key combination.
type Sender struct {
	conn     *net.UDPConn
	cfg      SenderConfig
	next     uint64 // protected by gate
	gate     chan struct{}
	usedKeys map[uint32]struct{} // protected by gate
}

func datagramLimit(limit int) (int, error) {
	if limit == 0 {
		return DefaultMaxDatagramSize, nil
	}
	if limit <= wireOverhead || limit > MaxDatagramSize {
		return 0, fmt.Errorf("rsession: invalid UDP payload budget")
	}
	return limit, nil
}

// NewSender validates configuration without opening a socket. Supply an
// unconnected UDP socket, such as one returned by net.ListenUDP.
func NewSender(conn *net.UDPConn, cfg SenderConfig) (*Sender, error) {
	if conn == nil || conn.RemoteAddr() != nil || !cfg.Remote.IsValid() ||
		cfg.Remote.Addr().IsUnspecified() || cfg.Remote.Port() == 0 {
		return nil, fmt.Errorf("rsession: sender needs an unconnected UDP socket and a destination")
	}
	if !validService(cfg.Service) || cfg.LengthMode > LengthWithField {
		return nil, ErrProfile
	}
	if cfg.FirstSequence > math.MaxUint32+1 {
		return nil, ErrSequenceExhausted
	}
	var err error
	if cfg.MaxDatagram, err = datagramLimit(cfg.MaxDatagram); err != nil {
		return nil, err
	}
	if cfg.Key, err = cfg.Key.clone(); err != nil {
		return nil, err
	}
	return &Sender{
		conn: conn, cfg: cfg, next: cfg.FirstSequence, gate: make(chan struct{}, 1),
		usedKeys: map[uint32]struct{}{cfg.Key.ID: {}},
	}, nil
}

// RotateKey activates a fresh key with a new ID and starts its sequence at
// zero. Provision the key on receivers first. Existing publishers keep
// their application counters. The new key must already be locally valid.
// KeyTime and NextKeyTime are reset to zero, and saveNext replaces SaveNext.
// Use NewSender to restore a previously used key and its sequence checkpoint.
func (s *Sender) RotateKey(ctx context.Context, key Key, saveNext func(context.Context, uint64) error) error {
	key, err := key.clone()
	if err != nil {
		return err
	}
	if err := enter(ctx, s.gate); err != nil {
		return err
	}
	defer func() { <-s.gate }()
	if _, used := s.usedKeys[key.ID]; used {
		return ErrKeyReuse
	}
	if !key.active(time.Now()) {
		return ErrKeyUnavailable
	}
	s.usedKeys[key.ID] = struct{}{}
	s.cfg.Key, s.cfg.SaveNext = key, saveNext
	s.cfg.KeyTime, s.cfg.NextKeyTime, s.next = 0, 0, 0
	return nil
}

// SendAPDU writes one previously encoded application PDU. For typed values
// use SendGOOSE or SendSV. A sequence is consumed before attempting the write,
// because even an unsuccessful write can have an uncertain outcome.
func (s *Sender) SendAPDU(ctx context.Context, apdu []byte) error {
	return s.send(ctx, apdu, s.cfg.Simulation)
}

// SendGOOSE encodes and writes one GOOSE application PDU.
func (s *Sender) SendGOOSE(ctx context.Context, pdu goose.PDU) error {
	if s.cfg.Service != GOOSE {
		return ErrRoute
	}
	b, err := goose.EncodePDU(pdu)
	if err != nil {
		return err
	}
	return s.send(ctx, b, s.cfg.Simulation || pdu.Simulation)
}

// SendSV encodes and writes one Sampled Values application PDU.
func (s *Sender) SendSV(ctx context.Context, pdu sv.PDU) error {
	if s.cfg.Service != SV {
		return ErrRoute
	}
	if pdu.Security != nil {
		return ErrProfile
	}
	b, err := sv.EncodePDU(pdu)
	if err != nil {
		return err
	}
	return s.SendAPDU(ctx, b)
}

func (s *Sender) send(ctx context.Context, apdu []byte, simulation bool) error {
	if len(apdu) == 0 {
		return ErrMalformed
	}
	if len(apdu) > s.cfg.MaxDatagram-wireOverhead {
		return ErrSize
	}
	if err := enter(ctx, s.gate); err != nil {
		return err
	}
	defer func() { <-s.gate }()
	if !s.cfg.Key.active(time.Now()) {
		return ErrKeyUnavailable
	}
	if s.next > math.MaxUint32 {
		return ErrSequenceExhausted
	}
	if s.cfg.SaveNext != nil {
		if err := s.cfg.SaveNext(ctx, s.next+1); err != nil {
			return fmt.Errorf("rsession: save next sequence: %w", err)
		}
	}
	number := uint32(s.next)
	s.next++
	packet := Packet{Header: Header{
		Service: s.cfg.Service, Number: number, KeyID: s.cfg.Key.ID,
		KeyTime: s.cfg.KeyTime, NextKeyTime: s.cfg.NextKeyTime, APPID: s.cfg.APPID,
		Simulation: simulation, LengthMode: s.cfg.LengthMode,
	}, APDU: apdu}
	payload := encode(packet, s.cfg.Key.Secret)
	finish, err := armDeadline(ctx, s.conn.SetWriteDeadline)
	if err != nil {
		return err
	}
	defer finish()
	_, err = s.conn.WriteToUDPAddrPort(payload, s.cfg.Remote)
	return udpIOError(ctx, err)
}

// ReceiveKey binds local key material to its sender-specific replay window.
// During a key change, provision both keys with distinct windows and explicit
// validity intervals as needed.
type ReceiveKey struct {
	Key
	Replay *ReplayWindow
}

// ReceiverConfig pins one peer and stream. The peer IP is required. A zero
// peer port accepts any source port at that IP. MaxDatagram zero selects
// DefaultMaxDatagramSize. OnReject observes discarded input in Read.
type ReceiverConfig struct {
	Peer            netip.AddrPort
	Service         Service
	APPID           uint16
	Keys            []ReceiveKey
	AllowSimulation bool
	MaxDatagram     int
	OnReject        func(*DatagramError)
}

// DatagramError reports discarded input. Its cause is available through
// errors.Is. Rejected packets do not update the replay or subscriber state.
type DatagramError struct {
	Peer netip.AddrPort
	Err  error
}

func (e *DatagramError) Error() string { return fmt.Sprintf("rsession: %s: %v", e.Peer, e.Err) }
func (e *DatagramError) Unwrap() error { return e.Err }

// Received contains authenticated application data. Exactly one of Goose
// and Samples is non-nil, and its data belongs to the caller.
type Received struct {
	Header
	Peer    netip.AddrPort
	Goose   *goose.PDU
	Samples *sv.PDU
}

// Receiver handles one configured peer and stream. The caller owns conn
// and must give this receiver exclusive use of its read deadline.
type Receiver struct {
	conn   *net.UDPConn
	cfg    ReceiverConfig
	keys   map[uint32]ReceiveKey
	buffer []byte
	gate   chan struct{}
}

// NewReceiver validates the configured keys and replay windows. It opens
// no sockets. Reopening a stream with the same key requires its existing
// replay window or a restored checkpoint.
func NewReceiver(conn *net.UDPConn, cfg ReceiverConfig) (*Receiver, error) {
	if conn == nil || !cfg.Peer.IsValid() || cfg.Peer.Addr().IsUnspecified() || cfg.Peer.Addr().IsMulticast() {
		return nil, fmt.Errorf("rsession: receiver needs a UDP socket and a unicast peer IP")
	}
	if !validService(cfg.Service) {
		return nil, ErrProfile
	}
	var err error
	if cfg.MaxDatagram, err = datagramLimit(cfg.MaxDatagram); err != nil {
		return nil, err
	}
	if len(cfg.Keys) < 1 || len(cfg.Keys) > 8 {
		return nil, fmt.Errorf("rsession: receiver requires 1–8 keys")
	}
	keys := make(map[uint32]ReceiveKey, len(cfg.Keys))
	windows := make(map[*ReplayWindow]bool, len(cfg.Keys))
	for _, entry := range cfg.Keys {
		key, err := entry.Key.clone()
		if err != nil {
			return nil, err
		}
		if _, exists := keys[key.ID]; exists || entry.Replay == nil || windows[entry.Replay] {
			return nil, fmt.Errorf("rsession: each receive key needs a distinct ID and replay window")
		}
		keys[key.ID] = ReceiveKey{Key: key, Replay: entry.Replay}
		windows[entry.Replay] = true
	}
	cfg.Keys = nil
	// Read an entire UDP datagram before enforcing the smaller path budget.
	// This also catches oversized input on platforms that truncate a read.
	return &Receiver{conn: conn, cfg: cfg, keys: keys, buffer: make([]byte, 65535), gate: make(chan struct{}, 1)}, nil
}

// Receive reads one datagram. A rejected packet returns *DatagramError
// without affecting the next receive. Socket and context errors are separate.
func (r *Receiver) Receive(ctx context.Context) (Received, error) {
	if err := enter(ctx, r.gate); err != nil {
		return Received{}, err
	}
	defer func() { <-r.gate }()
	finish, err := armDeadline(ctx, r.conn.SetReadDeadline)
	if err != nil {
		return Received{}, err
	}
	n, peer, err := r.conn.ReadFromUDPAddrPort(r.buffer)
	finish()
	if err != nil {
		return Received{}, udpIOError(ctx, err)
	}
	return r.accept(ctx, peer, r.buffer[:n])
}

func (r *Receiver) accept(ctx context.Context, peer netip.AddrPort, raw []byte) (Received, error) {
	reject := func(err error) (Received, error) {
		return Received{}, &DatagramError{Peer: peer, Err: err}
	}
	if peer.Addr().Unmap() != r.cfg.Peer.Addr().Unmap() ||
		(r.cfg.Peer.Port() != 0 && peer.Port() != r.cfg.Peer.Port()) {
		return reject(ErrRoute)
	}
	if len(raw) > r.cfg.MaxDatagram {
		return reject(ErrSize)
	}
	packet, err := parsePacket(raw)
	if err != nil {
		return reject(err)
	}
	if packet.Service != r.cfg.Service || packet.APPID != r.cfg.APPID {
		return reject(ErrRoute)
	}
	key, found := r.keys[packet.KeyID]
	if !found || !key.active(time.Now()) {
		return reject(ErrKeyUnavailable)
	}
	if err = verify(raw, key.Secret); err != nil {
		return reject(err)
	}
	out := Received{Header: packet.Header, Peer: peer}
	if out.Simulation && !r.cfg.AllowSimulation {
		return reject(ErrSimulation)
	}
	switch packet.Service {
	case GOOSE:
		pdu, err := goose.DecodePDU(packet.APDU)
		if err != nil {
			return reject(fmt.Errorf("%w: %v", ErrMalformed, err))
		}
		if pdu.Simulation && !r.cfg.AllowSimulation {
			return reject(ErrSimulation)
		}
		out.Goose = &pdu
	case SV:
		pdu, err := sv.DecodePDU(packet.APDU)
		if err != nil {
			return reject(fmt.Errorf("%w: %v", ErrMalformed, err))
		}
		if pdu.Security != nil {
			return reject(ErrProfile)
		}
		out.Samples = &pdu
	}
	if err := key.Replay.accept(ctx, out.Number); err != nil {
		if errors.Is(err, ErrReplay) {
			return reject(err)
		}
		return Received{}, err
	}
	return out, nil
}

// Read skips rejected datagrams until it can return authenticated data, a
// socket failure or cancellation. OnReject runs synchronously after a read.
func (r *Receiver) Read(ctx context.Context) (Received, error) {
	for {
		message, err := r.Receive(ctx)
		var rejected *DatagramError
		if !errors.As(err, &rejected) {
			return message, err
		}
		if r.cfg.OnReject != nil {
			r.cfg.OnReject(rejected)
		}
	}
}

func enter(ctx context.Context, gate chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func udpIOError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if deadline, ok := ctx.Deadline(); ok && errors.Is(err, os.ErrDeadlineExceeded) && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return err
}

func armDeadline(ctx context.Context, set func(time.Time) error) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, timed := ctx.Deadline()
	if timed {
		if err := set(deadline); err != nil {
			return nil, err
		}
	}
	if ctx.Done() == nil {
		return func() {}, nil
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = set(time.Now())
		close(done)
	})
	return func() {
		if !stop() {
			<-done
			timed = true
		}
		if timed {
			_ = set(time.Time{})
		}
	}, nil
}

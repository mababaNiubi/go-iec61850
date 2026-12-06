// SPDX-License-Identifier: GPL-3.0-or-later
// Send R-GOOSE status and R-SV current samples over authenticated loopback UDP.
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/mababaNiubi/go-iec61850/data"
	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/rsession"
	"github.com/mababaNiubi/go-iec61850/sv"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := loopback(rsession.GOOSE, 0x1001, func(tx *rsession.Sender, rx *rsession.Receiver) error {
		return breakerStatus(ctx, tx, rx)
	}); err != nil {
		log.Fatal(err)
	}
	if err := loopback(rsession.SV, 0x4001, func(tx *rsession.Sender, rx *rsession.Receiver) error {
		return currentSamples(ctx, tx, rx)
	}); err != nil {
		log.Fatal(err)
	}
}

func loopback(service rsession.Service, appID uint16, run func(*rsession.Sender, *rsession.Receiver) error) error {
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	tx, err := net.ListenUDP("udp4", local)
	if err != nil {
		return err
	}
	defer tx.Close()
	rx, err := net.ListenUDP("udp4", local)
	if err != nil {
		return err
	}
	defer rx.Close() // The application owns and closes both sockets.

	// A fresh lab key makes sequence zero safe on each run. A deployed pair
	// loads the same provisioned key independently on each host.
	key := rsession.Key{ID: 1, Secret: make([]byte, 32)}
	if _, err = rand.Read(key.Secret); err != nil {
		return err
	}
	sender, err := rsession.NewSender(tx, rsession.SenderConfig{
		Remote: rx.LocalAddr().(*net.UDPAddr).AddrPort(), Service: service, APPID: appID, Key: key,
	})
	if err != nil {
		return err
	}
	window, err := rsession.NewReplayWindow(rsession.ReplayState{}, nil)
	if err != nil {
		return err
	}
	receiver, err := rsession.NewReceiver(rx, rsession.ReceiverConfig{
		Peer: tx.LocalAddr().(*net.UDPAddr).AddrPort(), Service: service, APPID: appID,
		Keys: []rsession.ReceiveKey{{Key: key, Replay: window}},
	})
	if err != nil {
		return err
	}
	return run(sender, receiver)
}

func breakerStatus(ctx context.Context, tx *rsession.Sender, rx *rsession.Receiver) error {
	// The publisher and monitor agree on the control block, dataset
	// revision and member types. Replace these with the engineered values.
	initial := goose.PDU{GoCBRef: "BayLD/LLN0$GO$Breaker", DataSet: "BayLD/LLN0$dsBreaker", ConfRev: 1,
		Values: []data.Value{data.Boolean(false)}}
	types := []data.TypeSpec{{Kind: data.KindBoolean}}
	pub, err := tx.NewGOOSEPublisher(goose.PDUPublisherConfig{PDU: initial, Types: types, MinTime: 50 * time.Millisecond})
	if err != nil {
		return err
	}
	sub, err := goose.NewPDUSubscriber(goose.SubscriptionConfig{
		GoCBRef: initial.GoCBRef, DataSet: initial.DataSet, ConfRev: initial.ConfRev, Types: types,
	})
	if err != nil {
		return err
	}
	for _, closed := range []bool{false, true} {
		// Update changes stNum only when the process value changes. For
		// continuous retransmission use pub.Run(ctx).
		if _, err = pub.Update([]data.Value{data.Boolean(closed)}); err != nil {
			return err
		}
		if err = pub.Publish(ctx); err != nil {
			return err
		}
		msg, err := rx.Read(ctx)
		if err != nil {
			return err
		}
		event, err := sub.ProcessPDU(*msg.Goose)
		if err != nil {
			return err
		}
		pdu := event.Frame.PDU
		value, err := pdu.Values[0].Bool()
		if err != nil {
			return err
		}
		fmt.Printf("R-GOOSE spdu=%d stNum=%d sqNum=%d closed=%t\n", msg.Number, pdu.StateNumber, pdu.SequenceNumber, value)
	}
	return nil
}

func currentSamples(ctx context.Context, tx *rsession.Sender, rx *rsession.Receiver) error {
	// These sample counts and values represent two consecutive acquisitions
	// of the same channel. The profile here uses one INT32 and one Quality.
	const id, dataSet, confRev = "BayMU", "BayMU/LLN0$dsCurrent", 1
	pdu := sv.PDU{ASDUs: make([]sv.ASDU, 2)}
	for i, milliamps := range []int32{1250, 1260} {
		raw, err := sv.EncodeInt32Quality([]sv.Int32Quality{{Value: milliamps}})
		if err != nil {
			return err
		}
		pdu.ASDUs[i] = sv.ASDU{SVID: id, DataSet: dataSet, ConfRev: confRev, SampleCount: uint16(i), Data: raw}
	}
	sub, err := sv.NewPDUSubscriber(sv.SubscriptionConfig{
		SVID: id, DataSet: dataSet, ConfRev: confRev, DataLength: 8, CounterModulus: 4000,
		AllowUnsynchronized: true, // The local demo has no external sample clock.
	})
	if err != nil {
		return err
	}
	if err = tx.SendSV(ctx, pdu); err != nil {
		return err
	}
	msg, err := rx.Read(ctx)
	if err != nil {
		return err
	}
	events, err := sub.ProcessPDU(*msg.Samples)
	if err != nil {
		return err
	}
	for _, event := range events {
		values, err := sv.DecodeInt32Quality(event.ASDU.Data)
		if err != nil {
			return err
		}
		fmt.Printf("R-SV spdu=%d svID=%s smpCnt=%d current=%d mA quality=%#x\n",
			msg.Number, event.ASDU.SVID, event.ASDU.SampleCount, values[0].Value, values[0].Quality)
	}
	return nil
}

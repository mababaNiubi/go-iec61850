// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/mababaNiubi/go-iec61850/sv"
)

// The live test sends only to an administratively scoped group with TTL 1.
// It requires the operator to select an interface and its IPv4 address.
func TestIPv4MulticastOnInterface(t *testing.T) {
	name, ip := os.Getenv("RSESSION_MULTICAST_IF"), os.Getenv("RSESSION_MULTICAST_IP")
	if name == "" && ip == "" {
		t.Skip("set RSESSION_MULTICAST_IF and RSESSION_MULTICAST_IP to an isolated test interface")
	}
	iface, err := net.InterfaceByName(name)
	if err != nil {
		t.Fatal(err)
	}
	localIP, err := netip.ParseAddr(ip)
	if err != nil || !localIP.Is4() {
		t.Fatal("RSESSION_MULTICAST_IP must be the interface's IPv4 address")
	}
	reservation := loopUDP(t)
	group := netip.AddrPortFrom(netip.MustParseAddr("239.255.90.5"), addr(reservation).Port())
	reservation.Close()

	rx, err := ListenMulticast(group, iface)
	if err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	tx, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(localIP, 0)))
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	if err := ConfigureMulticast(tx, localIP, 1); err != nil {
		t.Fatal(err)
	}
	key := Key{ID: 17, Secret: bytes.Repeat([]byte{0x5a}, 32)}
	for _, service := range []Service{GOOSE, SV} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		appID := uint16(0x1001)
		if service == SV {
			appID = 0x4001
		}
		sender, err := NewSender(tx, SenderConfig{Remote: group, Service: service, APPID: appID, Key: key})
		if err != nil {
			t.Fatal(err)
		}
		receiver, err := NewReceiver(rx, ReceiverConfig{Peer: addr(tx), Service: service, APPID: appID,
			Keys: []ReceiveKey{{Key: key, Replay: newWindow(t)}}})
		if err != nil {
			t.Fatal(err)
		}
		switch service {
		case GOOSE:
			err = sender.SendGOOSE(ctx, sampleGOOSE())
		case SV:
			err = sender.SendSV(ctx, sv.PDU{ASDUs: []sv.ASDU{{SVID: "TestSV", ConfRev: 3, Data: []byte{1}}}})
		}
		if err != nil {
			t.Fatal(err)
		}
		if got, err := receiver.Read(ctx); err != nil || got.Service != service || got.Peer != addr(tx) || got.KeyID != key.ID {
			t.Fatalf("multicast service %#x: %+v, %v", service, got, err)
		}
	}
}

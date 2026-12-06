// SPDX-License-Identifier: GPL-3.0-or-later
package workbench

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/rsession"
	"github.com/mababaNiubi/go-iec61850/sv"
)

const routableTestKey = "4242424242424242424242424242424242424242424242424242424242424242"

func routableRequest(t *testing.T, h http.Handler, method, path string, body any, out any) []byte {
	t.Helper()
	raw, ok := body.([]byte)
	if !ok && body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	got := response.Body.Bytes()
	if response.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, response.Code, got)
	}
	if bytes.Contains(got, []byte(routableTestKey)) {
		t.Fatal("HTTP response exposed the HMAC key")
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			t.Fatal(err)
		}
	}
	return got
}

func routableLab(t *testing.T) (*Manager, http.Handler, Document) {
	t.Helper()
	m := New()
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	raw, err := os.ReadFile("../../examples/routable/workbench/routable-lab.scd")
	if err != nil {
		t.Fatal(err)
	}
	handler := m.Handler()
	var doc Document
	routableRequest(t, handler, "POST", "/api/models", raw, &doc)
	return m, handler, doc
}

func selectRoutableIED(t *testing.T, h http.Handler, doc Document, ied, ap, want string, wantAPPID uint16) (DeviceSummary, RoutableStream) {
	t.Helper()
	var device DeviceSummary
	routableRequest(t, h, "POST", "/api/devices", map[string]string{"model": doc.ID, "ied": ied, "ap": ap}, &device)
	var streams []RoutableStream
	routableRequest(t, h, "GET", "/api/devices/"+device.ID+"/routable-streams", nil, &streams)
	if len(streams) != 1 || streams[0].Service != want || streams[0].APPID != wantAPPID || streams[0].ConfRev != 1 {
		t.Fatalf("unexpected engineered streams: %+v", streams)
	}
	return device, streams[0]
}

func startRoutableTest(t *testing.T, h http.Handler, device DeviceSummary, options RoutableOptions) RoutableStatus {
	t.Helper()
	var result RoutableStatus
	routableRequest(t, h, "POST", "/api/devices/"+device.ID+"/routable-routes", options, &result)
	if result.State != "running" || result.Stream.APPID != *options.APPID {
		t.Fatalf("unexpected route: %+v", result)
	}
	return result
}

func waitRoutableTest(t *testing.T, h http.Handler, id string, match func(RoutableStatus) bool) RoutableStatus {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	var last RoutableStatus
	for time.Now().Before(deadline) {
		var routes []RoutableStatus
		routableRequest(t, h, "GET", "/api/routable/routes", nil, &routes)
		for _, route := range routes {
			if route.ID == id {
				last = route
				if route.State == "error" {
					t.Fatal(route.Error)
				}
				if match(route) {
					return route
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("route %s did not reach expected state: %+v", id, last)
	return last
}

func TestRoutableWorkbenchPublishesSCLValuesOverUDP(t *testing.T) {
	m, h, doc := routableLab(t)
	for _, test := range []struct {
		ied, ap, service, reference, fc, input, want string
		appID                                        uint16
	}{
		{"BayIED", "S1", "R-GOOSE", "BayIEDCTRL/XCBR1.Pos.stVal", "ST", `"10"`, "10", 0x1001},
		{"MUA", "AP1", "R-SV", "MUAMU/TCTR1.Amp.instMag.i", "MX", "1234", "1234", 0x4001},
	} {
		t.Run(test.service, func(t *testing.T) {
			device, stream := selectRoutableIED(t, h, doc, test.ied, test.ap, test.service, test.appID)
			// The operator can override the SCL's suggested value.
			appID := test.appID + 4
			options := RoutableOptions{Stream: stream.Reference, Role: "subscribe", Delivery: "unicast",
				Address: "127.0.0.1:0", Peer: "127.0.0.1", APPID: &appID, KeyID: 17, KeyHex: routableTestKey}
			rx := startRoutableTest(t, h, device, options)
			options.Role, options.Address, options.Bind = "publish", rx.Local, "127.0.0.1:0"
			tx := startRoutableTest(t, h, device, options)
			waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool { return r.Last != nil })
			routableRequest(t, h, "POST", "/api/devices/"+device.ID+"/values", map[string]any{
				"reference": test.reference, "fc": test.fc, "value": json.RawMessage(test.input),
			}, nil)
			current := waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool {
				return r.Last != nil && len(r.Last.Values) > 0 && r.Last.Values[0].Value == test.want
			})
			if current.Stats.Authenticated == 0 || current.Stats.AuthFailures != 0 {
				t.Fatalf("unexpected subscriber counters: %+v", current.Stats)
			}
			if test.service == "R-SV" && (current.Last.SampleCount == nil || current.Last.ASDUs != 2 ||
				current.Last.SampleSync == nil || *current.Last.SampleSync != 0) {
				t.Fatalf("unexpected SV sample: %+v", current.Last)
			}
			if test.service == "R-GOOSE" && (current.Last.StateNumber == nil || *current.Last.StateNumber < 2) {
				t.Fatalf("GOOSE did not publish a new state: %+v", current.Last)
			}
			waitRoutableTest(t, h, tx.ID, func(r RoutableStatus) bool {
				return r.Stats.Sent > 0 && r.Last != nil && len(r.Last.Values) > 0 && r.Last.Values[0].Value == test.want
			})
			routableRequest(t, h, "DELETE", "/api/routable/routes/"+tx.ID, nil, nil)
			routableRequest(t, h, "DELETE", "/api/routable/routes/"+rx.ID, nil, nil)
			assertRoutablePortReleased(t, rx.Local)
			assertRoutablePortReleased(t, tx.Local)
		})
	}
	if len(m.RoutableRoutes()) != 0 {
		t.Fatal("stopped routes remained in the workspace")
	}
}

func assertRoutablePortReleased(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(addr)))
	if err != nil {
		t.Fatalf("UDP address %s was not released: %v", addr, err)
	}
	conn.Close()
}

func TestRoutableWorkbenchDiagnosticsAndReplayOnReopen(t *testing.T) {
	m, h, doc := routableLab(t)
	device, stream := selectRoutableIED(t, h, doc, "BayIED", "S1", "R-GOOSE", 0x1001)
	tx, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	options := RoutableOptions{Stream: stream.Reference, Role: "subscribe", Delivery: "unicast",
		Address: "127.0.0.1:0", Peer: tx.LocalAddr().String(), APPID: &stream.APPID, KeyID: 17, KeyHex: routableTestKey}
	rx := startRoutableTest(t, h, device, options)
	d, err := m.get(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	model := d.ied.GOOSEPDUStreams()[0]
	info := model.Info()
	values, err := model.Values(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	key, err := hex.DecodeString(routableTestKey)
	if err != nil {
		t.Fatal(err)
	}
	signed := func(number, keyID uint32, appID uint16, secret []byte) []byte {
		t.Helper()
		pdu := goose.PDU{GoCBRef: info.Reference, DataSet: info.DataSet, GoID: info.GoID,
			StateNumber: 1, SequenceNumber: number, ConfRev: info.ConfRev, TimeAllowedToLive: 1000, Values: values}
		raw, err := goose.EncodePDU(pdu)
		if err != nil {
			t.Fatal(err)
		}
		packet, err := rsession.Encode(rsession.Packet{
			Header: rsession.Header{Service: rsession.GOOSE, Number: number, APPID: appID, KeyID: keyID}, APDU: raw,
		}, secret)
		if err != nil {
			t.Fatal(err)
		}
		return packet
	}
	send := func(to RoutableStatus, packet []byte) {
		t.Helper()
		if _, err := tx.WriteToUDPAddrPort(packet, netip.MustParseAddrPort(to.Local)); err != nil {
			t.Fatal(err)
		}
	}

	zero := signed(0, 17, stream.APPID, key)
	send(rx, zero)
	waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool { return r.Stats.Authenticated == 1 && r.Last != nil })
	send(rx, signed(500, 17, stream.APPID, bytes.Repeat([]byte{0x41}, 32)))
	send(rx, signed(500, 18, stream.APPID, key))
	send(rx, signed(500, 17, stream.APPID+1, key))
	bad := waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool {
		return r.Stats.AuthFailures == 1 && r.Stats.UnknownKeys == 1 && r.Stats.OtherRejected == 1
	})
	if bad.Stats.LastSPDU == nil || *bad.Stats.LastSPDU != 0 || bad.Stats.MissingDatagrams != 0 {
		t.Fatalf("rejections advanced sequence tracking: %+v", bad.Stats)
	}
	send(rx, signed(2, 17, stream.APPID, key))
	waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool {
		return r.Stats.MissingDatagrams == 1 && r.Last != nil && *r.Last.SequenceNumber == 2
	})
	send(rx, signed(1, 17, stream.APPID, key))
	waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool {
		return r.Stats.MissingDatagrams == 0 && r.Stats.OutOfOrder == 1 &&
			r.Last != nil && *r.Last.SequenceNumber == 2
	})

	routableRequest(t, h, "DELETE", "/api/routable/routes/"+rx.ID, nil, nil)
	next := startRoutableTest(t, h, device, options)
	send(next, zero)
	replay := waitRoutableTest(t, h, next.ID, func(r RoutableStatus) bool { return r.Stats.Replays == 1 })
	if replay.Last != nil || replay.Stats.Authenticated != 0 {
		t.Fatal("reopened route accepted a replay")
	}
	send(next, signed(3, 17, stream.APPID, key))
	waitRoutableTest(t, h, next.ID, func(r RoutableStatus) bool { return r.Last != nil })
	for _, event := range m.log.snapshot() {
		if strings.Contains(event.Message, routableTestKey) {
			t.Fatal("event journal exposed HMAC key")
		}
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	assertRoutablePortReleased(t, next.Local)
}

func TestRoutableWorkbenchIPv4Multicast(t *testing.T) {
	iface, ip := os.Getenv("RSESSION_MULTICAST_IF"), os.Getenv("RSESSION_MULTICAST_IP")
	if iface == "" || ip == "" {
		t.Skip("select a multicast test interface through RSESSION_MULTICAST_IF and RSESSION_MULTICAST_IP")
	}
	_, h, doc := routableLab(t)
	for _, profile := range []struct {
		ied, ap, service string
		appID            uint16
	}{{"BayIED", "S1", "R-GOOSE", 0x1001}, {"MUA", "AP1", "R-SV", 0x4001}} {
		t.Run(profile.service, func(t *testing.T) {
			device, stream := selectRoutableIED(t, h, doc, profile.ied, profile.ap, profile.service, profile.appID)
			reservation, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			port := reservation.LocalAddr().(*net.UDPAddr).AddrPort().Port()
			reservation.Close()
			address := netip.AddrPortFrom(netip.MustParseAddr("239.255.90.7"), port).String()
			options := RoutableOptions{Stream: stream.Reference, Role: "subscribe", Delivery: "multicast",
				Address: address, Peer: ip, Interface: iface, APPID: &stream.APPID, KeyID: 17, KeyHex: routableTestKey}
			rx := startRoutableTest(t, h, device, options)
			options.Role, options.Bind, options.TTL = "publish", net.JoinHostPort(ip, "0"), 1
			tx := startRoutableTest(t, h, device, options)
			waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool { return r.Last != nil && r.Stats.Authenticated != 0 })
			routableRequest(t, h, "DELETE", "/api/routable/routes/"+tx.ID, nil, nil)
			routableRequest(t, h, "DELETE", "/api/routable/routes/"+rx.ID, nil, nil)
		})
	}
}

func TestRoutableWorkbenchCountsMissingSVSamples(t *testing.T) {
	m, h, doc := routableLab(t)
	device, stream := selectRoutableIED(t, h, doc, "MUA", "AP1", "R-SV", 0x4001)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rx := startRoutableTest(t, h, device, RoutableOptions{Stream: stream.Reference, Role: "subscribe", Delivery: "unicast",
		Address: "127.0.0.1:0", Peer: conn.LocalAddr().String(), APPID: &stream.APPID, KeyID: 17, KeyHex: routableTestKey})
	key, err := hex.DecodeString(routableTestKey)
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.get(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	pdu, err := d.ied.SVPDUProfiles()[0].NewPDU()
	if err != nil {
		t.Fatal(err)
	}
	send := func(number uint32, count uint16) {
		t.Helper()
		for i := range pdu.ASDUs {
			pdu.ASDUs[i].SampleCount = count + uint16(i)
		}
		raw, err := sv.EncodePDU(pdu)
		if err != nil {
			t.Fatal(err)
		}
		packet, err := rsession.Encode(rsession.Packet{
			Header: rsession.Header{Service: rsession.SV, Number: number, APPID: stream.APPID, KeyID: 17}, APDU: raw,
		}, key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.WriteToUDPAddrPort(packet, netip.MustParseAddrPort(rx.Local)); err != nil {
			t.Fatal(err)
		}
	}
	send(0, 0)
	waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool {
		return r.Last != nil && *r.Last.SampleCount == 1
	})
	send(2, 4) // One missing SPDU would have carried two ASDUs.
	waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool {
		return r.Stats.MissingDatagrams == 1 && r.Stats.MissingSamples == 2 && r.Last != nil && *r.Last.SampleCount == 5
	})
	pdu.ASDUs[1].ConfRev++
	send(3, 6) // A signed but incompatible APDU never becomes the latest sample.
	rejected := waitRoutableTest(t, h, rx.ID, func(r RoutableStatus) bool { return r.Stats.ApplicationErrors == 1 })
	if *rejected.Last.SampleCount != 5 || rejected.Stats.AuthFailures != 0 {
		t.Fatalf("configuration mismatch affected live data or HMAC diagnostics: %+v", rejected)
	}
}

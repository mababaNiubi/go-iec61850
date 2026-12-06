// SPDX-License-Identifier: GPL-3.0-or-later
package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mababaNiubi/go-iec61850/rsession"
	"github.com/mababaNiubi/go-iec61850/scl"
	"github.com/mababaNiubi/go-iec61850/sv"
)

type RoutableStream struct {
	Reference string `json:"reference"`
	DataSet   string `json:"dataSet"`
	Service   string `json:"service"`
	APPID     uint16 `json:"appid"`
	ConfRev   uint32 `json:"confRev"`
}

type routableStream struct {
	RoutableStream
	goose   *scl.Stream
	members []string
	sv      sv.Profile
}

func (d *device) routableStreams() []routableStream {
	streams := []routableStream{}
	for _, stream := range d.ied.GOOSEPDUStreams() {
		info := stream.Info()
		members := make([]string, 0, len(info.Members))
		for _, member := range info.Members {
			members = append(members, member.String())
		}
		streams = append(streams, routableStream{RoutableStream: RoutableStream{
			Reference: info.Reference, DataSet: info.DataSet, Service: "R-GOOSE", APPID: info.APPID, ConfRev: info.ConfRev,
		}, goose: stream, members: members})
	}
	for _, profile := range d.ied.SVPDUProfiles() {
		streams = append(streams, routableStream{RoutableStream: RoutableStream{
			Reference: profile.Reference, DataSet: profile.DataSet, Service: "R-SV", APPID: profile.APPID, ConfRev: profile.ConfRev,
		}, sv: profile})
	}
	return streams
}

type RoutableOptions struct {
	Stream           string  `json:"stream"`
	Role             string  `json:"role"`
	Delivery         string  `json:"delivery"`
	Address          string  `json:"address"` // destination, unicast listen address, or multicast group
	Bind             string  `json:"bind"`    // optional publisher source address and port
	Peer             string  `json:"peer"`    // subscriber's allowed source IP or IP:port
	Interface        string  `json:"interface"`
	TTL              uint8   `json:"ttl"`
	APPID            *uint16 `json:"appid"`
	KeyID            uint32  `json:"keyId"`
	KeyHex           string  `json:"keyHex"`
	NominalFrequency uint16  `json:"nominalFrequency"`
	Simulation       bool    `json:"simulation"` // mark publisher data or accept marked subscriber data
}

type RoutableStats struct {
	Sent              uint64  `json:"sent"`
	Authenticated     uint64  `json:"authenticated"`
	MissingDatagrams  uint64  `json:"missingDatagrams"`
	OutOfOrder        uint64  `json:"outOfOrder"`
	MissingSamples    uint64  `json:"missingSamples"`
	AuthFailures      uint64  `json:"authFailures"`
	UnknownKeys       uint64  `json:"unknownKeys"`
	Replays           uint64  `json:"replays"`
	OtherRejected     uint64  `json:"otherRejected"`
	ApplicationErrors uint64  `json:"applicationErrors"`
	LastSPDU          *uint32 `json:"lastSpdu,omitempty"`
}

type RoutableRejection struct {
	Time   time.Time `json:"time"`
	Peer   string    `json:"peer,omitempty"`
	Reason string    `json:"reason"`
}

type RoutableStatus struct {
	ID            string             `json:"id"`
	Device        string             `json:"device"`
	Owner         string             `json:"owner"`
	Stream        RoutableStream     `json:"stream"`
	Role          string             `json:"role"`
	Delivery      string             `json:"delivery"`
	Address       string             `json:"address"`
	Local         string             `json:"local"`
	Peer          string             `json:"peer,omitempty"`
	Interface     string             `json:"interface,omitempty"`
	TTL           uint8              `json:"ttl,omitempty"`
	KeyID         uint32             `json:"keyId"`
	State         string             `json:"state"`
	Error         string             `json:"error,omitempty"`
	Stats         RoutableStats      `json:"stats"`
	Last          *RoutableReading   `json:"last,omitempty"`
	LastRejection *RoutableRejection `json:"lastRejection,omitempty"`
}

type routableRun struct {
	mu                sync.Mutex
	status            RoutableStatus
	stream            routableStream
	first             uint32
	highest           uint32
	latest            *routableSample
	applicationErrors func() uint64
	cancel            context.CancelFunc
	done              chan struct{}
}

type routableRoutes struct {
	next   uint64
	runs   map[string]*routableRun
	epochs map[routableEpochID]*routableEpoch
}

// Preserve the replay window and sequence for a reopened route during this
// workspace's lifetime. Only the key fingerprint survives a stopped route.
type routableEpochID struct {
	service rsession.Service
	appID   uint16
	keyID   uint32
	peer    netip.AddrPort // zero only for publishers
	keyHash [sha256.Size]byte
}

type routableEpoch struct {
	active <-chan struct{}
	next   atomic.Uint64
	replay *rsession.ReplayWindow
}

func (e *routableEpoch) running() bool {
	if e.active == nil {
		return false
	}
	select {
	case <-e.active:
		return false
	default:
		return true
	}
}

type routableSocket struct {
	address, bind, peer netip.AddrPort
	iface               *net.Interface
	ttl                 uint8
}

type RoutableInterface struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
}

func routableInterfaces() ([]RoutableInterface, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := []RoutableInterface{}
	for _, iface := range interfaces {
		if iface.Flags&(net.FlagUp|net.FlagMulticast) != net.FlagUp|net.FlagMulticast {
			continue
		}
		addresses, err := interfaceIPv4(&iface)
		if err != nil {
			continue
		}
		for _, ip := range addresses {
			out = append(out, RoutableInterface{Name: iface.Name, IP: ip.String()})
		}
	}
	return out, nil
}

func interfaceIPv4(iface *net.Interface) ([]netip.Addr, error) {
	addresses, err := iface.Addrs()
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err == nil && prefix.Addr().Is4() {
			ips = append(ips, prefix.Addr())
		}
	}
	return ips, nil
}

func routeAddrPort(value, label string) (netip.AddrPort, error) {
	addr, err := netip.ParseAddrPort(strings.TrimSpace(value))
	if err != nil || addr.Addr().Is4In6() {
		return netip.AddrPort{}, fmt.Errorf("enter a literal IP and UDP port for %s", label)
	}
	return addr, nil
}

func parseRoutableSocket(opt RoutableOptions) (routableSocket, error) {
	s := routableSocket{}
	publish := opt.Role == "publish"
	if !publish && opt.Role != "subscribe" {
		return s, fmt.Errorf("role must be publish or subscribe")
	}
	multicast := opt.Delivery == "multicast"
	if !multicast && opt.Delivery != "unicast" {
		return s, fmt.Errorf("delivery must be unicast or multicast")
	}
	var err error
	s.address, err = routeAddrPort(opt.Address, "route address")
	if err != nil {
		return s, err
	}
	ip := s.address.Addr()
	if multicast {
		if publish {
			s.ttl = opt.TTL
			if s.ttl == 0 {
				s.ttl = 1
			}
		}
		if !ip.Is4() || !ip.IsMulticast() || s.address.Port() == 0 {
			return s, fmt.Errorf("multicast requires an IPv4 group and nonzero UDP port")
		}
		s.iface, err = net.InterfaceByName(strings.TrimSpace(opt.Interface))
		if err != nil {
			return s, fmt.Errorf("select an available multicast interface")
		}
	} else if ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) ||
		publish && (ip.IsUnspecified() || s.address.Port() == 0) {
		return s, fmt.Errorf("enter a valid unicast address and port")
	}

	if !publish {
		peer := strings.TrimSpace(opt.Peer)
		if ip, err := netip.ParseAddr(peer); err == nil {
			s.peer = netip.AddrPortFrom(ip, 0)
		} else {
			s.peer, err = routeAddrPort(peer, "publisher source")
			if err != nil {
				return s, fmt.Errorf("enter the publisher's source IP or IP:port")
			}
		}
		source := s.peer.Addr()
		if source.IsUnspecified() || source.IsMulticast() || source.Is4In6() || source.Is4() != ip.Is4() {
			return s, fmt.Errorf("publisher source must match the route's address family")
		}
		return s, nil
	}
	if opt.Bind != "" {
		s.bind, err = routeAddrPort(opt.Bind, "publisher bind")
		if err != nil {
			return s, err
		}
		if s.bind.Addr().Is4() != ip.Is4() || s.bind.Addr().IsMulticast() {
			return s, fmt.Errorf("publisher bind must match the route's address family")
		}
	}
	if multicast {
		ips, err := interfaceIPv4(s.iface)
		if err != nil || len(ips) == 0 {
			return s, fmt.Errorf("multicast interface needs an IPv4 address")
		}
		if !s.bind.IsValid() || s.bind.Addr().IsUnspecified() {
			s.bind = netip.AddrPortFrom(ips[0], s.bind.Port())
		} else {
			found := false
			for _, v := range ips {
				found = found || v == s.bind.Addr()
			}
			if !found {
				return s, fmt.Errorf("publisher bind IP must belong to the multicast interface")
			}
		}
	}
	if !s.bind.IsValid() {
		local := netip.IPv6Unspecified()
		if ip.Is4() {
			local = netip.IPv4Unspecified()
		}
		s.bind = netip.AddrPortFrom(local, 0)
	}
	return s, nil
}

func (s routableSocket) open(publish bool) (*net.UDPConn, error) {
	if s.iface != nil && !publish {
		return rsession.ListenMulticast(s.address, s.iface)
	}
	bind := s.address
	if publish {
		bind = s.bind
	}
	network := "udp6"
	if bind.Addr().Is4() {
		network = "udp4"
	}
	conn, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(bind))
	if err != nil {
		return nil, err
	}
	if s.iface != nil {
		if err := rsession.ConfigureMulticast(conn, bind.Addr(), s.ttl); err != nil {
			conn.Close()
			return nil, err
		}
	}
	return conn, nil
}

func (m *Manager) StartRoutable(ctx context.Context, deviceID string, opt RoutableOptions) (RoutableStatus, error) {
	d, err := m.get(deviceID)
	if err != nil {
		return RoutableStatus{}, err
	}
	var stream routableStream
	for _, candidate := range d.routableStreams() {
		if candidate.Reference == opt.Stream {
			stream = candidate
			break
		}
	}
	if stream.Reference == "" {
		return RoutableStatus{}, fmt.Errorf("%w: choose an engineered GOOSE or SV stream", ErrNotFound)
	}
	if opt.APPID == nil || opt.KeyID == 0 {
		return RoutableStatus{}, fmt.Errorf("APPID and nonzero key ID are required")
	}
	keyHex := strings.TrimSpace(opt.KeyHex)
	if len(keyHex) < 32 || len(keyHex) > 128 || len(keyHex)%2 != 0 {
		return RoutableStatus{}, fmt.Errorf("HMAC key must contain 16–64 bytes in hexadecimal")
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return RoutableStatus{}, fmt.Errorf("HMAC key must contain only hexadecimal characters")
	}
	defer clear(key)
	opt.KeyHex = ""
	socket, err := parseRoutableSocket(opt)
	if err != nil {
		return RoutableStatus{}, err
	}
	stream.APPID = *opt.APPID
	service := rsession.GOOSE
	if stream.goose == nil {
		service = rsession.SV
	}
	id := routableEpochID{service: service, appID: *opt.APPID, keyID: opt.KeyID, peer: socket.peer, keyHash: sha256.Sum256(key)}
	publish := opt.Role == "publish"

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(m.routable.runs) >= 32 {
		return RoutableStatus{}, fmt.Errorf("%w: workspace is closed or has reached its route limit", ErrConflict)
	}
	epoch := m.routable.epochs[id]
	if epoch == nil {
		if len(m.routable.epochs) >= 256 {
			return RoutableStatus{}, fmt.Errorf("%w: workspace key history is full", ErrConflict)
		}
		epoch = &routableEpoch{}
		if !publish {
			epoch.replay, err = rsession.NewReplayWindow(rsession.ReplayState{}, nil)
			if err != nil {
				return RoutableStatus{}, err
			}
		}
	}
	if epoch.running() {
		return RoutableStatus{}, fmt.Errorf("%w: this stream and key already have an active endpoint", ErrConflict)
	}
	if err := ctx.Err(); err != nil {
		return RoutableStatus{}, err
	}
	conn, err := socket.open(publish)
	if err != nil {
		return RoutableStatus{}, err
	}
	r := &routableRun{stream: stream, done: make(chan struct{}), status: RoutableStatus{
		Device: deviceID, Owner: d.name + "/" + d.ap, Stream: stream.RoutableStream, Role: opt.Role, Delivery: opt.Delivery,
		Address: socket.address.String(), Local: conn.LocalAddr().String(), Interface: opt.Interface,
		TTL: socket.ttl, KeyID: opt.KeyID, State: "running",
	}}
	if socket.peer.IsValid() {
		r.status.Peer = socket.peer.String()
	}
	run, err := r.prepare(d, conn, id, epoch, socket, rsession.Key{ID: opt.KeyID, Secret: key}, opt)
	if err != nil {
		conn.Close()
		return RoutableStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		conn.Close()
		return RoutableStatus{}, err
	}
	if m.routable.runs == nil {
		m.routable.runs = make(map[string]*routableRun)
		m.routable.epochs = make(map[routableEpochID]*routableEpoch)
	}
	m.routable.next++
	r.status.ID = strconv.FormatUint(m.routable.next, 10)
	m.routable.runs[r.status.ID] = r
	m.routable.epochs[id] = epoch
	epoch.active = r.done
	runCtx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	initial := r.status
	m.log.add("routable.start", deviceID, stream.Service+" "+opt.Role+" · "+r.status.Address)
	go func() {
		defer close(r.done)
		defer cancel()
		defer conn.Close()
		err := run(runCtx)
		r.mu.Lock()
		r.status.State = "stopped"
		if err != nil && !errors.Is(err, context.Canceled) {
			r.status.State, r.status.Error = "error", err.Error()
		}
		r.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			m.log.add("routable.error", deviceID, stream.Service+" · "+err.Error())
		}
	}()
	return initial, nil
}

func (m *Manager) RoutableRoutes() []RoutableStatus {
	m.mu.RLock()
	runs := make([]*routableRun, 0, len(m.routable.runs))
	for _, run := range m.routable.runs {
		runs = append(runs, run)
	}
	m.mu.RUnlock()
	out := make([]RoutableStatus, 0, len(runs))
	for _, run := range runs {
		out = append(out, run.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].ID) != len(out[j].ID) {
			return len(out[i].ID) < len(out[j].ID)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *Manager) StopRoutable(id string) error {
	m.mu.RLock()
	r := m.routable.runs[id]
	m.mu.RUnlock()
	if r == nil {
		return ErrNotFound
	}
	r.cancel()
	<-r.done
	m.mu.Lock()
	delete(m.routable.runs, id)
	m.mu.Unlock()
	m.log.add("routable.stop", r.status.Device, r.status.Stream.Service+" "+r.status.Role)
	return nil
}

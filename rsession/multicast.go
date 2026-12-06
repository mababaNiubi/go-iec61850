// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
)

// ErrMulticastUnsupported indicates that outbound IPv4 multicast settings
// are unavailable on this platform.
var ErrMulticastUnsupported = errors.New("rsession: configuring multicast sending requires Linux or Windows")

// ListenMulticast joins one IPv4 group on an explicit interface. Close the
// returned socket to leave the group. Give it to NewReceiver to filter and
// authenticate individual publishers. Local multicast delivery is enabled on
// Windows for testing with a publisher on the same host.
func ListenMulticast(group netip.AddrPort, iface *net.Interface) (*net.UDPConn, error) {
	if !group.Addr().Is4() || !group.Addr().IsMulticast() || group.Port() == 0 || iface == nil || iface.Index == 0 {
		return nil, fmt.Errorf("rsession: multicast requires an IPv4 group, port and explicit interface")
	}
	conn, err := net.ListenMulticastUDP("udp4", iface, net.UDPAddrFromAddrPort(group))
	if err != nil {
		return nil, err
	}
	// Go disables IP_MULTICAST_LOOP on this socket. On Winsock the option
	// affects reception, so restore the default receive behavior.
	if runtime.GOOS == "windows" {
		if err := multicastControl(conn, enableMulticastLoopback); err != nil {
			conn.Close()
			return nil, fmt.Errorf("rsession: enable local multicast reception: %w", err)
		}
	}
	return conn, nil
}

// ConfigureMulticast sets the outbound IPv4 interface address and TTL on
// Linux and Windows. Open a separate socket with net.ListenUDP("udp4", ...)
// and call this before starting the sender. TTL 1 stays on the local subnet.
func ConfigureMulticast(conn *net.UDPConn, localIP netip.Addr, ttl uint8) error {
	if conn == nil || !localIP.Is4() || localIP.IsUnspecified() || localIP.IsMulticast() || ttl == 0 {
		return fmt.Errorf("rsession: multicast requires an IPv4 interface address and positive TTL")
	}
	err := multicastControl(conn, func(fd uintptr) error {
		return setMulticastSocket(fd, localIP.As4(), int(ttl))
	})
	if err != nil {
		return fmt.Errorf("rsession: configure UDP multicast: %w", err)
	}
	return nil
}

func multicastControl(conn *net.UDPConn, apply func(uintptr) error) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var optErr error
	if err := raw.Control(func(fd uintptr) {
		optErr = apply(fd)
	}); err != nil {
		return err
	}
	return optErr
}

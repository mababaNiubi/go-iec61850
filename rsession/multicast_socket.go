//go:build linux || windows

// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import "syscall"

func setMulticastSocket(fd uintptr, localIP [4]byte, ttl int) error {
	handle := socketHandle(fd)
	if err := syscall.SetsockoptInet4Addr(handle, syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, localIP); err != nil {
		return err
	}
	return syscall.SetsockoptInt(handle, syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, ttl)
}

func enableMulticastLoopback(fd uintptr) error {
	return syscall.SetsockoptInt(socketHandle(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_LOOP, 1)
}

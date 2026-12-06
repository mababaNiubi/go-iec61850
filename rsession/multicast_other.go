//go:build !linux && !windows

// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

func setMulticastSocket(uintptr, [4]byte, int) error {
	return ErrMulticastUnsupported
}

func enableMulticastLoopback(uintptr) error {
	return ErrMulticastUnsupported
}

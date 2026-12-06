// SPDX-License-Identifier: GPL-3.0-or-later

// Package rsession transports GOOSE and Sampled Values APDUs over UDP/IP.
// It implements the R-session version 2, HMAC-SHA-256-128 profile exercised
// against libiec61850 v1.6.2.1. Sender and Receiver provide peer binding,
// replay protection, and cancellable UDP I/O with application-owned keys.
package rsession

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// Service identifies the session and payload element types.
type Service uint8

const (
	GOOSE Service = 0xa1
	SV    Service = 0xa2
)

const (
	// Version is the session profile encoded and accepted by this package.
	Version = 2
	// DefaultMaxDatagramSize is the default UDP payload budget in bytes.
	DefaultMaxDatagramSize = 1400
	// MaxDatagramSize is the protocol's upper UDP payload bound. On real
	// networks choose a smaller budget based on the path MTU.
	MaxDatagramSize = 65507

	headerSize        = 31
	elementHeaderSize = 6
	signatureSize     = 16
	signatureTLVSize  = 2 + signatureSize
	wireOverhead      = headerSize + elementHeaderSize + signatureTLVSize
	sessionHeaderSize = 24
	commonHeaderSize  = 18
	spduLengthBias    = 20
)

var (
	ErrMalformed      = errors.New("rsession: malformed datagram")
	ErrProfile        = errors.New("rsession: unsupported session profile")
	ErrSize           = errors.New("rsession: datagram exceeds the configured size")
	ErrAuthentication = errors.New("rsession: invalid HMAC")
)

// LengthMode selects how the two-octet APDU length field is counted.
type LengthMode uint8

const (
	// LengthAPDU counts APDU bytes. The pinned C receiver expects this form.
	LengthAPDU LengthMode = iota
	// LengthWithField includes the length field itself. The pinned C sender
	// emits this form. Decode accepts either authenticated interpretation.
	LengthWithField
)

// Header contains session metadata for one APDU. KeyTime and NextKeyTime
// retain the peer's wire values. They are not used to establish local trust
// or key expiry. Number is independent of GOOSE stNum/sqNum and SV smpCnt.
type Header struct {
	Service     Service
	Number      uint32
	KeyID       uint32
	KeyTime     uint32
	NextKeyTime int16
	APPID       uint16
	Simulation  bool
	LengthMode  LengthMode
}

// Packet contains one complete BER APDU, starting at its application tag.
// Decode returns independently owned APDU bytes.
type Packet struct {
	Header
	APDU []byte
}

func validService(s Service) bool { return s == GOOSE || s == SV }

func validateSecret(secret []byte) error {
	if len(secret) < 16 || len(secret) > 64 {
		return fmt.Errorf("rsession: HMAC key must contain 16 to 64 bytes")
	}
	return nil
}

// Encode seals one APDU with HMAC-SHA-256 truncated to 128 bits. It performs
// no I/O or sequence tracking. Use Sender for session sequence management.
func Encode(packet Packet, secret []byte) ([]byte, error) {
	if err := validateSecret(secret); err != nil {
		return nil, err
	}
	if !validService(packet.Service) || packet.LengthMode > LengthWithField {
		return nil, ErrProfile
	}
	if packet.KeyID == 0 || len(packet.APDU) == 0 {
		return nil, ErrMalformed
	}
	if len(packet.APDU) > MaxDatagramSize-wireOverhead {
		return nil, ErrSize
	}
	return encode(packet, secret), nil
}

func encode(packet Packet, secret []byte) []byte {
	payloadLen := elementHeaderSize + len(packet.APDU)
	end := headerSize + payloadLen
	out := make([]byte, end+signatureTLVSize)
	// CLTP indicator, session type, and common session header.
	out[0], out[1], out[2], out[3] = 0x01, 0x40, byte(packet.Service), sessionHeaderSize
	out[4], out[5] = 0x80, commonHeaderSize
	binary.BigEndian.PutUint32(out[6:10], uint32(spduLengthBias+payloadLen))
	binary.BigEndian.PutUint32(out[10:14], packet.Number)
	binary.BigEndian.PutUint16(out[14:16], Version)
	binary.BigEndian.PutUint32(out[16:20], packet.KeyTime)
	binary.BigEndian.PutUint16(out[20:22], uint16(packet.NextKeyTime))
	binary.BigEndian.PutUint32(out[22:26], packet.KeyID)
	// The version 2 IV length at offset 26 is zero for HMAC-only sessions.
	binary.BigEndian.PutUint32(out[27:31], uint32(payloadLen))
	out[31] = byte(packet.Service) - 0x20
	if packet.Simulation {
		out[32] = 1
	}
	binary.BigEndian.PutUint16(out[33:35], packet.APPID)
	apduLen := len(packet.APDU)
	if packet.LengthMode == LengthWithField {
		apduLen += 2
	}
	binary.BigEndian.PutUint16(out[35:37], uint16(apduLen))
	copy(out[37:end], packet.APDU)
	out[end], out[end+1] = 0x85, signatureSize
	tag := signature(secret, out[:end])
	copy(out[end+2:], tag[:signatureSize])
	return out
}

func signature(secret, message []byte) [sha256.Size]byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(message)
	var tag [sha256.Size]byte
	_ = mac.Sum(tag[:0])
	return tag
}

// Decode validates lengths, the version 2 HMAC-only profile and the tag.
// Use Receiver when packets also require source filtering and replay protection.
func Decode(datagram, secret []byte) (Packet, error) {
	if err := validateSecret(secret); err != nil {
		return Packet{}, err
	}
	packet, err := parsePacket(datagram)
	if err != nil {
		return Packet{}, err
	}
	if err = verify(datagram, secret); err != nil {
		return Packet{}, err
	}
	packet.APDU = bytes.Clone(packet.APDU)
	return packet, nil
}

// parsePacket checks the complete envelope before exposing any key ID. APDU
// bytes alias the datagram and are only used after verification succeeds.
func parsePacket(b []byte) (Packet, error) {
	if len(b) > MaxDatagramSize {
		return Packet{}, ErrSize
	}
	if len(b) <= wireOverhead || b[0] != 1 || b[1] != 0x40 {
		return Packet{}, ErrMalformed
	}
	service := Service(b[2])
	if !validService(service) || binary.BigEndian.Uint16(b[14:16]) != Version || b[26] != 0 {
		return Packet{}, ErrProfile
	}
	if b[3] != sessionHeaderSize || b[4] != 0x80 || b[5] != commonHeaderSize ||
		b[31] != byte(service)-0x20 || b[32] > 1 {
		return Packet{}, ErrMalformed
	}
	end := len(b) - signatureTLVSize
	payloadLen := end - headerSize
	if binary.BigEndian.Uint32(b[27:31]) != uint32(payloadLen) ||
		binary.BigEndian.Uint32(b[6:10]) != uint32(spduLengthBias+payloadLen) {
		return Packet{}, ErrMalformed
	}
	if b[end] != 0x85 || b[end+1] != signatureSize {
		return Packet{}, ErrProfile
	}
	keyID := binary.BigEndian.Uint32(b[22:26])
	if keyID == 0 {
		return Packet{}, ErrMalformed
	}
	apdu := b[headerSize+elementHeaderSize : end]
	length := int(binary.BigEndian.Uint16(b[35:37]))
	var lengthMode LengthMode
	switch length {
	case len(apdu):
		lengthMode = LengthAPDU
	case len(apdu) + 2:
		lengthMode = LengthWithField
	default:
		return Packet{}, ErrMalformed
	}
	return Packet{Header: Header{
		Service: service, Number: binary.BigEndian.Uint32(b[10:14]), KeyID: keyID,
		KeyTime: binary.BigEndian.Uint32(b[16:20]), NextKeyTime: int16(binary.BigEndian.Uint16(b[20:22])),
		APPID: binary.BigEndian.Uint16(b[33:35]), Simulation: b[32] != 0, LengthMode: lengthMode,
	}, APDU: apdu}, nil
}

func verify(datagram, secret []byte) error {
	end := len(datagram) - signatureTLVSize
	want := signature(secret, datagram[:end])
	if !hmac.Equal(want[:signatureSize], datagram[end+2:]) {
		return ErrAuthentication
	}
	return nil
}

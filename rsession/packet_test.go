// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// These vectors use independent struct packing and Python's standard HMAC.
// They pin the signed bytes separately from the package's encoder.
const bodyLengthVector = "0140a11880120000001e0000004d0002000004d2ffff00000011000000000a810110010004610280008510107b98ccc9b285a3978793aa7d3d1993"
const fieldLengthVector = "0140a11880120000001e0000004d0002000004d2ffff00000011000000000a8101100100066102800085100776f4d688c4f710807dba0e04117689"

func TestSignedPacketVectors(t *testing.T) {
	secret := bytes.Repeat([]byte{0x0b}, 20)
	for mode, vector := range []string{bodyLengthVector, fieldLengthVector} {
		wire, err := hex.DecodeString(vector)
		if err != nil {
			t.Fatal(err)
		}
		p, err := Decode(wire, secret)
		want := Header{Service: GOOSE, Number: 77, KeyID: 17, KeyTime: 1234, NextKeyTime: -1,
			APPID: 0x1001, Simulation: true, LengthMode: LengthMode(mode)}
		if err != nil || p.Header != want || !bytes.Equal(p.APDU, []byte{0x61, 0x02, 0x80, 0x00}) {
			t.Fatalf("vector %d decoded %+v: %v", mode, p, err)
		}
		encoded, err := Encode(p, secret)
		if err != nil || !bytes.Equal(encoded, wire) {
			t.Fatalf("vector %d encoded %x: %v", mode, encoded, err)
		}
		wire[37] = 0
		if p.APDU[0] != 0x61 {
			t.Fatal("decoded APDU aliases the datagram")
		}
	}
}

func TestPacketRejectsChangedEnvelope(t *testing.T) {
	secret := bytes.Repeat([]byte{0x0b}, 20)
	wire, _ := hex.DecodeString(bodyLengthVector)
	for _, field := range []struct {
		name   string
		offset int
		err    error
	}{
		{"session length", 9, ErrMalformed},
		{"sequence", 13, ErrAuthentication},
		{"IV", 26, ErrProfile},
		{"version", 15, ErrProfile},
		{"payload length", 30, ErrMalformed},
		{"element type", 31, ErrMalformed},
		{"APPID", 34, ErrAuthentication},
		{"APDU", 38, ErrAuthentication},
		{"signature tag", len(wire) - signatureTLVSize, ErrProfile},
		{"signature", len(wire) - 1, ErrAuthentication},
	} {
		t.Run(field.name, func(t *testing.T) {
			bad := bytes.Clone(wire)
			bad[field.offset] ^= 1
			if _, err := Decode(bad, secret); !errors.Is(err, field.err) {
				t.Fatalf("Decode returned %v, want %v", err, field.err)
			}
		})
	}
	if _, err := Decode(wire, bytes.Repeat([]byte{0x0c}, 20)); !errors.Is(err, ErrAuthentication) {
		t.Fatalf("wrong key: %v", err)
	}
	for length := range len(wire) {
		if _, err := Decode(wire[:length], secret); err == nil {
			t.Fatalf("accepted truncated packet at %d", length)
		}
	}
	if _, err := Decode(append(bytes.Clone(wire), 0), secret); err == nil {
		t.Fatal("accepted trailing data")
	}
}

func FuzzDecode(f *testing.F) {
	key := bytes.Repeat([]byte{0x0b}, 20)
	for _, sample := range []string{bodyLengthVector, fieldLengthVector, "", "0140a1188012"} {
		raw, _ := hex.DecodeString(sample)
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		p, err := Decode(raw, key)
		if err != nil {
			return
		}
		out, err := Encode(p, key)
		if err != nil || !bytes.Equal(out, raw) {
			t.Fatalf("accepted packet did not re-encode: %v", err)
		}
	})
}

// SPDX-License-Identifier: GPL-3.0-or-later
package sv

import (
	"fmt"
	"time"
)

// Profile is an engineered SV stream. Layout preserves FCDA order and
// original SCL basic types; Frame settings never come from point rows.
type Profile struct {
	Reference, SVID, DataSet                      string
	Destination                                   [6]byte
	APPID                                         uint16
	VLAN                                          *VLAN
	ConfRev                                       uint32
	SampleRate, SampleMode                        uint16
	ModePresent                                   bool
	ASDUCount                                     int
	WithDataSet, WithRate, WithTime, WithIdentity bool
	Layout                                        Layout
}

// SyncPolicy selects accepted sample synchronization: Synchronized accepts local/global
// sync, GlobalSynchronized requires global sync, and AnySynchronization also accepts
// unsynchronized samples.
type SyncPolicy uint8

const (
	Synchronized SyncPolicy = iota
	GlobalSynchronized
	AnySynchronization
)

// SubscriptionOptions supplies local filters and timing policy. NominalFrequency zero
// selects 50Hz; Timeout zero selects one second. The zero SyncPolicy rejects unsynchronized
// samples.
type SubscriptionOptions struct {
	Source           *[6]byte
	NominalFrequency uint16 // zero uses 50; only 50 and 60 are supported
	CounterModulus   uint32 // zero derives it from SCL and nominal frequency
	Timeout          time.Duration
	SyncPolicy       SyncPolicy
}

// Clone returns an independent copy of the engineered VLAN and layout metadata.
func (p Profile) Clone() Profile {
	if p.VLAN != nil {
		vlan := *p.VLAN
		p.VLAN = &vlan
	}
	p.Layout = p.Layout.Clone()
	return p
}

// SubscriptionConfig validates the layout and derives subscriber filters and counter
// modulus from the profile. Explicit CounterModulus overrides the derived value;
// synchronization policy remains local.
func (p Profile) SubscriptionConfig(options SubscriptionOptions) (SubscriptionConfig, error) {
	config, err := p.pduSubscriptionConfig(options)
	if err != nil {
		return SubscriptionConfig{}, err
	}
	config.Destination, config.Source, config.APPID = p.Destination, options.Source, p.APPID
	config.RequireUntagged = p.VLAN == nil
	if p.VLAN != nil {
		id := p.VLAN.ID
		config.VLANID = &id
	}
	return config, nil
}

// PDUSubscriptionConfig derives the SV identity, payload length and counter
// policy for NewPDUSubscriber. The transport supplies source and APPID filters;
// options.Source must be nil.
func (p Profile) PDUSubscriptionConfig(options SubscriptionOptions) (SubscriptionConfig, error) {
	if options.Source != nil {
		return SubscriptionConfig{}, fmt.Errorf("sv: PDU subscription does not accept a MAC source")
	}
	return p.pduSubscriptionConfig(options)
}

func (p Profile) pduSubscriptionConfig(options SubscriptionOptions) (SubscriptionConfig, error) {
	if err := p.Layout.Validate(); err != nil {
		return SubscriptionConfig{}, err
	}
	hz := options.NominalFrequency
	if hz == 0 {
		hz = 50
	}
	if hz != 50 && hz != 60 || options.SyncPolicy > AnySynchronization || options.Timeout < 0 {
		return SubscriptionConfig{}, fmt.Errorf("sv: invalid subscription options")
	}
	modulus := options.CounterModulus
	if modulus == 0 {
		switch p.SampleMode {
		case 0:
			modulus = uint32(p.SampleRate) * uint32(hz)
		case 1:
			modulus = uint32(p.SampleRate)
		case 2:
			modulus = 65536
		default:
			return SubscriptionConfig{}, fmt.Errorf("sv: invalid sample mode")
		}
	}
	if modulus < 2 || modulus > 65536 {
		return SubscriptionConfig{}, fmt.Errorf("sv: sample counter modulus outside 2..65536; configure explicitly")
	}
	config := SubscriptionConfig{
		SVID: p.SVID, ConfRev: p.ConfRev, DataLength: p.Layout.Size, CounterModulus: modulus,
		Timeout: options.Timeout, AllowUnsynchronized: options.SyncPolicy == AnySynchronization,
		RequireGlobalSync: options.SyncPolicy == GlobalSynchronized, AllowRestartAfterTimeout: true,
	}
	if p.WithDataSet {
		config.DataSet = p.DataSet
	}
	return config, nil
}

// NewFrame constructs independent ASDU buffers. The caller supplies actual
// samples, counters and synchronization; they are not inferred from wall time.
func (p Profile) NewFrame(source [6]byte) (Frame, error) {
	pdu, err := p.NewPDU()
	if err != nil {
		return Frame{}, err
	}
	f := Frame{Destination: p.Destination, Source: source, APPID: p.APPID, PDU: pdu}
	if p.VLAN != nil {
		vlan := *p.VLAN
		f.VLAN = &vlan
	}
	if _, err := EncodeFrame(f); err != nil {
		return Frame{}, err
	}
	return f, nil
}

// NewPDU allocates the engineered ASDUs without Ethernet metadata. It can
// supply an application transport such as R-SV. Populate samples, counters
// and synchronization metadata from the acquisition source.
func (p Profile) NewPDU() (PDU, error) {
	if err := p.Layout.Validate(); err != nil {
		return PDU{}, err
	}
	if p.ASDUCount < 1 || p.ASDUCount > MaxASDUs || p.ConfRev == 0 || p.SampleRate == 0 || p.SampleMode > 2 {
		return PDU{}, fmt.Errorf("sv: invalid engineered stream")
	}
	pdu := PDU{ASDUs: make([]ASDU, 0, p.ASDUCount)}
	for i := 0; i < p.ASDUCount; i++ {
		a := ASDU{SVID: p.SVID, ConfRev: p.ConfRev, Data: make([]byte, p.Layout.Size)}
		if p.WithDataSet {
			a.DataSet = p.DataSet
		}
		if p.WithRate {
			rate := p.SampleRate
			a.SampleRate = &rate
		}
		if p.ModePresent {
			mode := p.SampleMode
			a.SampleMode = &mode
		}
		if p.WithTime {
			a.RefreshTime = &[8]byte{}
		}
		if p.WithIdentity {
			a.GMIdentity = &[8]byte{}
		}
		pdu.ASDUs = append(pdu.ASDUs, a)
	}
	if _, err := EncodePDU(pdu); err != nil {
		return PDU{}, err
	}
	return pdu, nil
}

// ValidateFrame runs before Subscriber.Process: a bad later ASDU must not
// advance a counter, partly replace samples, or refresh the receive deadline.
func (p Profile) ValidateFrame(frame Frame) error {
	return p.ValidatePDU(frame.PDU)
}

// ValidatePDU checks every ASDU against the engineered stream, including the
// ASDU count and optional fields. Use it before processing a received APDU.
func (p Profile) ValidatePDU(pdu PDU) error {
	if len(pdu.ASDUs) != p.ASDUCount {
		return fmt.Errorf("%w: noASDU differs from SCL", ErrConfiguration)
	}
	for _, a := range pdu.ASDUs {
		if a.SVID != p.SVID || a.ConfRev != p.ConfRev || len(a.Data) != p.Layout.Size ||
			(p.WithDataSet && a.DataSet != p.DataSet) || (!p.WithDataSet && a.DataSet != "") ||
			(p.WithTime != (a.RefreshTime != nil)) || (p.WithRate != (a.SampleRate != nil)) || (p.WithIdentity != (a.GMIdentity != nil)) ||
			(a.SampleRate != nil && *a.SampleRate != p.SampleRate) || (a.SampleMode != nil && *a.SampleMode != p.SampleMode) {
			return fmt.Errorf("%w: ASDU differs from engineered profile", ErrConfiguration)
		}
	}
	return nil
}

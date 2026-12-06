// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"context"

	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/sv"
)

// NewGOOSEPublisher configures the standard GOOSE state and retransmission
// scheduler to send authenticated UDP datagrams through s.
func (s *Sender) NewGOOSEPublisher(cfg goose.PDUPublisherConfig) (*goose.Publisher, error) {
	if s.cfg.Service != GOOSE {
		return nil, ErrRoute
	}
	simulation := s.cfg.Simulation || cfg.PDU.Simulation
	return goose.NewPDUPublisher(func(ctx context.Context, apdu []byte) error {
		return s.send(ctx, apdu, simulation)
	}, cfg)
}

// NewSVPublisher configures the standard SV scheduler and sample counters to
// send authenticated UDP datagrams through s.
func (s *Sender) NewSVPublisher(cfg sv.PDUPublisherConfig) (*sv.Publisher, error) {
	if s.cfg.Service != SV {
		return nil, ErrRoute
	}
	return sv.NewPDUPublisher(s.SendAPDU, cfg)
}

// RunGOOSE supplies verified messages to an application GOOSE subscription.
// The subscription must have been created with goose.NewPDUSubscriber.
func (r *Receiver) RunGOOSE(ctx context.Context, sub *goose.Subscriber) error {
	if r.cfg.Service != GOOSE || sub == nil {
		return ErrRoute
	}
	return sub.RunPDUs(ctx, func(ctx context.Context) (goose.PDU, error) {
		message, err := r.Read(ctx)
		if err != nil {
			return goose.PDU{}, err
		}
		return *message.Goose, nil
	})
}

// RunSV supplies verified messages to an application SV subscription. The
// subscription must have been created with sv.NewPDUSubscriber.
func (r *Receiver) RunSV(ctx context.Context, sub *sv.Subscriber) error {
	if r.cfg.Service != SV || sub == nil {
		return ErrRoute
	}
	return sub.RunPDUs(ctx, func(ctx context.Context) (sv.PDU, error) {
		message, err := r.Read(ctx)
		if err != nil {
			return sv.PDU{}, err
		}
		return *message.Samples, nil
	})
}

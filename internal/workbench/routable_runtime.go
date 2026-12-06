// SPDX-License-Identifier: GPL-3.0-or-later
package workbench

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"

	"github.com/mababaNiubi/go-iec61850/data"
	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/rsession"
	"github.com/mababaNiubi/go-iec61850/simulator"
	"github.com/mababaNiubi/go-iec61850/sv"
)

type RoutableValue struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Value   any    `json:"value"`
	Display string `json:"display"`
}

type RoutableReading struct {
	Kind           string          `json:"kind"`
	Time           time.Time       `json:"time"`
	ValidUntil     time.Time       `json:"validUntil,omitzero"`
	SourceTime     time.Time       `json:"sourceTime,omitzero"`
	StateNumber    *uint32         `json:"stNum,omitempty"`
	SequenceNumber *uint32         `json:"sqNum,omitempty"`
	SampleCount    *uint16         `json:"smpCnt,omitempty"`
	SampleSync     *uint8          `json:"smpSynch,omitempty"`
	ASDUs          int             `json:"asdus,omitempty"`
	Values         []RoutableValue `json:"values"`
}

// Keep immutable latest APDU data while the route runs. Rendering and decoding
// fields for JSON happen only when a browser requests a snapshot.
type routableSample struct {
	kind      string
	at, until time.Time
	goose     *goose.PDU
	sv        *sv.ASDU
	asdus     int
}

func (r *routableRun) snapshot() RoutableStatus {
	r.mu.Lock()
	out, last, highest := r.status, r.latest, r.highest
	r.mu.Unlock()
	if out.Stats.Authenticated > 0 || out.Stats.Sent > 0 {
		out.Stats.LastSPDU = &highest
	}
	if r.applicationErrors != nil {
		out.Stats.ApplicationErrors += r.applicationErrors()
	}
	if last == nil {
		return out
	}
	view := &RoutableReading{Kind: last.kind, Time: last.at, ValidUntil: last.until, ASDUs: last.asdus, Values: []RoutableValue{}}
	if last.goose != nil {
		g := last.goose
		view.StateNumber, view.SequenceNumber = &g.StateNumber, &g.SequenceNumber
		view.SourceTime, _ = data.UTCFromBytes(g.Timestamp).Time()
		for i, value := range g.Values {
			name := "FCDA " + strconv.Itoa(i+1)
			if i < len(r.stream.members) {
				name = r.stream.members[i]
			}
			view.Values = append(view.Values, RoutableValue{name, value.Kind().String(), ValueJSON(value), value.String()})
		}
	} else if sample := last.sv; sample != nil {
		view.SampleCount, view.SampleSync = &sample.SampleCount, &sample.SampleSync
		if sample.RefreshTime != nil {
			view.SourceTime, _ = data.UTCFromBytes(*sample.RefreshTime).Time()
		}
		for _, member := range r.stream.sv.Layout.Members {
			for _, field := range member.Fields {
				name := member.Name
				if member.Domain != "local" {
					name = member.Domain + "/" + name
				}
				if field.Path != "" {
					name += "." + field.Path
				}
				value, err := field.Decode(sample.Data)
				if err != nil {
					view.Values = append(view.Values, RoutableValue{Name: name, Type: field.Basic, Display: err.Error()})
					continue
				}
				view.Values = append(view.Values, RoutableValue{name, field.Basic, ValueJSON(value), value.String()})
			}
		}
	}
	out.Last = view
	return out
}

func (r *routableRun) prepare(d *device, conn *net.UDPConn, id routableEpochID, epoch *routableEpoch, socket routableSocket, key rsession.Key, opt RoutableOptions) (func(context.Context) error, error) {
	if opt.Role == "publish" {
		sender, err := rsession.NewSender(conn, rsession.SenderConfig{
			Remote: socket.address, Service: id.service, APPID: id.appID, Key: key, Simulation: opt.Simulation,
			FirstSequence: epoch.next.Load(),
			SaveNext: func(_ context.Context, n uint64) error {
				epoch.next.Store(n)
				return nil
			},
		})
		if err != nil {
			return nil, err
		}
		return r.publisher(d, sender, epoch, opt.NominalFrequency)
	}
	receiver, err := rsession.NewReceiver(conn, rsession.ReceiverConfig{
		Peer: socket.peer, Service: id.service, APPID: id.appID, AllowSimulation: opt.Simulation,
		Keys: []rsession.ReceiveKey{{Key: key, Replay: epoch.replay}}, OnReject: r.rejectDatagram,
	})
	if err != nil {
		return nil, err
	}
	// Late packets just after a route is reopened cannot turn prior accepted
	// sequences into apparent losses in the new run.
	r.first = epoch.replay.Snapshot().Highest
	return r.subscriber(receiver, opt)
}

func (r *routableRun) publisher(d *device, sender *rsession.Sender, epoch *routableEpoch, hz uint16) (func(context.Context) error, error) {
	if stream := r.stream.goose; stream != nil {
		return func(ctx context.Context) error {
			return stream.RunPDUs(ctx, func(ctx context.Context, raw []byte) error {
				pdu, err := goose.DecodePDU(raw)
				if err != nil {
					return err
				}
				if err := sender.SendAPDU(ctx, raw); err != nil {
					return err
				}
				r.sent(epoch, &routableSample{kind: "published", at: time.Now().UTC(), goose: &pdu})
				return nil
			})
		}, nil
	}
	profile := r.stream.sv
	if _, err := profile.PDUSubscriptionConfig(sv.SubscriptionOptions{NominalFrequency: hz}); err != nil {
		return nil, err
	}
	source, err := simulator.ModelSVSource(d.ied, profile)
	if err != nil {
		return nil, err
	}
	source.NominalFrequency = hz
	source.Enabled = nil // The workbench route owns its software source lifecycle.
	return func(ctx context.Context) error {
		return simulator.RunSampledValuesPDUs(ctx, source, func(ctx context.Context, pdu sv.PDU) error {
			if err := sender.SendSV(ctx, pdu); err != nil {
				return err
			}
			sample := pdu.ASDUs[len(pdu.ASDUs)-1].Clone()
			r.sent(epoch, &routableSample{kind: "published", at: time.Now().UTC(), sv: &sample, asdus: len(pdu.ASDUs)})
			return nil
		})
	}, nil
}

func (r *routableRun) subscriber(receiver *rsession.Receiver, opt RoutableOptions) (func(context.Context) error, error) {
	if stream := r.stream.goose; stream != nil {
		sub, err := stream.NewPDUSubscriber(opt.Simulation)
		if err != nil {
			return nil, err
		}
		r.applicationErrors = func() uint64 {
			stats := sub.Stats()
			return stats.Rejected + stats.Filtered
		}
		return func(ctx context.Context) error {
			run := func() error {
				return sub.RunPDUs(ctx, func(ctx context.Context) (goose.PDU, error) {
					msg, err := r.read(ctx, receiver)
					if err != nil {
						return goose.PDU{}, err
					}
					return *msg.Goose, nil
				})
			}
			return observeRoutable(run, sub.Events(), func(e goose.Event) {
				r.recordReading(&routableSample{kind: e.Kind.String(), at: e.ReceivedAt, until: e.ValidUntil, goose: &e.Frame.PDU}, 0)
			})
		}, nil
	}
	profile := r.stream.sv
	cfg, err := profile.PDUSubscriptionConfig(sv.SubscriptionOptions{NominalFrequency: opt.NominalFrequency, SyncPolicy: sv.AnySynchronization})
	if err != nil {
		return nil, err
	}
	sub, err := sv.NewPDUSubscriber(cfg)
	if err != nil {
		return nil, err
	}
	r.applicationErrors = func() uint64 {
		stats := sub.Stats()
		return stats.Rejected + stats.Filtered
	}
	return func(ctx context.Context) error {
		run := func() error {
			return sub.RunPDUs(ctx, func(ctx context.Context) (sv.PDU, error) {
				for {
					msg, err := r.read(ctx, receiver)
					if err != nil {
						return sv.PDU{}, err
					}
					if err := profile.ValidatePDU(*msg.Samples); err != nil {
						r.mu.Lock()
						r.status.Stats.ApplicationErrors++
						r.status.LastRejection = &RoutableRejection{Time: time.Now().UTC(), Peer: msg.Peer.String(), Reason: err.Error()}
						r.mu.Unlock()
						continue
					}
					return *msg.Samples, nil
				}
			})
		}
		return observeRoutable(run, sub.Events(), func(e sv.Event) {
			r.recordReading(&routableSample{
				kind: e.Kind.String(), at: e.ReceivedAt, until: e.ValidUntil, sv: &e.ASDU, asdus: len(e.Frame.PDU.ASDUs),
			}, e.MissingSamples)
		})
	}, nil
}

func observeRoutable[T any](run func() error, events <-chan T, consume func(T)) error {
	done := make(chan error, 1)
	go func() { done <- run() }()
	for {
		select {
		case err := <-done:
			return err
		case event := <-events:
			consume(event)
		}
	}
}

func (r *routableRun) sent(epoch *routableEpoch, sample *routableSample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Stats.Sent++
	r.highest = uint32(epoch.next.Load() - 1)
	r.latest = sample
}

func (r *routableRun) read(ctx context.Context, receiver *rsession.Receiver) (rsession.Received, error) {
	message, err := receiver.Read(ctx)
	if err != nil {
		return message, err
	}
	r.observeSequence(message.Number)
	return message, nil
}

func (r *routableRun) observeSequence(number uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := &r.status.Stats
	switch {
	case stats.Authenticated == 0:
		r.first = max(r.first, number)
		r.highest = r.first
		if number < r.first {
			stats.OutOfOrder++
		}
	case number > r.highest:
		stats.MissingDatagrams += uint64(number - r.highest - 1)
		r.highest = number
	case number < r.highest:
		stats.OutOfOrder++
		// The replay window has already excluded duplicates.
		if number > r.first && stats.MissingDatagrams > 0 {
			stats.MissingDatagrams--
		}
	}
	stats.Authenticated++
}

func (r *routableRun) rejectDatagram(rejection *rsession.DatagramError) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := &r.status.Stats
	switch {
	case errors.Is(rejection, rsession.ErrAuthentication):
		stats.AuthFailures++
	case errors.Is(rejection, rsession.ErrKeyUnavailable):
		stats.UnknownKeys++
	case errors.Is(rejection, rsession.ErrReplay):
		stats.Replays++
	default:
		stats.OtherRejected++
	}
	r.status.LastRejection = &RoutableRejection{Time: time.Now().UTC(), Peer: rejection.Peer.String(), Reason: rejection.Err.Error()}
}

func (r *routableRun) recordReading(latest *routableSample, missing uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Stats.MissingSamples += uint64(missing)
	r.latest = latest
}

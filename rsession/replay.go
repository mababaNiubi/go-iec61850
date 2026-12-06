// SPDX-License-Identifier: GPL-3.0-or-later
package rsession

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// ErrReplay indicates a duplicate sequence number or a number outside the
// replay window. A sender rotates its key before the sequence wraps.
var ErrReplay = errors.New("rsession: duplicate or old session sequence")

// ReplayState is a checkpoint of one sender's 64-packet window under one
// key. A zero bitmap denotes a fresh key epoch. Bit zero marks Highest.
type ReplayState struct {
	Highest uint32
	Bitmap  uint64
}

// ReplayWindow records authenticated sequence numbers from one sender/key.
// Keep it across socket reopenings. Use a fresh key on process restart or
// restore a checkpoint saved before the last packet was delivered.
type ReplayWindow struct {
	mu    sync.Mutex
	state ReplayState
	save  func(context.Context, ReplayState) error
}

// NewReplayWindow restores a checkpoint or starts a new key epoch. If save
// is provided, it must commit the checkpoint before returning nil. A failed
// save prevents delivery and leaves the in-memory window unchanged.
func NewReplayWindow(state ReplayState, save func(context.Context, ReplayState) error) (*ReplayWindow, error) {
	if state.Bitmap == 0 && state.Highest != 0 ||
		state.Bitmap != 0 && state.Bitmap&1 == 0 ||
		state.Highest < 63 && state.Bitmap>>(state.Highest+1) != 0 {
		return nil, fmt.Errorf("rsession: invalid replay checkpoint")
	}
	return &ReplayWindow{state: state, save: save}, nil
}

// Snapshot returns a copy of the current checkpoint.
func (w *ReplayWindow) Snapshot() ReplayState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

// accept is called only after authenticating and decoding the APDU. It holds
// the window across save so concurrent readers cannot deliver a sequence
// twice. The save callback must not reenter this window.
func (w *ReplayWindow) accept(ctx context.Context, number uint32) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	next := w.state
	switch {
	case next.Bitmap == 0:
		next = ReplayState{Highest: number, Bitmap: 1}
	case number > next.Highest:
		next.Bitmap = next.Bitmap<<(number-next.Highest) | 1
		next.Highest = number
	default:
		delta := next.Highest - number
		if delta >= 64 || next.Bitmap&(uint64(1)<<delta) != 0 {
			return ErrReplay
		}
		next.Bitmap |= uint64(1) << delta
	}
	if w.save != nil {
		if err := w.save(ctx, next); err != nil {
			return fmt.Errorf("rsession: save replay checkpoint: %w", err)
		}
	}
	w.state = next
	return nil
}

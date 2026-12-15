package cli

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// ClientLocalEdges use the existing sessions socket. Arm returns only
// after the observer has verified the blocked child and armed its watch.
// BeforeReap waits for independent kernel observation, without an exit hint.
type ClientLocalEdges struct {
	Arm        func(context.Context, hostrelay.ClientHandoff) (hostrelay.ClientRecord, error)
	BeforeReap func(context.Context, hostrelay.ClientRecord) error
}

// ClientLocal is optional for legacy streams and required once negotiated.
type ClientLocal struct{ edges ClientLocalEdges }

// NewClientLocal requires both sides of the child lifetime barrier.
func NewClientLocal(edges ClientLocalEdges) (*ClientLocal, error) {
	if edges.Arm == nil || edges.BeforeReap == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	return &ClientLocal{edges: edges}, nil
}

// Arm verifies the returned binding before the caller releases its child.
func (l *ClientLocal) Arm(ctx context.Context, handoff hostrelay.ClientHandoff) (hostrelay.ClientRecord, error) {
	if l == nil || l.edges.Arm == nil || ctx.Err() != nil {
		return hostrelay.ClientRecord{}, fleet.ErrRulingsUnavailable
	}
	if !handoff.Valid() {
		return hostrelay.ClientRecord{}, fleet.ErrStaleRuling
	}
	r, err := l.edges.Arm(ctx, handoff)
	if err != nil || !handoff.Bound(r) || ctx.Err() != nil {
		return hostrelay.ClientRecord{}, fleet.ErrStaleRuling
	}
	return r, nil
}

// BeforeReap gives the observer its opportunity even on immediate exit.
func (l *ClientLocal) BeforeReap(ctx context.Context, r hostrelay.ClientRecord) error {
	if l == nil || l.edges.BeforeReap == nil || r.State != hostrelay.ClientLive {
		return fleet.ErrRulingsUnavailable
	}
	if err := l.edges.BeforeReap(ctx, r); err != nil {
		return fmt.Errorf("observe client exit: %w", err)
	}
	return nil
}

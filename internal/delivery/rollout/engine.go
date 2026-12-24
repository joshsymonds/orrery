package rollout

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
)

// Hooks is what the controller supplies.
type Hooks interface {
	// Save makes state durable before it returns. It must refuse a state whose Version is not one more than the
	// Version it holds, which keeps two controllers from acting on the same record.
	Save(ctx context.Context, state State) error
	// Permit decides whether one write may happen now, from current grants, policy, timing, holds, checks and assembly.
	// It is asked before an intent is recorded and again immediately before the write. A *Refusal is
	// shown as a Wait. Any other error also prevents the write.
	Permit(ctx context.Context, request Request) (Permit, error)
	// Retrieve writes the accepted executable with digest to out, from trusted storage or one shared build. It is
	// called only when the Store does not hold it.
	Retrieve(ctx context.Context, digest string, out io.Writer) error
	// Report passes on a recorded event. It is repeated with the same Event.ID until it returns nil once.
	Report(ctx context.Context, event Event) error
}

// Request is one write to be authorized.
type Request struct {
	Release     string
	Effect      string
	Action      Action
	Step        Step
	Stage       string
	Destination Destination
	// Digest is what the write installs or activates, and Before is what the destination was seen to hold.
	Digest string
	Before string
	// Approvals are what the Permit must confirm.
	Approvals []string
}

// Permit is a fresh authorization of one write.
type Permit struct {
	// Approvals are the approvals in force.
	Approvals []string
	// Expires ends the permit. A zero time means that it does not end by itself.
	Expires time.Time
}

// Refusal is an answer from Permit that can change later.
type Refusal struct {
	Reason string
	// Next is when to ask again, such as the next opening of a window. It is zero when no time is known.
	Next time.Time
}

// Error returns the reason.
func (r *Refusal) Error() string { return r.Reason }

// Engine carries out rollouts.
type Engine struct {
	// Store holds the accepted executables and the ones they replaced.
	Store publication.Store
	Clock clock.Clock
	Hooks Hooks
}

var errUnimplemented = errors.New("rollout: not implemented")

// Start records a rollout of plan and saves it. recorded is the State already held for the Release, or nil. Starting
// the same plan again returns it unchanged, and a different plan is refused, so nothing joins a frozen Release.
func (e Engine) Start(_ context.Context, plan Plan, _ *State) (State, error) {
	return State{Plan: plan}, errUnimplemented
}

// Advance carries the rollout as far as it can go now, and returns the last saved State. It reconciles what an earlier
// call left uncertain before it writes. It returns when the rollout is complete, stopped, or waiting. Call it again
// at the earliest Wait.Until, or when a reason for a Wait may have changed.
func (e Engine) Advance(_ context.Context, state State) (State, error) {
	return state, errUnimplemented
}

// Retry answers a Stop: the failed or uncertain part is examined again. Earlier results are kept.
func (e Engine) Retry(_ context.Context, state State, _ Decision) (State, error) {
	return state, errUnimplemented
}

// Rollback requests that decision.Rollback be restored to what they held before this Release. It ends all expansion.
// Advance then carries it out, under the rollback's own approvals and verification.
func (e Engine) Rollback(_ context.Context, state State, _ Decision) (State, error) {
	return state, errUnimplemented
}

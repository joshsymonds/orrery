package rollout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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
	// It is asked before an intent is recorded and again immediately before the write. A *RefusalError is shown as a
	// Wait. Any other error also prevents the write.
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
	// Grants name the owner instructions that they come from, where the controller knows them.
	Grants []string
	// Expires ends the permit. A zero time means that it does not end by itself.
	Expires time.Time
}

// RefusalError is an answer from Permit that can change later.
type RefusalError struct {
	Reason string
	// Next is when to ask again, such as the next opening of a window. It is zero when no time is known.
	Next time.Time
	// Needs names the approvals or definitions that only a decision supplies.
	Needs []string
	// Obsolete is set when what was planned is no longer approved, so that somebody has to approve it again or plan
	// something else.
	Obsolete bool
}

// Error returns the reason.
func (r *RefusalError) Error() string { return r.Reason }

// Engine carries out rollouts.
type Engine struct {
	// Store holds the accepted executables and the ones they replaced.
	Store publication.Store
	Clock clock.Clock
	Hooks Hooks
	// Outside runs an activation or a verification, which can take as long as its deadline. The controller can let other
	// decisions about the same record go on meanwhile, but no other call for this rollout. Nil runs it directly. After an
	// error the call ends, and the next one finds the step as an interruption leaves it.
	Outside func(ctx context.Context, step func()) error
}

// Start records a rollout of plan and saves it. recorded is the State already held for the Release, or nil. Starting
// the same plan again returns it unchanged, and a different plan is refused, so nothing joins a frozen Release.
func (e Engine) Start(ctx context.Context, plan Plan, recorded *State) (State, error) {
	if recorded != nil {
		same, err := equal(recorded.Plan, plan)
		if err != nil {
			return *recorded, err
		}
		if !same {
			return *recorded, fmt.Errorf("rollout: release %s is frozen, start another release for a different plan",
				recorded.Plan.Release)
		}
		return *recorded, nil
	}
	if err := plan.Validate(); err != nil {
		return State{}, err
	}
	state := State{Plan: plan}
	for _, stage := range plan.Stages {
		for _, d := range stage.Destinations {
			state.Effects = append(state.Effects,
				newEffect(plan.Release, Publish, d.ID, plan.Artifact.Digest, d.Expect))
		}
	}
	r, err := e.load(State{})
	if err != nil {
		return State{}, err
	}
	r.state = state
	return r.end(ctx, nil)
}

// Advance carries the rollout as far as it can go now, and returns the last saved State. It reconciles what an earlier
// call left uncertain before it writes. It returns when the rollout is complete, stopped, or waiting. Call it again
// at the earliest Wait.Until, or when a reason for a Wait may have changed. An error means that the call was cut
// short, by the end of ctx or a hook that failed. Advance again from the recorded State.
func (e Engine) Advance(ctx context.Context, state State) (State, error) {
	r, err := e.load(state)
	if err != nil {
		return state, err
	}
	return r.end(ctx, r.advance(ctx))
}

// ReadBack establishes the result of each write that is still unknown, and writes nothing to any destination. It serves
// a Release that may no longer go on.
func (e Engine) ReadBack(ctx context.Context, state State) (State, error) {
	r, err := e.load(state)
	if err != nil {
		return state, err
	}
	r.state.Waits = nil
	return r.end(ctx, r.readBack(ctx, Publish, Rollback))
}

// Retry answers a Stop: the failed or uncertain part is examined again by the next Advance. Earlier results are kept.
// After a Stop because the destination had changed, what it holds now may be replaced. With decision.Verify only the
// health of a confirmed effect is examined again.
func (e Engine) Retry(ctx context.Context, state State, decision Decision) (State, error) {
	decision.Rollback = nil
	r, repeated, err := e.decide(state, decision)
	if err != nil || repeated {
		return state, err
	}
	if decision.Verify && !state.verifiable() {
		return state, errors.New(
			"rollout: no confirmed effect stopped at its health, so there is nothing to verify again",
		)
	}
	if state.Stop == nil {
		return state, errors.New("rollout: nothing is stopped, advance the rollout instead")
	}
	if e := r.state.effect(Publish, state.Stop.Destination); state.Stop.Changed && e != nil && e.Receipt == nil {
		// The decision covers what the destination holds now. Offline, the first look settles it.
		e.Expect = ""
		if held, lookErr := publication.Look(r.state.destination(e.Destination).Path); lookErr == nil {
			e.Expect = held.Digest
		}
	}
	return r.end(ctx, nil)
}

// verifiable reports whether what stopped is the health of a confirmed effect. An activation that failed or whose
// result is unknown would have to run again, which verification must not cause.
func (s State) verifiable() bool {
	if s.Stop == nil {
		return false
	}
	for n := range s.Effects {
		e := &s.Effects[n]
		if e.ID != s.Stop.Effect {
			continue
		}
		last := latest(e.Activations)
		return e.Receipt != nil && len(e.Verifications) > 0 &&
			(len(s.destination(e.Destination).Activate) == 0 || last != nil && last.Outcome == Confirmed)
	}
	return false
}

// Rollback requests that decision.Rollback be restored to what they held before this Release. It ends all expansion.
// Advance then carries it out, under the rollback's own approvals and verification.
func (e Engine) Rollback(ctx context.Context, state State, decision Decision) (State, error) {
	if len(decision.Rollback) == 0 {
		return state, errors.New("rollout: name the destinations to restore")
	}
	r, repeated, err := e.decide(state, decision)
	if err != nil || repeated {
		return state, err
	}
	for _, id := range decision.Rollback {
		published := r.state.effect(Publish, id)
		switch {
		case published == nil:
			return state, fmt.Errorf("rollout: destination %q is not in this release", id)
		case r.state.effect(Rollback, id) != nil:
			return state, fmt.Errorf("rollout: a rollback of %s is already recorded, advance or retry it", id)
		case published.Receipt == nil:
			return state, fmt.Errorf("rollout: this release has no confirmed effect at %s to roll back", id)
		case !published.Receipt.Changed || published.Receipt.Before == publication.Absent:
			return state, fmt.Errorf("rollout: this release replaced no earlier executable at %s", id)
		case r.state.destination(id).Rollback == nil:
			return state, fmt.Errorf("rollout: the plan defines no rollback for %s", id)
		}
		r.state.Effects = append(r.state.Effects, newEffect(
			r.state.Plan.Release, Rollback, id, published.Receipt.Before, published.Digest))
	}
	return r.end(ctx, nil)
}

// Drop gives up destinations that nobody wants this Release at any more. A destination that has the content, or may have
// it, is not given up. A Stop at one that is goes with it.
func (e Engine) Drop(ctx context.Context, state State, destinations []string) (State, error) {
	r, err := e.load(state)
	if err != nil {
		return state, err
	}
	var last *Effect
	for _, id := range destinations {
		if !r.state.Droppable([]string{id}) {
			continue
		}
		last = r.state.effect(Publish, id)
		r.state.Dropped = append(r.state.Dropped, id)
		r.state.Waits = slices.DeleteFunc(r.state.Waits, func(w Wait) bool { return w.Destination == id })
		if r.state.Stop != nil && r.state.Stop.Destination == id {
			r.state.Stop = nil
		}
	}
	if last != nil && len(r.state.Receipts()) > 0 {
		r.complete(last)
	}
	return r.end(ctx, nil)
}

// decide records decision and clears the Stop it answers. It reports whether the same decision is already recorded.
func (e Engine) decide(state State, decision Decision) (*run, bool, error) {
	if decision.ID == "" || decision.Actor == "" || decision.Reason == "" {
		return nil, false, errors.New("rollout: a decision needs an id, an actor and a reason")
	}
	for _, d := range state.Decisions {
		if d.ID != decision.ID {
			continue
		}
		if d.Actor == decision.Actor && d.Reason == decision.Reason && d.Verify == decision.Verify &&
			slices.Equal(d.Rollback, decision.Rollback) {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("rollout: decision %s was already used for something else", decision.ID)
	}
	r, err := e.load(state)
	if err != nil {
		return nil, false, err
	}
	decision.Cleared, decision.At = r.state.Stop, r.now()
	r.state.Decisions = append(r.state.Decisions, decision)
	r.state.Stop, r.state.Waits = nil, nil
	return r, false, nil
}

package rollout

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/capture"
)

// startWithin bounds the time between a permit and the start of the command it is for.
const startWithin = time.Minute

// startTries is how often in a row a command that its host cannot start is tried before somebody has to decide.
const startTries = 3

// Commands is what the controller supplies to a Dispatcher.
type Commands interface {
	// SaveLedger makes the ledger durable, and refuses a Version that is not one more than the Version it holds.
	SaveLedger(ctx context.Context, ledger Ledger) error
	// Authorize decides freshly whether a command may have all these effects now. It is asked before an intent is
	// recorded and again when only the dispatch is left. The Permit names each Change.Authority it covers. A
	// *RefusalError is shown as a Wait. Any other error also prevents the dispatch.
	Authorize(ctx context.Context, request Authority) (Permit, error)
	// Claim takes every resource under one claim ID, across all Releases, or none of them. It returns a *RefusalError
	// that names the operation in the way.
	Claim(ctx context.Context, claim string, resources []Resource) error
	// Commit makes the claims outlast their holder, and fails if another operation has taken one over.
	Commit(ctx context.Context, claim string, resources []Resource) error
	// Free retires only this claim ID. A later retry has a different ID.
	Free(ctx context.Context, claim string) error
	// Prepare makes everything ready for the command under this durable identity, and starts nothing.
	Prepare(ctx context.Context, p Progress, execution string) error
	// Dispatch hands the prepared command over. It must not start after the given time.
	Dispatch(ctx context.Context, p Progress, d Dispatch, start Start) error
	// Await recovers the command by its identity and returns when it has ended. It never starts one that was not
	// dispatched, and makes sure that such a command cannot start later.
	Await(ctx context.Context, p Progress, execution string) (Ended, error)
	// StandDown ends the host's own watch over a dispatched command, unless the host has already acted.
	StandDown(ctx context.Context, p Progress, execution string) (*Recovered, error)
	// Run executes a read-only command afresh. It returns the command's durable identity with its result.
	Run(ctx context.Context, call Call, limit time.Duration) (string, capture.Result, error)
	// Report passes on a recorded event, repeatedly until it returns nil once.
	Report(ctx context.Context, event Event) error
}

// Authority is one command to be authorized.
type Authority struct {
	Release    string
	Transition Transition
	Changes    []Change
	// Restoring is set for a restoration, which rests on its own grants and is not held back by later acceptance.
	Restoring bool
}

// Start is the permission that a dispatched command carries with it.
type Start struct {
	// By is the last moment at which the command may start. It is never zero.
	By time.Time
	// RecoverAt is when the host judges for itself, if a recovery is planned.
	RecoverAt time.Time
	// RestoreUntil ends the host's permission to restore. A zero time together with Restore does not end.
	Restore      bool
	RestoreUntil time.Time
	Unattended   string
}

// Ended is what a durable command left behind.
type Ended struct {
	// NotStarted is certain, and stays so.
	NotStarted bool
	// Lost means that the command was accepted and its end cannot be known.
	Lost      bool
	Result    capture.Result
	Detail    string
	Recovered *Recovered
}

// Dispatcher carries out the transitions of a Release. It keeps nothing of its own.
type Dispatcher struct {
	Clock    clock.Clock
	Commands Commands
	// Outside runs a step that can take long. See Engine.Outside.
	Outside func(ctx context.Context, step func()) error
}

// pass is one call of a Dispatcher on one Ledger.
type pass struct {
	Dispatcher
	ledger, saved Ledger
	// judged are the transitions whose health this call has established itself.
	judged []string
}

func (d Dispatcher) open(l Ledger) (*pass, error) {
	saved, err := l.clone()
	if err != nil {
		return nil, err
	}
	working, err := l.clone()
	return &pass{Dispatcher: d, ledger: working, saved: saved}, err
}

func (r *pass) now() time.Time { return r.Clock.Now().UTC().Round(0) }

// Propose freezes a transition at the end of the Ledger. Proposing the same one again changes nothing.
func (d Dispatcher) Propose(ctx context.Context, l Ledger, t Transition) (Ledger, error) {
	if p := l.Find(t.ID); p != nil {
		same, err := equal(p.Transition, t)
		if err != nil || same {
			return l, err
		}
		return l, fmt.Errorf("rollout: transition %s is frozen, replace it with one that has its own id", t.ID)
	}
	if err := t.Validate(); err != nil {
		return l, fmt.Errorf("rollout: transition %s: %w", t.ID, err)
	}
	if err := l.admits(&t); err != nil {
		return l, fmt.Errorf("rollout: transition %s: %w", t.ID, err)
	}
	r, err := d.open(l)
	if err != nil {
		return l, err
	}
	for _, id := range t.Replaces {
		p := r.ledger.Find(id)
		if err = r.relinquish(ctx, p); err != nil {
			return l, fmt.Errorf("rollout: transition %s: %w", t.ID, err)
		}
		p.ReplacedBy, p.Wait = append(p.ReplacedBy, t.ID), nil
		// Its write has ended, so nothing keeps the resources from what replaces it.
		p.Releasing = true
	}
	r.ledger.Transitions = append(r.ledger.Transitions,
		Progress{Transition: t, Operation: l.operationID(t.ID)})
	return r.end(ctx)
}

// relinquish ends the watch of a host over a command that has not been judged yet. The host could otherwise put an
// earlier state back beside whatever replaces the command.
func (r *pass) relinquish(ctx context.Context, p *Progress) error {
	a, id := p.outstanding(), p.Transition.ID
	if p.Transition.Recovery == nil || a == nil || p.Stop != nil {
		return nil
	}
	limited, cancel := clock.WithTimeout(ctx, r.Clock, startWithin)
	defer cancel()
	done, err := r.Commands.StandDown(limited, *p, a.Execution)
	if err != nil {
		return fmt.Errorf("%s cannot be replaced while its host may still restore by itself: %w", id, err)
	}
	if a.Recovered = done; p.acted(a) {
		return fmt.Errorf("the host of %s acted by itself first; replace it once that is recorded: %s", id, done.Detail)
	}
	return nil
}

// admits holds a new transition against the earlier ones.
func (l *Ledger) admits(t *Transition) error {
	for _, id := range t.After {
		if l.Find(id) == nil {
			return fmt.Errorf("it comes after %q, which is not in this release", id)
		}
	}
	for _, id := range t.Replaces {
		p := l.Find(id)
		switch {
		case p == nil:
			return fmt.Errorf("it replaces %q, which is not in this release", id)
		case !p.settled():
			return fmt.Errorf("a write of %s may still have an effect, settle it first", id)
		case p.Confirmed():
			return fmt.Errorf("%s is confirmed, there is nothing to replace", id)
		}
	}
	if t.Restores != "" {
		return l.restorable(t)
	}
	if t.Reverses != "" {
		if err := l.reversible(t); err != nil {
			return err
		}
	}
	return l.unclaimed(t)
}

// reversible holds a reversal against what it undoes. Others may have built on that, so the resource can hold anything
// now. Its action differs, so a grant to publish does not cover it.
func (l *Ledger) reversible(t *Transition) error {
	p := l.Find(t.Reverses)
	if p == nil {
		return fmt.Errorf("it reverses %q, which is not in this release", t.Reverses)
	}
	undoes := false
	for _, c := range t.Changes {
		if c.Indirect && p.Transition.change(c.Resource) == nil {
			continue
		}
		held := p.Receipt(c.Resource)
		if held == nil || !held.Changed {
			return fmt.Errorf("%s has no confirmed change of %s to undo", t.Reverses, c.Key())
		}
		if held.Action == c.Action {
			return fmt.Errorf("give the reversal of %s an action of its own, not %q", c.Key(), c.Action)
		}
		undoes = true
	}
	if !undoes {
		return fmt.Errorf("it changes nothing that %s changed, so it reverses nothing", t.Reverses)
	}
	return nil
}

// unclaimed refuses a write that another transition of the Release still owes, and one that is a restoration in all but
// name.
func (l *Ledger) unclaimed(t *Transition) error {
	for n := range l.Transitions {
		p := &l.Transitions[n]
		if slices.Contains(t.Replaces, p.Transition.ID) || len(p.ReplacedBy) > 0 {
			continue
		}
		for _, c := range t.Changes {
			if p.Transition.change(c.Resource) != nil && p.Receipt(c.Resource) == nil {
				return fmt.Errorf("%s has not settled %s, replace that transition", p.Transition.ID, c.Key())
			}
		}
	}
	for _, c := range t.Changes {
		if by := l.replaced(t, c); by != "" {
			return fmt.Errorf(
				"%s would put back what %s replaced, so it must restore that transition, or reverse it if others built on it",
				c.Key(),
				by,
			)
		}
	}
	return nil
}

// replaced names the transition whose write took away the identity that c establishes, unless that write was itself
// taken back since. A reversal says which transition it undoes, so only the latest write is held against it.
func (l *Ledger) replaced(t *Transition, c Change) string {
	if c.keeps() {
		return ""
	}
	for n := range slices.Backward(l.Transitions) {
		p := &l.Transitions[n]
		if !p.wrote(c.Resource) {
			continue
		}
		if p.Transition.Restores == "" && p.Receipt(c.Resource).Before == c.Desired && !l.Undone(p) {
			return p.Transition.ID
		}
		if t.Reverses != "" {
			return ""
		}
	}
	return ""
}

func (l *Ledger) restorable(t *Transition) error {
	p := l.Find(t.Restores)
	if p == nil {
		return fmt.Errorf("it restores %q, which is not in this release", t.Restores)
	}
	for _, c := range t.Changes {
		held := p.Receipt(c.Resource)
		if c.keeps() && !p.wrote(c.Resource) {
			// The restoring command has this effect too, and what it would restore never went away.
			continue
		}
		if held == nil || !held.Changed {
			return fmt.Errorf(
				"%s has no confirmed change of %s to undo; if %s still holds the earlier identity, plan it"+
					" with that as both the expected and the desired one",
				t.Restores,
				c.Key(),
				c.Key(),
			)
		}
		if c.Expect != held.Identity {
			return fmt.Errorf("it may replace only what %s left at %s", t.Restores, c.Key())
		}
		if c.Desired != held.Before {
			return fmt.Errorf("it may put back only what %s replaced at %s, %q", t.Restores, c.Key(), held.Before)
		}
	}
	return nil
}

// Advance carries every transition as far as it can go now. It recovers what an earlier call left behind before it
// writes anything. It returns when all is done, stopped or waiting.
func (d Dispatcher) Advance(ctx context.Context, l Ledger) (Ledger, error) {
	for {
		done := l.done()
		next, err := d.each(ctx, l, (*pass).carry)
		if err != nil || next.done() == done {
			return next, err
		}
		// A transition can be waiting for one that was proposed after it and has now finished.
		l = next
	}
}

// ReadBack only establishes the results of dispatches that are unknown, and the health that the host of a command would
// otherwise judge. It serves a Release that may not go on.
func (d Dispatcher) ReadBack(ctx context.Context, l Ledger) (Ledger, error) {
	return d.each(ctx, l, func(r *pass, ctx context.Context, p *Progress) error {
		if p.Stop != nil || p.rests(r.now()) {
			return nil
		}
		a := p.outstanding()
		if a != nil || p.watched() {
			p.Wait = nil
		}
		if a != nil {
			if err := r.follow(ctx, p, a); err != nil {
				return err
			}
		}
		if p.Stop == nil && p.Wait == nil && p.watched() {
			return r.verify(ctx, p)
		}
		return nil
	})
}

func (d Dispatcher) each(
	ctx context.Context,
	l Ledger,
	step func(*pass, context.Context, *Progress) error,
) (Ledger, error) {
	r, err := d.open(l)
	if err != nil {
		return l, err
	}
	if failure := r.finish(ctx); failure != nil {
		return r.saved, failure
	}
	for n := range r.ledger.Transitions {
		if err = ctx.Err(); err != nil {
			return r.saved, fmt.Errorf("rollout: %w", context.Cause(ctx))
		}
		if failure := step(r, ctx, &r.ledger.Transitions[n]); failure != nil {
			return r.saved, failure
		}
	}
	return r.end(ctx)
}

// Decide answers a stopped transition. By itself a Decision has the failed or uncertain part examined again, and
// repeats a command only if its binding is repeatable and its earlier run has settled. With Verify it examines the
// health of a confirmed transition again and can lead to no write. With Settled it records the evidence that a command
// has ended for good. A complete final reading lets any required probes proceed.
func (d Dispatcher) Decide(ctx context.Context, l Ledger, id string, decision Decision) (Ledger, error) {
	if decision.ID == "" || decision.Actor == "" || decision.Reason == "" {
		return l, errors.New("rollout: a decision needs an id, an actor and a reason")
	}
	r, err := d.open(l)
	if err != nil {
		return l, err
	}
	p := r.ledger.Find(id)
	if p == nil {
		return l, fmt.Errorf("rollout: transition %q is not in this release", id)
	}
	for _, old := range p.Decisions {
		if old.ID == decision.ID {
			if old.Reason == decision.Reason && old.Verify == decision.Verify && old.Settled == decision.Settled {
				if p.Releasing {
					return r.end(ctx)
				}
				return l, nil
			}
			return l, fmt.Errorf("rollout: decision %s was already used for something else", decision.ID)
		}
	}
	if err = p.answer(decision, r.now()); err != nil {
		return l, fmt.Errorf("rollout: transition %s: %w", id, err)
	}
	if decision.Settled != "" {
		return r.settleCommand(ctx, p)
	}
	return r.end(ctx)
}

// Take one final reading while this command still owns the resource. A
// stopped writer can leave an unreadable resource. Preserve that uncertainty.
func (r *pass) settleCommand(ctx context.Context, p *Progress) (Ledger, error) {
	a := p.latest()
	// Settlement is the last read of the original dispatch. Never take a
	// new claim to support it, even if the resource is free now.
	if err := r.Commands.Commit(ctx, p.claim(), p.Transition.Resources()); err != nil {
		return r.saved, fmt.Errorf("rollout: cannot establish ownership for settlement: %w", err)
	}
	if err := r.read(ctx, p); err != nil {
		return r.saved, err
	}
	r.collect(p, a)
	if p.Confirmed() {
		a.close(Confirmed, a.Detail, r.now())
		p.Stop = nil
		p.checkReceipts(r.now())
	}
	p.Releasing = true
	return r.end(ctx)
}

// answerable says why a decision cannot be carried out.
func (p *Progress) answerable(decision Decision) error {
	if len(p.ReplacedBy) > 0 {
		return errors.New("it was replaced")
	}
	if p.latest().restorationPending() && decision.Settled == "" {
		return errors.New("settle the restoration supervisor first")
	}
	if decision.Verify && decision.Settled != "" {
		return errors.New("a decision has the health looked at again or settles a command, not both")
	}
	if decision.Verify {
		return p.verifiable()
	}
	a := p.outstanding()
	switch {
	case decision.Settled != "" && p.settled():
		return errors.New("the command is already settled")
	case decision.Settled != "" && (a == nil || !a.Returned):
		return errors.New("no ended command has an unknown result")
	case p.Stop == nil:
		return errors.New("nothing is stopped")
	case p.Stop.Expired:
		return errors.New("it expired, replace it")
	}
	return nil
}

func (p *Progress) verifiable() error {
	if !p.Confirmed() {
		return errors.New("its effects are not confirmed, so there is nothing to verify again")
	}
	if len(p.Transition.Probes)+len(p.Verifications) == 0 {
		return errors.New("it has no probe")
	}
	return nil
}

func (p *Progress) answer(decision Decision, now time.Time) error {
	if err := p.answerable(decision); err != nil {
		return err
	}
	a := p.outstanding()
	decision.Cleared, decision.At = p.Stop, now
	p.Decisions = append(p.Decisions, decision)
	if decision.Settled != "" {
		a.Settled = decision.Settled
		return nil
	}
	p.Stop, p.Wait, p.Doubts = nil, nil, nil
	if a != nil {
		a.Detached = p.settled()
		a.ReadBy, a.Judged, a.Answered = time.Time{}, a.Recovered != nil, true
	}
	if decision.Verify && p.Health() == Healthy {
		p.Verifications = append(p.Verifications, p.verification(now))
	}
	return nil
}

func (p *Progress) verification(now time.Time) Result {
	return Result{StartedAt: now, Deadline: now.Add(p.Transition.limit()), Outcome: Pending}
}

// save records the Ledger if it changed. The end of ctx does not prevent it.
func (r *pass) save(ctx context.Context) error {
	r.ledger.Version = r.saved.Version
	same, err := equal(r.ledger, r.saved)
	if err != nil || same {
		return err
	}
	r.ledger.Version++
	next, err := r.ledger.clone()
	if err != nil {
		return err
	}
	if err = r.Commands.SaveLedger(context.WithoutCancel(ctx), next); err != nil {
		return &hookError{fmt.Errorf("rollout: save ledger version %d: %w", next.Version, err)}
	}
	r.saved, err = next.clone()
	return err
}

// finish runs after saving the result and on restart, even for a stopped
// or completed transition. A lost Free reply or a failed acknowledgement
// leaves the same claim ID to retire. No new attempt starts until saved.
func (r *pass) finish(ctx context.Context) error {
	reportErr := r.report(ctx)
	released, err := r.ledger.ReleaseClaims(context.WithoutCancel(ctx), r.Commands.Free)
	if err != nil {
		return errors.Join(reportErr, &hookError{err})
	}
	if reportErr != nil || !released {
		return reportErr
	}
	return r.save(ctx)
}

// ReleaseClaims retires only the generations marked by durable results.
// Save the updated ledger on success. On failure replay from the saved one.
func (l *Ledger) ReleaseClaims(ctx context.Context, free func(context.Context, string) error) (bool, error) {
	released := false
	for n := range l.Transitions {
		p := &l.Transitions[n]
		if !p.Releasing {
			continue
		}
		if err := free(ctx, p.claim()); err != nil {
			return false, fmt.Errorf("rollout: free resources: %w", err)
		}
		p.Releasing = false
		p.ClaimGeneration++
		released = true
	}
	return released, nil
}

func (r *pass) report(ctx context.Context) error {
	for len(r.ledger.Unreported) > 0 {
		if err := r.Commands.Report(ctx, r.ledger.Unreported[0]); err != nil {
			return &hookError{errors.Join(fmt.Errorf("rollout: report: %w", err), r.save(ctx))}
		}
		r.ledger.Unreported = slices.Delete(r.ledger.Unreported, 0, 1)
	}
	r.ledger.Unreported = nil
	return r.save(ctx)
}

func (r *pass) record(ctx context.Context) error {
	if failure := r.save(ctx); failure != nil {
		return failure
	}
	return r.finish(ctx)
}

func (r *pass) end(ctx context.Context) (Ledger, error) {
	err := r.record(ctx)
	return r.saved, err
}

func (r *pass) outside(ctx context.Context, step func()) error {
	if r.Outside == nil {
		step()
		return nil
	}
	if err := r.Outside(ctx, step); err != nil {
		return &hookError{fmt.Errorf("rollout: %w", err)}
	}
	return nil
}

func (r *pass) event(p *Progress, kind EventKind, part string, event Event) {
	event.ID = p.Operation + "/" + string(kind) + "/" + part
	event.Kind, event.Release, event.Transition, event.At = kind, r.ledger.Release, p.Transition.ID, r.now()
	if p.Transition.Undoes() {
		event.Action = Rollback
	} else {
		event.Action = Publish
	}
	r.ledger.Unreported = append(r.ledger.Unreported, event)
}

func (r *pass) wait(ctx context.Context, p *Progress, w Wait) error {
	w.Destination = p.Transition.ID
	p.Wait = &w
	return r.record(ctx)
}

func (r *pass) stop(ctx context.Context, p *Progress, outcome Outcome, reason string, changed bool) error {
	p.Wait = nil
	p.Stop = &Stop{
		Effect:      p.Operation,
		Destination: p.Transition.ID,
		Outcome:     outcome,
		Reason:      reason,
		At:          r.now(),
		Changed:     changed,
	}
	r.event(p, StoppedEvent, strconv.Itoa(len(p.Decisions)), Event{Outcome: outcome, Detail: reason})
	return r.record(ctx)
}

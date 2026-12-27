package rollout

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

// carry takes one transition as far as it can go now.
func (r *pass) carry(ctx context.Context, p *Progress) error {
	if len(p.ReplacedBy) > 0 || p.Stop != nil || p.Done() {
		return nil
	}
	if p.rests(r.now()) {
		return nil
	}
	p.Wait = nil
	if a := p.outstanding(); a != nil {
		if err := r.follow(ctx, p, a); err != nil || p.Stop != nil || p.Wait != nil {
			return err
		}
	}
	if !p.Confirmed() {
		if err := r.begin(ctx, p); err != nil || !p.Confirmed() {
			return err
		}
	}
	return r.verify(ctx, p)
}

// rests reports whether a transition waits for a time that has not come. A decision can end the wait of a refusal sooner.
func (p *Progress) rests(now time.Time) bool {
	return p.Wait != nil && !p.Wait.Refused && now.Before(p.Wait.Until)
}

// refused turns a refusal into a Wait. Anything else is a failure of the controller.
func (r *pass) refused(ctx context.Context, p *Progress, err error) error {
	var refusal *RefusalError
	var failed *hookError
	if errors.As(err, &failed) {
		return err
	}
	if !errors.As(err, &refusal) {
		return &hookError{err}
	}
	return r.wait(ctx, p, Wait{
		Reason: refusal.Reason, Until: refusal.Next, Refused: true, Needs: refusal.Needs, Obsolete: refusal.Obsolete,
	})
}

// begin dispatches the command once everything it rests on holds.
func (r *pass) begin(ctx context.Context, p *Progress) error {
	if why := r.early(p); why != "" && !p.Transition.expired(r.now()) {
		return r.wait(ctx, p, Wait{Reason: why})
	}
	if len(p.Observed) == 0 || p.Transition.Apply == nil {
		done, err := r.present(ctx, p)
		if err != nil || done || p.Stop != nil || p.Wait != nil {
			return err
		}
	}
	return r.attempt(ctx, p)
}

// attempt takes the resources and dispatches the command, if everybody still allows that.
func (r *pass) attempt(ctx context.Context, p *Progress) error {
	if p.Transition.expired(r.now()) {
		return r.expire(ctx, p)
	}
	if _, err := r.authorize(ctx, p); err != nil {
		return r.refused(ctx, p, err)
	}
	if err := r.Commands.Claim(ctx, p.Operation, p.Transition.Resources()); err != nil {
		return r.refused(ctx, p, err)
	}
	ready, err := r.ready(ctx, p)
	if err == nil && ready {
		err = r.dispatch(ctx, p)
	}
	if a := p.outstanding(); err == nil && a != nil {
		return r.follow(ctx, p, a)
	}
	if p.outstanding() != nil {
		// The dispatch may have happened. The next call recovers it.
		return err
	}
	return errors.Join(err, r.free(ctx, p))
}

// expire ends an operation whose command may not start any more.
func (r *pass) expire(ctx context.Context, p *Progress) error {
	why := "the operation expired at " + p.Transition.Expires.UTC().Format(time.RFC3339) + ", so nothing was written"
	if len(p.Receipts) > 0 {
		done := make([]string, 0, len(p.Receipts))
		for _, held := range p.Receipts {
			done = append(done, held.Resource.Key())
		}
		why = strings.TrimSuffix(why, "nothing was written") + "the rest stays as it is. Confirmed before: " +
			strings.Join(done, ", ")
	}
	if err := r.stop(ctx, p, Failed, why, false); err != nil {
		return err
	}
	p.Stop.Expired = true
	return r.save(ctx)
}

func (r *pass) free(ctx context.Context, p *Progress) error {
	if err := r.Commands.Free(context.WithoutCancel(ctx), p.Operation); err != nil {
		return &hookError{fmt.Errorf("rollout: free resources: %w", err)}
	}
	return nil
}

// early says why a transition may not begin yet, from the record alone.
func (r *pass) early(p *Progress) string {
	for _, id := range p.Transition.After {
		if !r.ledger.satisfied(id) {
			return "waits until " + id + " is confirmed and healthy"
		}
	}
	if p.Transition.Undoes() || p.Transition.Apply == nil {
		return ""
	}
	for n := range r.ledger.Transitions {
		o := &r.ledger.Transitions[n]
		if o.Transition.Undoes() && !o.Confirmed() && len(o.ReplacedBy) == 0 && r.ledger.bears(o, p) {
			return "waits for the restoration " + o.Transition.ID
		}
	}
	return ""
}

// bears reports whether undoing something concerns a transition: it changes one of its resources, or takes back what
// the transition was planned to build on. Unrelated work goes on, and so can what repairs the cause elsewhere.
func (l *Ledger) bears(undoing, p *Progress) bool {
	if slices.ContainsFunc(undoing.Transition.Changes, func(c Change) bool {
		return p.Transition.change(c.Resource) != nil
	}) {
		return true
	}
	undone := cmp.Or(undoing.Transition.Restores, undoing.Transition.Reverses)
	return slices.ContainsFunc(p.Transition.After, func(id string) bool {
		before := l.Find(id)
		return id == undone || before != nil && l.bears(undoing, before)
	})
}

// satisfied reports whether a transition, or whatever replaced it, is confirmed and healthy.
func (l *Ledger) satisfied(id string) bool {
	p := l.Find(id)
	if p == nil {
		return false
	}
	if len(p.ReplacedBy) == 0 {
		return p.Done()
	}
	for _, c := range p.Transition.Changes {
		if p.Receipt(c.Resource) == nil && !l.confirmed(c.Resource) {
			return false
		}
	}
	return !slices.ContainsFunc(p.ReplacedBy, func(next string) bool { return !l.satisfied(next) })
}

// present looks at the resources before any command, and confirms a state that is already as desired.
func (r *pass) present(ctx context.Context, p *Progress) (bool, error) {
	if failure := r.read(ctx, p); failure != nil {
		return false, failure
	}
	if why := p.unread(); why != "" {
		return false, r.wait(ctx, p, Wait{Reason: why, Offline: true, Until: r.later(p)})
	}
	if len(p.at(desired)) == len(p.Transition.Changes) {
		return true, r.confirm(ctx, p, false)
	}
	if p.Transition.Apply == nil {
		return false, r.stop(ctx, p, Failed, "the desired state is not there: "+p.found(), false)
	}
	return false, r.save(ctx)
}

func (r *pass) later(p *Progress) time.Time {
	return r.now().Add(max(p.Transition.pause(), startWithin))
}

// authorize asks for a fresh permit of every effect.
func (r *pass) authorize(ctx context.Context, p *Progress) (Permit, error) {
	if why := r.early(p); why != "" {
		return Permit{}, &RefusalError{Reason: why}
	}
	t := p.Transition
	return r.permitted(ctx, Authority{
		Release: r.ledger.Release, Transition: t, Changes: t.Changes, Restoring: t.Undoes(),
	})
}

func (r *pass) permitted(ctx context.Context, q Authority) (Permit, error) {
	given, err := r.Commands.Authorize(ctx, q)
	var refusal *RefusalError
	if err != nil && !errors.As(err, &refusal) {
		return Permit{}, &RefusalError{Reason: "the permit could not be established: " + err.Error()}
	}
	if err != nil {
		return Permit{}, refusal
	}
	for _, c := range q.Changes {
		if !slices.Contains(given.Approvals, c.Authority()) {
			return Permit{}, &RefusalError{
				Reason: "nobody has permitted to " + c.Authority(), Needs: []string{c.Authority()},
			}
		}
	}
	if !given.Expires.IsZero() && !r.now().Before(given.Expires) {
		return Permit{}, &RefusalError{Reason: "the permit expired at " + given.Expires.UTC().Format(time.RFC3339)}
	}
	return given, nil
}

// ready prepares the command, then looks at everything it will replace or relies on, while no other operation of this
// controller can change the resources. The looks come last, so that little time passes before the dispatch.
func (r *pass) ready(ctx context.Context, p *Progress) (bool, error) {
	var err error
	if failure := r.outside(ctx, func() { err = r.Commands.Prepare(ctx, *p, p.next()) }); failure != nil {
		return false, failure
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, fmt.Errorf("rollout: %w", context.Cause(ctx))
		}
		return false, r.wait(
			ctx,
			p,
			Wait{Reason: "the command could not be prepared: " + err.Error(), Until: r.later(p)},
		)
	}
	if sound, stillErr := r.still(ctx, p); stillErr != nil || !sound {
		return false, stillErr
	}
	if failure := r.read(ctx, p); failure != nil {
		return false, failure
	}
	if why := p.unread(); why != "" {
		return false, r.wait(ctx, p, Wait{Reason: why, Offline: true, Until: r.later(p)})
	}
	if len(p.at(desired)) == len(p.Transition.Changes) {
		// A different writer can take a provisional claim during the read.
		if err = r.Commands.Commit(ctx, p.Operation, p.Transition.Resources()); err != nil {
			return false, r.refused(ctx, p, err)
		}
		return false, r.confirm(ctx, p, false)
	}
	for _, c := range p.Transition.Changes {
		held := p.identity(c.Resource)
		if held == c.Expect || p.Receipt(c.Resource) != nil && held == c.Desired {
			continue
		}
		return false, r.stop(ctx, p, Failed,
			fmt.Sprintf("%s holds %q, not the expected %q, so nothing was written", c.Key(), held, c.Expect), true)
	}
	return true, nil
}

// still examines the transitions that this one builds on, or what took their place. Their identities are read again each
// time, and their probes too unless this same call has just judged them.
func (r *pass) still(ctx context.Context, p *Progress) (bool, error) {
	for _, id := range p.Transition.After {
		for _, before := range r.ledger.replacements(r.ledger.Find(id)) {
			if sound, err := r.holds(ctx, p, before); err != nil || !sound {
				return false, err
			}
		}
	}
	return true, nil
}

// replacements are a transition and all that replaced it, in the order of the record.
func (l *Ledger) replacements(p *Progress) []*Progress {
	out := make([]*Progress, 1, 1+len(p.ReplacedBy))
	out[0] = p
	for _, id := range p.ReplacedBy {
		for _, next := range l.replacements(l.Find(id)) {
			if !slices.Contains(out, next) {
				out = append(out, next)
			}
		}
	}
	return out
}

// holds examines one transition that p builds on. A replaced one still answers for the effects that only it had.
func (r *pass) holds(ctx context.Context, p, before *Progress) (bool, error) {
	id, t := before.Transition.ID, before.Transition
	if len(before.ReplacedBy) > 0 {
		later := r.ledger.replacements(before)[1:]
		t.Probes, t.Changes = nil, slices.DeleteFunc(slices.Clone(t.Changes), func(c Change) bool {
			return before.Receipt(c.Resource) == nil ||
				slices.ContainsFunc(later, func(o *Progress) bool { return o.Receipt(c.Resource) != nil })
		})
	}
	until := r.now().Add(t.limit())
	seen, err := r.look(ctx, &t, until)
	if err != nil {
		return false, err
	}
	for n, c := range t.Changes {
		switch {
		case seen[n].Identity == "":
			return false, r.wait(ctx, p, Wait{
				Reason: id + " could not be examined again: " + seen[n].Detail, Offline: true, Until: r.later(p),
			})
		case seen[n].Identity != c.Desired:
			return false, r.stop(ctx, p, Failed,
				fmt.Sprintf("%s no longer holds: %s is %q", id, c.Key(), seen[n].Identity), false)
		}
	}
	if slices.Contains(r.judged, id) {
		delete(p.Doubts, id)
		return true, nil
	}
	var result Result
	if failure := r.probe(ctx, &t, &result, r.now().Add(t.limit())); failure != nil {
		return false, failure
	}
	if result.Outcome == Healthy {
		delete(p.Doubts, id)
		return true, nil
	}
	if p.Doubts == nil {
		p.Doubts = make(map[string]time.Time)
	}
	if p.Doubts[id].IsZero() {
		p.Doubts[id] = r.now()
	}
	// Nothing was written, so another look within the time that the plan gives this probe is as safe as the first one.
	next := r.now().Add(t.pause())
	if t.RetrySeconds > 0 && next.Before(p.Doubts[id].Add(t.limit())) {
		return false, r.wait(ctx, p, Wait{Reason: id + " is not healthy now: " + result.Detail, Until: next})
	}
	return false, r.stop(ctx, p, result.Outcome, id+" is no longer healthy: "+result.Detail, false)
}

// next is the durable identity of the next dispatch.
func (p *Progress) next() string { return p.Operation + "-" + strconv.Itoa(len(p.Attempts)+1) }

// dispatch records the intent, asks for the last permit and hands the command over.
func (r *pass) dispatch(ctx context.Context, p *Progress) error {
	p.Attempts = append(p.Attempts, Dispatch{
		Attempt: Attempt{At: r.now(), Outcome: Intended}, Execution: p.next(), Prior: slices.Clone(p.Observed),
	})
	a := p.latest()
	if failure := r.save(ctx); failure != nil {
		return failure
	}
	permit, err := r.authorize(ctx, p)
	if err == nil {
		err = r.Commands.Commit(ctx, p.Operation, p.Transition.Resources())
	}
	if err != nil {
		a.close(NotApplied, err.Error(), r.now())
		return r.refused(ctx, p, err)
	}
	a.Grants, a.Approvals = permit.Grants, permit.Approvals
	start := Start{By: p.Transition.StartBy(r.now(), permit.Expires)}
	if !r.now().Before(start.By) {
		a.close(NotApplied, "the operation expired after its intent was saved", r.now())
		return r.expire(ctx, p)
	}
	r.unattended(ctx, p, a, &start)
	// Nobody can say later what permitted the command, so that is durable before the command can start.
	if failure := r.save(ctx); failure != nil {
		return failure
	}
	if err = r.Commands.Dispatch(ctx, *p, *a, start); err != nil {
		return &hookError{fmt.Errorf("rollout: dispatch %s: %w", a.Execution, err)}
	}
	return nil
}

// unattended decides now, by its own grants, whether the host may restore without the controller.
func (r *pass) unattended(ctx context.Context, p *Progress, a *Dispatch, start *Start) {
	plan := p.Transition.Recovery
	if plan == nil {
		return
	}
	start.RecoverAt = r.now().Add(time.Duration(plan.WithinSeconds) * time.Second)
	if plan.Restore == nil {
		a.Unattended = "the plan has no restoration"
	} else {
		given, err := r.permitted(ctx, Authority{
			Release: r.ledger.Release, Transition: p.Transition, Changes: p.Transition.Restoration(), Restoring: true,
		})
		if err != nil {
			a.Unattended = err.Error()
		} else {
			start.Restore, start.RestoreUntil = true, given.Expires
		}
	}
	start.Unattended = a.Unattended
}

// follow recovers a dispatched command and establishes what it did, by reading.
func (r *pass) follow(ctx context.Context, p *Progress, a *Dispatch) error {
	var ended Ended
	var err error
	if failure := r.outside(ctx, func() { ended, err = r.Commands.Await(ctx, *p, a.Execution) }); failure != nil {
		return failure
	}
	if ctx.Err() != nil {
		return fmt.Errorf("rollout: %w", context.Cause(ctx))
	}
	if err != nil {
		return r.wait(ctx, p, Wait{
			Reason: "the command cannot be contacted: " + err.Error(), Offline: true, Until: r.later(p),
		})
	}
	if ended.NotStarted {
		a.close(NotApplied, "the command was not started", r.now())
		if failure := r.free(ctx, p); failure != nil {
			return failure
		}
		if ended.Detail == "" {
			return r.record(ctx)
		}
		a.Detail, a.Unstarted = ended.Detail, true
		if tries := p.unstarted(); tries >= startTries {
			// What keeps a command from starting this often is in the plan or on the host, and time does not cure it.
			return r.stop(ctx, p, Failed,
				fmt.Sprintf("the command could not be started %d times: %s", tries, ended.Detail), false)
		}
		return r.wait(ctx, p, Wait{Reason: ended.Detail, Until: r.later(p)})
	}
	if err = r.ownReading(ctx, p, a); err != nil || p.Wait != nil {
		return err
	}
	if !a.Returned {
		a.Returned, a.ExitCode, a.Output = true, ended.Result.ExitCode, brief(ended.Result.Text)
		a.Detail = ended.Detail
	}
	a.Recovered = ended.Recovered
	if a.ReadBy.IsZero() {
		a.ReadBy = r.now().Add(p.Transition.limit())
	}
	if failure := r.save(ctx); failure != nil {
		return failure
	}
	return r.reconcile(ctx, p, a)
}

// ownReading also covers ReadBack and a restart between releasing a claim
// and saving the stop. Only a committed claim excludes other writers during
// the reads outside the controller gate.
func (r *pass) ownReading(ctx context.Context, p *Progress, a *Dispatch) error {
	resources := p.Transition.Resources()
	if !a.Detached {
		err := r.Commands.Commit(ctx, p.Operation, resources)
		var refused *RefusalError
		if err == nil {
			return nil
		}
		if !errors.As(err, &refused) || !p.settled() {
			return r.refused(ctx, p, err)
		}
		a.Detached = true
		if failure := r.save(ctx); failure != nil {
			return failure
		}
	}
	if err := r.Commands.Claim(ctx, p.Operation, resources); err != nil {
		return r.refused(ctx, p, err)
	}
	if err := r.Commands.Commit(ctx, p.Operation, resources); err != nil {
		return r.refused(ctx, p, err)
	}
	return nil
}

// unstarted counts the attempts in a row that the host could not start, since somebody last decided.
func (p *Progress) unstarted() int {
	count := 0
	for _, a := range slices.Backward(p.Attempts) {
		if !a.Unstarted || len(p.Decisions) > 0 && a.At.Before(p.Decisions[len(p.Decisions)-1].At) {
			break
		}
		count++
	}
	return count
}

// reconcile compares a fresh reading with what was there before the command and with what was desired.
func (r *pass) reconcile(ctx context.Context, p *Progress, a *Dispatch) error {
	if failure := r.read(ctx, p); failure != nil {
		return failure
	}
	// A supervisor may still put the prior state back even when the target
	// is visible. A transient identity cannot stand for its final receipt.
	if a.ExitCode == Unsettled && !p.settled() {
		a.close(
			Unknown,
			"the command could not learn its own result; settle its supervisor before relying on resource identities: "+a.Output,
			r.now(),
		)
		return r.unfinished(ctx, p, a)
	}
	if p.acted(a) {
		if a.Answered && a.Recovered.Outcome == NotApplied && p.repeats(a) {
			return r.retryReady(ctx, p, a, a.Detail)
		}
		return r.recovered(ctx, p, a)
	}
	left, foreign := r.collect(p, a)
	if p.Confirmed() {
		p.checkReceipts(r.now())
		return r.confirm(ctx, p, a.ExitCode != 0)
	}
	if foreign != "" {
		a.close(Unknown, foreign, r.now())
		return r.unfinished(ctx, p, a)
	}
	return r.missing(ctx, p, a, left)
}

// A final reading that contradicts an earlier receipt needs verification
// even if the transition had no probes of its own.
func (p *Progress) checkReceipts(now time.Time) {
	if len(p.at(desired)) != len(p.Transition.Changes) && len(p.Verifications) == 0 {
		p.Verifications = append(p.Verifications, p.verification(now))
	}
}

// missing decides about a command whose effects are not all there, while nothing else has changed them.
func (r *pass) missing(ctx context.Context, p *Progress, a *Dispatch, left string) error {
	if a.ExitCode == 0 && r.waits(p, a) {
		return r.wait(ctx, p, Wait{Reason: "waits for " + left, Until: r.now().Add(p.Transition.pause())})
	}
	if why := p.unread(); why != "" && r.now().Before(a.ReadBy) {
		// A failed observation says nothing about the write, so it is repeated before anybody has to decide.
		return r.wait(ctx, p, Wait{Reason: why, Offline: true, Until: r.later(p)})
	}
	if a.Outcome == Unknown && p.repeats(a) {
		return r.retryReady(ctx, p, a, "settled without "+left)
	}
	a.close(Unknown, a.unproven(left), r.now())
	return r.unfinished(ctx, p, a)
}

// A new dispatch must get its own permits and claim, even if it cannot start today.
func (r *pass) retryReady(ctx context.Context, p *Progress, a *Dispatch, detail string) error {
	a.close(NotApplied, detail, r.now())
	if err := r.record(ctx); err != nil {
		return err
	}
	return r.free(ctx, p)
}

// repeats reports whether somebody answered the Stop of this command, which is over and which a second run cannot harm.
func (p *Progress) repeats(a *Dispatch) bool {
	return a.Answered && p.settled() && p.Transition.Apply.Binding.Repeatable
}

func (a *Dispatch) unproven(left string) string {
	switch {
	case a.ExitCode == Unsettled:
		return fmt.Sprintf(
			"the command could not learn its own result, and there is no proof of %s:\n%s",
			left,
			a.Output,
		)
	case a.ExitCode > 0:
		// What a command printed stays on lines of its own, which no alert repeats.
		return fmt.Sprintf("the command exited with %d and left %s:\n%s", a.ExitCode, left, a.Output)
	case a.ExitCode < 0:
		return "the reply was lost, and there is no proof of " + left
	default:
		return "the command succeeded, and there is no proof of " + left
	}
}

// unfinished stops a transition whose command did not have all its effects. The resources stay claimed while a write
// can still happen.
func (r *pass) unfinished(ctx context.Context, p *Progress, a *Dispatch) error {
	if p.Transition.Recovery != nil {
		away, err := r.relieve(ctx, p, a)
		if err != nil || p.Wait != nil {
			return err
		}
		// A host verdict cannot settle the external supervisor's writes.
		if away && (a.ExitCode != Unsettled || a.Settled != "") {
			return r.recovered(ctx, p, a)
		}
	}
	outcome := Unknown
	if p.settled() {
		if p.unread() == "" {
			outcome = Failed
		}
		if failure := r.free(ctx, p); failure != nil {
			return failure
		}
	}
	return r.stop(ctx, p, outcome, a.Detail, false)
}

// relieve ends the host's own watch, because the controller has judged. It reports whether the host acted first, and
// then reads what that left.
func (r *pass) relieve(ctx context.Context, p *Progress, a *Dispatch) (bool, error) {
	var done *Recovered
	var err error
	if failure := r.outside(ctx, func() { done, err = r.Commands.StandDown(ctx, *p, a.Execution) }); failure != nil {
		return false, failure
	}
	if err != nil {
		return false, r.wait(ctx, p, Wait{
			Reason: "the host's own recovery cannot be ended: " + err.Error(), Offline: true, Until: r.later(p),
		})
	}
	a.Recovered = done
	if !p.acted(a) {
		return false, nil
	}
	return true, r.read(ctx, p)
}

// waits reports whether an effect of a successful command may still appear in time.
func (r *pass) waits(p *Progress, a *Dispatch) bool {
	return p.Transition.RetrySeconds > 0 && r.now().Add(p.Transition.pause()).Before(a.ReadBy)
}

// collect writes a receipt for each effect that is there. It returns what is left, and any identity that is neither the
// earlier nor the desired one.
func (r *pass) collect(p *Progress, a *Dispatch) (left, foreign string) {
	var missing, unread []string
	for _, c := range p.Transition.Changes {
		held := p.identity(c.Resource)
		switch held {
		case c.Desired:
			r.receive(p, c, !a.Detached && prior(a, c.Resource) != c.Desired, a.ExitCode != 0)
		case "":
			missing = append(missing, c.Key())
			unread = append(unread, "\n"+c.Key()+": "+p.reading(c.Resource).Detail)
		default:
			missing = append(missing, c.Key())
			if held != prior(a, c.Resource) {
				foreign = fmt.Sprintf("%s holds %q, neither the earlier nor the desired identity", c.Key(), held)
			}
		}
	}
	return strings.Join(missing, ", ") + strings.Join(unread, ""), foreign
}

func prior(a *Dispatch, resource Resource) string {
	for _, seen := range a.Prior {
		if seen.Resource == resource {
			return seen.Identity
		}
	}
	return ""
}

// recovered records that the host acted for itself.
func (r *pass) recovered(ctx context.Context, p *Progress, a *Dispatch) error {
	restored := p.Transition.Restoration()
	back := len(restored) > 0 && !slices.ContainsFunc(restored, func(c Change) bool {
		return p.identity(c.Resource) != prior(a, c.Resource)
	})
	if a.Recovered.Outcome == Unknown && len(p.at(desired)) == len(p.Transition.Changes) {
		// The host changed nothing. The write is there, whatever its health is.
		r.collect(p, a)
	}
	outcome := Unknown
	if a.Recovered.Outcome == NotApplied && back {
		for _, c := range p.Transition.Changes {
			// What the restoration does not reach stays, and has its receipt.
			if !p.Transition.restorable(c.Resource) && p.identity(c.Resource) == c.Desired {
				r.receive(p, c, !a.Detached && prior(a, c.Resource) != c.Desired, true)
			}
		}
		outcome = Failed
		a.Settled = cmp.Or(a.Settled, "restored by the host of the command")
	}
	detail := "while the controller was away: " + a.Recovered.Detail + "; " + p.found()
	if p.Confirmed() {
		a.close(Confirmed, detail, r.now())
	} else {
		a.close(Unknown, detail, r.now())
	}
	if p.settled() {
		if failure := r.free(ctx, p); failure != nil {
			return failure
		}
	}
	return r.stop(ctx, p, outcome, a.Detail, false)
}

// receive writes one receipt, once.
func (r *pass) receive(p *Progress, c Change, changed, reconciled bool) {
	if p.Receipt(c.Resource) != nil {
		return
	}
	seen := p.reading(c.Resource)
	before := c.Desired
	if a := p.latest(); a != nil && changed {
		before = prior(a, c.Resource)
	}
	receipt := ChangeReceipt{
		Resource: c.Resource, ID: p.Operation + "/" + c.Key(), Operation: p.Operation, Release: r.ledger.Release,
		Transition: p.Transition.ID, Action: c.Action, Subject: p.Transition.Subject, Before: before,
		Identity: c.Desired, Indirect: c.Indirect, Changed: changed, Reconciled: reconciled,
		Evidence: seen.Execution, At: r.now(),
	}
	p.Receipts = append(p.Receipts, receipt)
	r.event(p, ReceiptEvent, c.Key(), Event{Destination: c.Key(), Outcome: Confirmed, Change: &receipt})
}

// confirm completes the receipts of a transition whose every effect was just read.
func (r *pass) confirm(ctx context.Context, p *Progress, reconciled bool) error {
	for _, c := range p.Transition.Changes {
		r.receive(p, c, false, reconciled)
	}
	if a := p.latest(); a != nil && (a.Outcome == Intended || a.Outcome == Unknown) {
		a.close(Confirmed, a.Detail, r.now())
	}
	if p.Transition.Recovery == nil {
		if failure := r.free(ctx, p); failure != nil {
			return failure
		}
	}
	return r.record(ctx)
}

// desired tells a reading that shows the change done.
func desired(c Change, held string) bool { return held == c.Desired }

func (p *Progress) at(is func(Change, string) bool) []Change {
	var out []Change
	for _, c := range p.Transition.Changes {
		if is(c, p.identity(c.Resource)) {
			out = append(out, c)
		}
	}
	return out
}

func (p *Progress) reading(resource Resource) Reading {
	for _, seen := range p.Observed {
		if seen.Resource == resource {
			return seen
		}
	}
	return Reading{Detail: "not read"}
}

func (p *Progress) identity(resource Resource) string { return p.reading(resource).Identity }

func (p *Progress) unread() string {
	for _, seen := range p.Observed {
		if seen.Identity == "" {
			return seen.Key() + " could not be read: " + seen.Detail
		}
	}
	return ""
}

func (p *Progress) found() string {
	out := make([]string, 0, len(p.Observed))
	for _, seen := range p.Observed {
		out = append(out, fmt.Sprintf("%s is %q", seen.Key(), seen.Identity))
	}
	return strings.Join(out, ", ")
}

func (r *pass) read(ctx context.Context, p *Progress) error {
	return r.readBy(ctx, p, r.now().Add(p.Transition.limit()))
}

func (r *pass) readBy(ctx context.Context, p *Progress, until time.Time) error {
	seen, err := r.look(ctx, &p.Transition, until)
	if err == nil {
		p.Observed = seen
	}
	return err
}

// observe runs one read-only command within the time that is left for all of them.
func (r *pass) observe(ctx context.Context, call Call, until time.Time) (string, capture.Result, error) {
	left := until.Sub(r.now())
	if left <= 0 {
		return "", capture.Result{}, errors.New("no time was left for this look")
	}
	execution, result, err := r.Commands.Run(ctx, call, left)
	if err != nil {
		return execution, result, fmt.Errorf("observe: %w", err)
	}
	return execution, result, nil
}

// look reads every resource afresh, all of them until one moment. Resources that the same command shows are read by one
// run.
func (r *pass) look(ctx context.Context, t *Transition, until time.Time) ([]Reading, error) {
	type answer struct {
		argv      []string
		host      string
		execution string
		result    capture.Result
		err       error
	}
	var answers []answer
	seen := make([]Reading, 0, len(t.Changes))
	if failure := r.outside(ctx, func() {
		for _, c := range t.Changes {
			argv, host := c.Read.Argv(), c.Read.Binding.Host
			n := slices.IndexFunc(answers, func(a answer) bool { return slices.Equal(a.argv, argv) && a.host == host })
			if n < 0 {
				one := answer{argv: argv, host: host}
				one.execution, one.result, one.err = r.observe(ctx, c.Read.Call, until)
				n, answers = len(answers), append(answers, one)
			}
			reading := Reading{Resource: c.Resource, Execution: answers[n].execution, At: r.now()}
			reading.Identity, reading.Detail = c.Read.Identity(answers[n].result, answers[n].err)
			seen = append(seen, reading)
		}
	}); failure != nil {
		return nil, failure
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("rollout: %w", context.Cause(ctx))
	}
	return seen, nil
}

func (q Read) expression() (*regexp.Regexp, error) {
	if q.Pattern == "" {
		return nil, nil //nolint:nilnil // The whole output is the identity.
	}
	compiled, err := regexp.Compile(q.Pattern)
	if err != nil {
		return nil, fmt.Errorf("pattern: %w", err)
	}
	if compiled.NumSubexp() != 1 {
		return nil, errors.New("the pattern needs exactly one group, which selects the identity")
	}
	return compiled, nil
}

// Identity takes the identity from the output of a successful run, or says why there is none.
func (q Read) Identity(result capture.Result, err error) (identity, detail string) {
	text := strings.TrimSpace(result.Text)
	switch {
	case err != nil:
		return "", err.Error()
	case result.ExitCode != 0:
		return "", fmt.Sprintf("the observation exited with %d:\n%s", result.ExitCode, brief(text))
	case result.Truncated:
		return "", "the output of the observation is incomplete"
	case text == "" && q.EmptyIsAbsent:
		return absent, ""
	case text == "":
		return "", "the observation printed nothing"
	}
	pattern, err := q.expression()
	if err != nil {
		return "", err.Error()
	}
	if pattern == nil {
		return text, ""
	}
	found := pattern.FindAllStringSubmatch(text, -1)
	if len(found) != 1 || found[0][1] == "" {
		return "", "the output does not show one identity:\n" + brief(text)
	}
	return found[0][1], ""
}

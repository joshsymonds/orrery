package rollout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
)

// latest returns the last attempt, or nil.
func latest(attempts []Attempt) *Attempt {
	if len(attempts) == 0 {
		return nil
	}
	return &attempts[len(attempts)-1]
}

// close records what became of an attempt.
func (a *Attempt) close(outcome Outcome, detail string, at time.Time) {
	a.Outcome, a.Detail, a.EndedAt = outcome, detail, at
}

// install makes the destination hold the effect's content, and reports whether its receipt is recorded.
func (r *run) install(ctx context.Context, e *Effect) (bool, error) {
	if e.Receipt != nil {
		return true, nil
	}
	path := r.state.destination(e.Destination).Path
	held, err := publication.Look(path)
	if err != nil {
		return false, r.cannot(ctx, e, err)
	}
	if e.uncertain() != nil {
		if done, reconcileErr := r.reconcile(ctx, e, held); reconcileErr != nil || done {
			return done, reconcileErr
		}
		if last := e.uncertain(); last != nil {
			return false, r.stop(ctx, e, Unknown, last.Detail)
		}
	}
	if e.Expect == "" {
		e.Expect = held.Digest
	}
	if held.Digest == e.Digest && held.Runnable {
		now := r.now()
		e.Attempts = append(e.Attempts, Attempt{At: now, Before: held.Digest, Outcome: Confirmed, EndedAt: now})
		return true, r.confirm(ctx, e, false, false)
	}
	if held.Digest != e.Expect {
		return false, r.cannot(ctx, e, fmt.Errorf(
			"%w: %s holds %s, not %s", publication.ErrChanged, path, held.Digest, e.Expect))
	}
	if _, err = r.permit(ctx, e, Install, held.Digest); err != nil {
		return false, r.cannot(ctx, e, err)
	}
	if err = r.provide(ctx, e, path, held); err != nil {
		return false, r.cannot(ctx, e, err)
	}
	return r.replace(ctx, e, path)
}

// uncertain returns the last attempt if its result is not known, or nil.
func (e *Effect) uncertain() *Attempt {
	last := latest(e.Attempts)
	if e.Receipt != nil || last == nil || last.Outcome != Intended && last.Outcome != Unknown {
		return nil
	}
	return last
}

// reconcile settles an attempt whose reply was lost, by what the destination holds while nothing else writes there. It
// reports whether the attempt took effect, and leaves it Unknown when the destination does not tell.
func (r *run) reconcile(ctx context.Context, e *Effect, held publication.Held) (bool, error) {
	last := e.uncertain()
	switch {
	case held.Digest == e.Digest && held.Runnable:
		last.close(Confirmed, "read back", r.now())
		return true, r.confirm(ctx, e, last.Before != e.Digest, true)
	case held.Digest == last.Before:
		last.close(NotApplied, "the destination still holds what it did before", r.now())
	case last.Outcome == Intended:
		last.close(Unknown, "the destination holds "+held.Digest+
			", neither the content installed nor the content replaced", r.now())
	}
	return false, r.record(ctx)
}

// readBack settles the effects of these actions that were left behind with an unknown result. It writes to no
// destination.
func (r *run) readBack(ctx context.Context, actions ...Action) error {
	for i := range r.state.Effects {
		e := &r.state.Effects[i]
		if !slices.Contains(actions, e.Action) || e.uncertain() == nil {
			continue
		}
		held, err := publication.Look(r.state.destination(e.Destination).Path)
		if err != nil {
			r.wait(e, "the result of its "+string(e.Action)+" is unknown: "+err.Error(), time.Time{})
			continue
		}
		if _, err = r.reconcile(ctx, e, held); err != nil {
			return err
		}
	}
	return nil
}

// provide puts the content to install, and the content it replaces, in the Store.
func (r *run) provide(ctx context.Context, e *Effect, path string, held publication.Held) error {
	if e.Action == Rollback {
		// The publication kept it. Replacing refuses it if it is gone or damaged.
		return nil
	}
	err := r.Store.Keep(ctx, e.Digest, func(ctx context.Context, out io.Writer) error {
		if tracked := r.state.Plan.Artifact.Tracked; tracked != nil {
			return publication.Target{
				Repository: tracked.Repository, Revision: tracked.Revision, Artifact: tracked.Path, Destination: path,
				Digest: e.Digest,
			}.Copy(ctx, out)
		}
		if err := r.Hooks.Retrieve(ctx, e.Digest, out); err != nil {
			return fmt.Errorf("retrieve %s: %w", e.Digest, err)
		}
		return nil
	})
	if err != nil || held.Digest == publication.Absent || r.state.destination(e.Destination).Rollback == nil {
		return stored(err)
	}
	return stored(r.Store.Keep(ctx, held.Digest, func(_ context.Context, out io.Writer) error {
		file, openErr := os.Open(filepath.Clean(path))
		if openErr != nil {
			return fmt.Errorf("retain the earlier executable: %w", openErr)
		}
		defer file.Close()
		if _, copyErr := io.Copy(out, file); copyErr != nil {
			return fmt.Errorf("retain the earlier executable: %w", copyErr)
		}
		return nil
	}))
}

// stored keeps the state of the Store from being taken for that of the destination.
func stored(err error) error {
	if errors.Is(err, publication.ErrOffline) || errors.Is(err, publication.ErrUncertain) {
		return fmt.Errorf("the package store is unavailable: %v", err) //nolint:errorlint // it must not match
	}
	return err
}

// replace writes the destination once. The intent is saved while the destination is claimed, so another controller
// sees either no intent or a claim, and the last permit comes after it, with only the replacement left to do.
func (r *run) replace(ctx context.Context, e *Effect, path string) (bool, error) {
	target := publication.Target{Package: r.Store.Package(e.Digest), Digest: e.Digest, Destination: path}
	attempted := false
	receipt, err := target.Replace(ctx, publication.Guard{Expect: e.Expect, Before: func(ctx context.Context) error {
		e.Attempts = append(e.Attempts, Attempt{At: r.now(), Before: e.Expect, Outcome: Intended})
		attempted = true
		if saveErr := r.save(ctx); saveErr != nil {
			return saveErr
		}
		approvals, permitErr := r.permit(ctx, e, Install, e.Expect)
		latest(e.Attempts).Approvals = approvals
		return permitErr
	}})
	if !attempted {
		if err != nil {
			return false, r.cannot(ctx, e, err)
		}
		// Another publication of the same content came first.
		now := r.now()
		e.Attempts = append(e.Attempts, Attempt{At: now, Before: e.Digest, Outcome: Confirmed, EndedAt: now})
		return true, r.confirm(ctx, e, false, false)
	}
	last := latest(e.Attempts)
	switch {
	case err == nil:
		last.close(Confirmed, "", r.now())
		return true, r.confirm(ctx, e, receipt.Changed, false)
	case errors.Is(err, publication.ErrUncertain):
		last.close(Unknown, err.Error(), r.now())
	default:
		last.close(NotApplied, err.Error(), r.now())
	}
	return false, r.cannot(ctx, e, err)
}

// confirm records the receipt of an effect, and the Release once every required destination has one.
func (r *run) confirm(ctx context.Context, e *Effect, changed, reconciled bool) error {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	now := r.now()
	e.Receipt = &Receipt{
		ID: e.ID, Release: r.state.Plan.Release, Action: e.Action, Destination: e.Destination,
		Path: r.state.destination(e.Destination).Path, Host: host, Digest: e.Digest, Before: latest(e.Attempts).Before,
		Changed: changed, Reconciled: reconciled, At: now,
	}
	r.event(e, ReceiptEvent, e.Digest, Event{Outcome: Confirmed, Receipt: e.Receipt, At: now})
	if e.Action == Publish {
		r.complete(e)
	}
	return r.record(ctx)
}

// complete records the Release once every destination that it still has to reach is confirmed.
func (r *run) complete(e *Effect) {
	if !r.state.ReleasedAt.IsZero() || len(r.state.Status().Outstanding) > 0 {
		return
	}
	r.state.ReleasedAt = r.now()
	r.event(e, ReleasedEvent, r.state.Plan.Release, Event{Outcome: Confirmed, At: r.state.ReleasedAt})
}

// activate has the running process take up the installed file, and reports whether it was told to or already had.
func (r *run) activate(ctx context.Context, e *Effect) (bool, error) {
	d := r.state.destination(e.Destination)
	last := latest(e.Activations)
	if len(d.Activate) == 0 || last != nil && last.Outcome == Confirmed {
		return true, nil
	}
	// While another controller runs the command, it holds the claim.
	lease, err := publication.Claim(d.Path)
	if err != nil {
		return false, r.cannot(ctx, e, err)
	}
	defer lease.Release()
	seen, err := identify(r.verification(e).Running.PIDFile)
	if err == nil && seen.Digest == e.Digest {
		now := r.now()
		if last == nil || last.Outcome != Intended {
			e.Activations = append(e.Activations, Attempt{At: now})
		}
		latest(e.Activations).close(Confirmed, "the running process already has the content", now)
		return true, r.record(ctx)
	}
	if last != nil && last.Outcome == Intended {
		reason := "the result of the activation was lost, and the running process does not have the content"
		last.close(Unknown, reason, r.now())
		return false, r.stop(ctx, e, Unknown, reason)
	}
	if _, err = r.permit(ctx, e, Activate, e.Digest); err != nil {
		return false, r.cannot(ctx, e, err)
	}
	held, err := lease.Look()
	if err != nil {
		return false, r.cannot(ctx, e, err)
	}
	if held.Digest != e.Digest {
		return false, r.cannot(ctx, e, fmt.Errorf(
			"%w: %s holds %s, so it was not activated", publication.ErrChanged, d.Path, held.Digest))
	}
	return r.runActivation(ctx, e, d)
}

// runActivation runs the command once, after its intent is saved and a last permit is given.
func (r *run) runActivation(ctx context.Context, e *Effect, d Destination) (bool, error) {
	e.Activations = append(e.Activations, Attempt{At: r.now(), Before: e.Digest, Outcome: Intended})
	last := latest(e.Activations)
	if err := r.save(ctx); err != nil {
		return false, err
	}
	approvals, err := r.permit(ctx, e, Activate, e.Digest)
	if err != nil {
		last.close(NotApplied, err.Error(), r.now())
		return false, r.cannot(ctx, e, err)
	}
	last.Approvals = approvals
	limited, cancel := clock.WithTimeout(ctx, r.Clock, r.verification(e).limit())
	defer cancel()
	var result capture.Result
	if failure := r.outside(ctx, func() {
		result, err = capture.Run(limited, filepath.Dir(d.Path), d.Activate)
	}); failure != nil {
		return false, failure
	}
	switch {
	case err != nil:
		last.close(Unknown, "the activation did not finish: "+err.Error(), r.now())
		return false, r.stop(ctx, e, Unknown, last.Detail)
	case result.ExitCode != 0:
		reason := fmt.Sprintf("the activation exited with %d:\n%s", result.ExitCode, brief(result.Text))
		last.close(Failed, reason, r.now())
		return false, r.stop(ctx, e, Failed, last.Detail)
	}
	last.close(Confirmed, "", r.now())
	return true, r.record(ctx)
}

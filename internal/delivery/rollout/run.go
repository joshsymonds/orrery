package rollout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/publication"
)

// run is one call of an Engine on one State.
type run struct {
	Engine
	state State
	// saved is the State as the controller last recorded it.
	saved State
	// freshened holds the stages, by position, whose earlier destinations were verified again in this pass.
	freshened map[int]bool
}

// load starts a run on a copy of state.
func (e Engine) load(state State) (*run, error) {
	saved, err := state.clone()
	if err != nil {
		return nil, err
	}
	working, err := state.clone()
	return &run{Engine: e, state: working, saved: saved}, err
}

// now returns the time in the one form that survives encoding unchanged.
func (r *run) now() time.Time {
	return r.Clock.Now().UTC().Round(0)
}

// equal reports whether two values have the same encoding, which is the form in which they are recorded.
func equal(a, b any) (bool, error) {
	first, err := json.Marshal(a)
	if err != nil {
		return false, fmt.Errorf("rollout: encode: %w", err)
	}
	second, err := json.Marshal(b)
	if err != nil {
		return false, fmt.Errorf("rollout: encode: %w", err)
	}
	return string(first) == string(second), nil
}

// save records the State if it changed. The end of ctx does not prevent it: an effect that has happened is recorded.
func (r *run) save(ctx context.Context) error {
	r.state.Version = r.saved.Version
	same, err := equal(r.state, r.saved)
	if err != nil || same {
		return err
	}
	r.state.Version++
	next, err := r.state.clone()
	if err != nil {
		return err
	}
	given, err := next.clone()
	if err != nil {
		return err
	}
	if err = r.Hooks.Save(context.WithoutCancel(ctx), given); err != nil {
		return &hookError{fmt.Errorf("rollout: save version %d: %w", next.Version, err)}
	}
	r.saved = next
	return nil
}

// record saves the State and passes on the events it made due.
func (r *run) record(ctx context.Context) error {
	if err := r.save(ctx); err != nil {
		return err
	}
	return r.report(ctx)
}

// report passes on what is due. An event leaves the State only once it was accepted, so a crash repeats it.
func (r *run) report(ctx context.Context) error {
	for len(r.state.Unreported) > 0 {
		if err := r.Hooks.Report(ctx, r.state.Unreported[0]); err != nil {
			return &hookError{errors.Join(fmt.Errorf("rollout: report: %w", err), r.save(ctx))}
		}
		r.state.Unreported = slices.Delete(r.state.Unreported, 0, 1)
	}
	r.state.Unreported = nil
	return r.save(ctx)
}

// end records what is left and returns the last recorded State.
func (r *run) end(ctx context.Context, err error) (State, error) {
	if err == nil {
		err = r.record(ctx)
	}
	return r.saved, err
}

// hookError is a failure of the controller itself. It ends a call without a judgment of the destination.
type hookError struct{ error }

// Unwrap returns the hook's error.
func (e *hookError) Unwrap() error { return e.error }

// advance goes through the effects that are due.
func (r *run) advance(ctx context.Context) error {
	if err := r.report(ctx); err != nil {
		return err
	}
	if r.state.Stop != nil {
		return nil
	}
	r.state.Waits = nil
	if r.state.Restoring() {
		if err := r.readBack(ctx, Publish); err != nil {
			return err
		}
	}
	for _, stage := range r.due() {
		for _, e := range stage {
			if err := r.settle(ctx, e); err != nil {
				if errors.Is(err, errHeld) {
					return nil
				}
				return err
			}
			if r.state.Stop != nil {
				return nil
			}
		}
		if !r.passed(stage) {
			return nil
		}
	}
	return nil
}

// errHeld ends a pass that must not write, because an earlier destination was not confirmed healthy again.
var errHeld = errors.New("rollout: an earlier destination is not verified again, so nothing is written")

// fresh is called once a write is permitted and before it happens. Where time has passed since the destinations of the
// earlier stages were last verified, it verifies them again, once for each stage in a pass. A contradiction stops the
// rollout at that destination, and an unknown result waits. Either way errHeld ends the pass before anything is written.
func (r *run) fresh(ctx context.Context, e *Effect) error {
	if e.Action != Publish {
		return nil
	}
	index := r.stageIndex(e.Destination)
	if index <= 0 || r.freshened[index] {
		return nil
	}
	if r.freshened == nil {
		r.freshened = map[int]bool{}
	}
	r.freshened[index] = true
	for _, stage := range r.state.Plan.Stages[:index] {
		for _, d := range stage.Destinations {
			x := r.state.effect(Publish, d.ID)
			if x == nil || x.health() != Healthy || !r.now().After(x.Verifications[len(x.Verifications)-1].EndedAt) {
				continue
			}
			if err := r.verify(ctx, x); err != nil {
				return err
			}
			if r.state.Stop != nil || x.health() != Healthy {
				return errHeld
			}
		}
	}
	return nil
}

// stageIndex returns the position of the stage that holds the destination, or -1.
func (r *run) stageIndex(destination string) int {
	for i, stage := range r.state.Plan.Stages {
		if slices.ContainsFunc(stage.Destinations, func(d Destination) bool { return d.ID == destination }) {
			return i
		}
	}
	return -1
}

// due returns the effects to carry out, by stage. A requested rollback replaces everything that was left to publish.
func (r *run) due() [][]*Effect {
	var restore []*Effect
	for i := range r.state.Effects {
		if r.state.Effects[i].Action == Rollback {
			restore = append(restore, &r.state.Effects[i])
		}
	}
	if len(restore) > 0 {
		return [][]*Effect{restore}
	}
	var stages [][]*Effect
	for _, stage := range r.state.Plan.Stages {
		var effects []*Effect
		for _, d := range stage.Destinations {
			effects = append(effects, r.state.effect(Publish, d.ID))
		}
		stages = append(stages, effects)
	}
	return stages
}

// passed reports whether a stage is verified, apart from optional destinations that are offline.
func (r *run) passed(stage []*Effect) bool {
	return !slices.ContainsFunc(stage, func(e *Effect) bool {
		away := e.Receipt == nil && r.state.destination(e.Destination).Optional &&
			slices.ContainsFunc(r.state.Waits, func(w Wait) bool { return w.Destination == e.Destination && w.Offline })
		return e.health() != Healthy && !away && !r.state.dropped(e)
	})
}

// settle takes one effect as far as it can go now: written, taken into use, and verified.
func (r *run) settle(ctx context.Context, e *Effect) error {
	if e.health() == Healthy || r.state.dropped(e) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("rollout: %w", context.Cause(ctx))
	}
	for _, step := range []func(context.Context, *Effect) (bool, error){r.install, r.activate} {
		if done, err := step(ctx, e); err != nil || !done {
			return err
		}
	}
	return r.verify(ctx, e)
}

// wait notes something that can change by itself.
func (r *run) wait(e *Effect, reason string, until time.Time) {
	r.state.Waits = append(r.state.Waits, Wait{Destination: e.Destination, Reason: reason, Until: until})
}

// outside runs a step that can take long.
func (r *run) outside(ctx context.Context, step func()) error {
	if r.Outside == nil {
		step()
		return nil
	}
	if err := r.Outside(ctx, step); err != nil {
		return &hookError{fmt.Errorf("rollout: %w", err)}
	}
	return nil
}

// stop ends the rollout until a Decision, and records that.
func (r *run) stop(ctx context.Context, e *Effect, outcome Outcome, reason string) error {
	r.halt(e, outcome, reason)
	return r.record(ctx)
}

func (r *run) halt(e *Effect, outcome Outcome, reason string) {
	now := r.now()
	r.state.Stop = &Stop{Effect: e.ID, Destination: e.Destination, Outcome: outcome, Reason: reason, At: now}
	r.event(e, StoppedEvent, "", Event{ID: r.state.Occurrence(e.ID), Outcome: outcome, Detail: reason, At: now})
}

// event makes a fact due for reporting, in the same save that records it.
func (r *run) event(e *Effect, kind EventKind, part string, event Event) {
	if event.ID == "" {
		event.ID = e.ID + "/" + string(kind) + "/" + part
	}
	event.Kind, event.Release, event.Action, event.Destination = kind, r.state.Plan.Release, e.Action, e.Destination
	r.state.Unreported = append(r.state.Unreported, event)
}

// cannot turns an error from a destination into a Wait where it can pass, and into a Stop where it cannot.
func (r *run) cannot(ctx context.Context, e *Effect, err error) error {
	var refusal *RefusalError
	var failed *hookError
	switch {
	case errors.As(err, &failed), errors.Is(err, errHeld):
		return err
	case errors.Is(err, publication.ErrUncertain):
		return r.stop(ctx, e, Unknown, err.Error())
	case errors.As(err, &refusal):
		r.wait(e, refusal.Reason, refusal.Next)
		r.state.Waits[len(r.state.Waits)-1].Refused = true
		r.state.Waits[len(r.state.Waits)-1].Needs = refusal.Needs
	case errors.Is(err, publication.ErrOffline):
		r.wait(e, err.Error(), time.Time{})
		r.state.Waits[len(r.state.Waits)-1].Offline = true
	case errors.Is(err, publication.ErrBusy):
		r.wait(e, err.Error(), time.Time{})
	case ctx.Err() != nil:
		return fmt.Errorf("rollout: %w", context.Cause(ctx))
	default:
		r.halt(e, Failed, err.Error())
		r.state.Stop.Changed = errors.Is(err, publication.ErrChanged)
	}
	return r.record(ctx)
}

// approvals returns what e's action needs.
func (r *run) approvals(e *Effect) []string {
	d := r.state.destination(e.Destination)
	if e.Action == Rollback {
		return d.Rollback.Approvals
	}
	return d.Approvals
}

// verification returns the criteria of e's action.
func (r *run) verification(e *Effect) Verification {
	d := r.state.destination(e.Destination)
	if e.Action == Rollback {
		return d.Rollback.Verify
	}
	return d.Verify
}

// permit asks for a fresh authorization of one write, and returns the approvals it rests on.
func (r *run) permit(ctx context.Context, e *Effect, step Step, before string) ([]string, error) {
	needed := r.approvals(e)
	request := Request{
		Release: r.state.Plan.Release, Effect: e.ID, Action: e.Action, Step: step, Stage: r.stage(e),
		Destination: r.state.destination(e.Destination), Digest: e.Digest, Before: before,
		Approvals: slices.Clone(needed),
	}
	given, err := r.Hooks.Permit(ctx, request)
	var refusal *RefusalError
	if errors.As(err, &refusal) {
		return nil, refusal
	}
	if err != nil {
		return nil, &RefusalError{Reason: "the permit could not be established: " + err.Error()}
	}
	for _, approval := range needed {
		if !slices.Contains(given.Approvals, approval) {
			return nil, &RefusalError{
				Reason: fmt.Sprintf(
					"approval %q is missing for this %s",
					approval,
					e.Action,
				),
				Needs: []string{approval},
			}
		}
	}
	if stale := r.fresh(ctx, e); stale != nil {
		return nil, stale
	}
	if !given.Expires.IsZero() && !r.now().Before(given.Expires) {
		return nil, &RefusalError{Reason: "the permit expired at " + given.Expires.UTC().Format(time.RFC3339)}
	}
	return slices.Clone(needed), nil
}

func (r *run) stage(e *Effect) string {
	for _, stage := range r.state.Plan.Stages {
		if slices.ContainsFunc(stage.Destinations, func(d Destination) bool { return d.ID == e.Destination }) {
			return stage.Name
		}
	}
	return ""
}

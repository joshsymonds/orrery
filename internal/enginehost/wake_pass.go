package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

func (c *Goals) wakeResults(ctx context.Context, w *wakeSchedule) ([]wake.Result, error) {
	out := make([]wake.Result, 0, len(w.Steps)+len(w.Commands))
	if len(w.Steps) > 0 {
		steps, e := c.stepResults(ctx, w)
		if e != nil {
			return nil, e
		}
		out = append(out, steps...)
	}
	for _, id := range w.Commands {
		phase, err := c.Command(ctx, w.Actor, id)
		if err != nil {
			return nil, fmt.Errorf("read your command %q: %w", id, err)
		}
		out = append(out, wake.CommandResult(id, phase))
	}
	return out, nil
}

// Coverage ends with the decision. An explicit wait that fires covers only
// terminal results in that snapshot, never a later finish of another child.
func covered(ws []*wakeSchedule, actor, step, command string) bool {
	for _, w := range ws {
		if w.Actor != actor || w.Kind != wakeExplicit || w.Status != wakePending {
			continue
		}
		if step != "" && slices.Contains(w.Steps, step) || command != "" && slices.Contains(w.Commands, command) {
			return true
		}
	}
	return false
}

// passWakes shares the cron clock. Check explicit waits before individual
// command obligations, so a shared result can satisfy more than one waiter.
func (c *Goals) passWakes(ctx context.Context, now time.Time) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ws, err := c.openWakes(ctx)
	if err != nil {
		return time.Time{}, err
	}
	var next time.Time
	var errs []error
	for _, commands := range []bool{false, true} {
		for _, w := range ws {
			if (w.Kind == wakeCommand) != commands || w.Kind == wakeRecovery {
				continue
			}
			if commands && covered(ws, w.Actor, "", w.ID) {
				continue
			}
			due, e := c.advanceWake(ctx, w, now)
			if e != nil {
				errs = append(errs, e)
			}
			next = soonerOf(next, due)
		}
	}
	return next, errors.Join(errs...)
}

func (c *Goals) advanceWake(ctx context.Context, w *wakeSchedule, now time.Time) (time.Time, error) {
	row, err := c.DB.EngineSession(ctx, w.Actor)
	if err != nil {
		return time.Time{}, fmt.Errorf("wake actor: %w", err)
	}
	if row.Kind == store.KindStep {
		step, e := c.DB.Step(ctx, w.Actor)
		if e != nil {
			return time.Time{}, fmt.Errorf("wake caller: %w", e)
		}
		if step.End != "" {
			return time.Time{}, c.withdrawWake(ctx, w, now, "step ended")
		}
	}
	if w.Goal != "" {
		g, e := c.load(ctx, w.Actor)
		if e != nil {
			return time.Time{}, e
		}
		if g.ID != w.Goal || g.WakeID != w.ID || !g.Open() {
			return time.Time{}, c.withdrawWake(ctx, w, now, "Goal wait retired")
		}
		if g.Status != goalWaiting {
			return time.Time{}, nil
		}
	}
	if w.Status == wakePending {
		return c.decideWake(ctx, w, now, row.Kind)
	}
	return time.Time{}, c.deliverWake(ctx, w, now, row.Kind)
}

func (c *Goals) withdrawWake(ctx context.Context, w *wakeSchedule, now time.Time, reason string) error {
	w.Status, w.Reason = wakeCancelled, reason
	if saveErr := c.saveWake(ctx, w, now, true); saveErr != nil {
		return saveErr
	}
	if c.WakeCaller != nil {
		c.WakeCaller()
	}
	return nil
}

func (c *Goals) decideWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) (time.Time, error) {
	if w.Kind == wakeCommand {
		handled, e := c.DB.CallerEventMarked(ctx, "command:"+w.ID, w.Actor)
		if e != nil {
			return time.Time{}, fmt.Errorf("command receipt: %w", e)
		}
		if handled {
			return time.Time{}, c.withdrawWake(ctx, w, now, "included in wake")
		}
	}
	var changed, mandatory bool
	if w.DesignID != "" {
		fingerprint, allowed, notice, e := c.Design(ctx, w.Actor, w.DesignID)
		if e != nil {
			return time.Time{}, fmt.Errorf("wake design: %w", e)
		}
		if !allowed {
			return time.Time{}, c.withdrawWake(ctx, w, now, "Design no longer available")
		}
		changed = fingerprint != w.Design
		mandatory = changed && notice
	}
	results, err := c.wakeResults(ctx, w)
	if err != nil {
		return time.Time{}, err
	}
	w.Results = results
	w.Status, w.Reason = wake.Evaluate(w.Request, now, results, changed)
	if w.Status == wakePending {
		return c.nextWake(ctx, w, now)
	}
	if mandatory && w.Goal == "" {
		w.Reason = "covered by mandatory Design notice"
		if saveErr := c.saveWake(ctx, w, now, true); saveErr != nil {
			return time.Time{}, saveErr
		}
		return time.Time{}, nil
	}
	if saveErr := c.saveWake(ctx, w, now, w.Goal != ""); saveErr != nil || w.Goal != "" {
		return time.Time{}, saveErr
	}
	return time.Time{}, c.deliverWake(ctx, w, now, kind)
}

func (w *wakeSchedule) prompt() DeliverRequest {
	id, kind := "wake:"+w.ID, "wake"
	body := fmt.Sprintf(
		"%s %s (%d results). Inspect with wake_inspect id %s.",
		w.Status,
		w.Reason,
		len(w.Results),
		w.ID,
	)
	if refs := w.summary(); len(body)+len(refs) < store.StepEndBlockCap/2 {
		body += " " + refs
	}
	switch w.Kind {
	case wakeCommand:
		id, kind = "command:"+w.ID, "command_end"
		body = fmt.Sprintf("command:%s %s. Read run_command operationId %s.", w.ID, w.Results[0].Phase, w.ID)
	case wakeDigest:
		id, kind = "digest:"+w.ID, store.CallerKindStepEnd
		body = fmt.Sprintf(
			"%d steps ended. Read step_result by ID. All references: wake_inspect id %s.",
			len(w.Steps),
			w.ID,
		)
	}
	return DeliverRequest{ID: w.Actor, PromptID: id, Text: store.CallerEventBlock(kind, id, nil, body)}
}

func (c *Goals) deliverWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) error {
	if w.DesignID != "" {
		_, allowed, _, e := c.Design(ctx, w.Actor, w.DesignID)
		if e != nil {
			return fmt.Errorf("confirm Design access: %w", e)
		}
		if !allowed {
			return c.withdrawWake(ctx, w, now, "Design authority ended")
		}
	}
	r := w.prompt()
	started, err := c.DB.WakePromptStarted(ctx, w.Actor, r.PromptID)
	if err != nil {
		return fmt.Errorf("wake receipt: %w", err)
	}
	if started {
		return c.saveWake(ctx, w, now, true)
	}
	sent, err := c.DB.EnginePromptSent(ctx, w.Actor, r.PromptID)
	if err != nil || sent {
		return errors.Join(err)
	}
	if kind == store.KindStep {
		err = c.Steps.DeliverChildEnd(ctx, r)
	} else {
		err = c.DeliverEvent(ctx, r)
	}
	if cronWaiting(err) {
		return nil
	}
	if errors.Is(err, ErrStepNotRunning) {
		return c.saveWake(ctx, w, now, true)
	}
	return err
}

func (w *wakeSchedule) summary() string {
	states := make([]string, 0, len(w.Results))
	for _, r := range w.Results {
		states = append(states, r.Ref+" "+r.Phase)
	}
	return strings.Join(states, ", ")
}

// A step can yield without a structured return while it has an outstanding
// wake. Final returns always pass through normal schema and checkout checks.
func (c *Goals) awaitingWake(ctx context.Context, actor string) (bool, error) {
	ws, err := c.openWakes(ctx)
	if err != nil {
		return false, err
	}
	for _, w := range ws {
		if w.Actor != actor || w.Kind != wakeExplicit {
			continue
		}
		if w.Status == wakePending {
			return true, nil
		}
		started, e := c.DB.WakePromptStarted(ctx, actor, w.prompt().PromptID)
		if e != nil {
			return false, fmt.Errorf("read step wake: %w", e)
		}
		if !started {
			return true, nil
		}
	}
	return false, nil
}

func (c *Goals) stepResults(ctx context.Context, w *wakeSchedule) ([]wake.Result, error) {
	out := make([]wake.Result, 0, len(w.Steps))
	rows, err := c.DB.WakeSteps(ctx, w.Actor, w.Steps)
	if err != nil {
		return nil, fmt.Errorf("wake results: %w", err)
	}
	if len(rows) != len(w.Steps) {
		return nil, errors.New("select steps you commissioned")
	}
	for _, row := range rows {
		result := wake.StepResult(row)
		if !result.Terminal && !row.LoopHeld && !row.LoopLimited && (w.OrBlocked || w.Outcome == goalBlocked) {
			child, e := c.load(ctx, row.ID)
			if e != nil {
				return nil, e
			}
			if child.Status == goalBlocked {
				result.Blocked, result.Phase = true, goalBlocked
			}
		}
		out = append(out, result)
	}
	return out, nil
}

func (c *Goals) nextWake(ctx context.Context, w *wakeSchedule, now time.Time) (time.Time, error) {
	if w.Goal != "" {
		g, e := c.load(ctx, w.Actor)
		if e != nil {
			return time.Time{}, e
		}
		if !g.ReconsiderAt.IsZero() && !now.Before(g.ReconsiderAt) {
			w.Status, w.Reason = wakeFired, "reconsider: "+w.summary()
			return time.Time{}, c.saveWake(ctx, w, now, true)
		}
	}
	if w.At == "" {
		return time.Time{}, nil
	}
	due, e := time.Parse(time.RFC3339, w.At)
	return due, errors.Join(e)
}

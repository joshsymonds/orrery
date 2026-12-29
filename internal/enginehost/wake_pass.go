package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

func (c *Goals) wakeResults(ctx context.Context, w *wakeSchedule) ([]wake.Result, error) {
	// Ended operations are immutable. Recheck only those whose Director
	// authority may have changed while another member was running.
	out := make([]wake.Result, 0, len(w.Steps)+len(w.Commands))
	done := make(map[string]bool)
	for _, r := range w.Results {
		if id, cmd := strings.CutPrefix(r.Ref, "command:"); r.Terminal && (!cmd || !w.Scoped[id]) {
			out = append(out, r)
			done[r.Ref] = true
		}
	}
	var ids []string
	for _, id := range w.Steps {
		if !done["step:"+id] {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		steps, err := c.stepResults(ctx, w, ids)
		if err != nil {
			return nil, err
		}
		out = append(out, steps...)
	}
	for _, id := range w.Commands {
		if done["command:"+id] {
			continue
		}
		phase, ended, err := c.Command(ctx, w.Actor, id)
		if err != nil {
			return nil, fmt.Errorf("read your command %q: %w", id, err)
		}
		r := wake.CommandResult(id, phase)
		if r.Terminal {
			r.Ended = ended.UTC()
		}
		out = append(out, r)
	}
	slices.SortFunc(out, compareCompletion)
	return out, nil
}

func compareCompletion(a, b wake.Result) int {
	if a.Ended.IsZero() != b.Ended.IsZero() {
		if a.Ended.IsZero() {
			return 1
		}
		return -1
	}
	if n := a.Ended.Compare(b.Ended); n != 0 {
		return n
	}
	return strings.Compare(a.Ref, b.Ref)
}

type commandKey struct{ actor, id string }

func (w *wakeSchedule) coverCommands(covered map[commandKey]bool) {
	if w.Status == wakePending {
		for _, id := range w.Commands {
			covered[commandKey{w.Actor, id}] = true
		}
	} else if w.revocable() && w.Status != wakeCancelled {
		for _, r := range w.Results {
			if id, ok := strings.CutPrefix(r.Ref, "command:"); ok && r.Terminal {
				covered[commandKey{w.Actor, id}] = true
			}
		}
	}
}

// passWakes shares the cron clock. Check explicit waits before individual
// command obligations, so a shared result can satisfy more than one waiter.
func (c *Goals) passWakes(ctx context.Context, now time.Time) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wakeCache == nil {
		c.wakeCache = make(map[string]wakeSchedule)
	}
	ws, err := c.listWakes(ctx, "", c.wakeCache)
	if err != nil {
		return time.Time{}, err
	}
	var next time.Time
	var errs []error
	covered := make(map[commandKey]bool)
	for _, w := range ws {
		if w.Kind == wakeCommand || w.Kind == wakeRecovery {
			continue
		}
		before := *w
		due, e := c.advanceWake(ctx, w, now)
		if e != nil {
			errs = append(errs, e)
			// A failed transaction cannot release the previous selection.
			if w.version == before.version {
				w = &before
			}
		}
		if w.Kind == wakeExplicit {
			w.coverCommands(covered)
		}
		next = soonerOf(next, due)
	}
	for _, w := range ws {
		if w.Kind != wakeCommand || covered[commandKey{w.Actor, w.ID}] {
			continue
		}
		due, e := c.advanceWake(ctx, w, now)
		if e != nil {
			errs = append(errs, e)
		}
		next = soonerOf(next, due)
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
	return c.evaluateWake(ctx, w, now, kind)
}

func (c *Goals) evaluateWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) (time.Time, error) {
	priorDesign := w.Design
	var changed, mandatory bool
	if w.DesignID != "" {
		fingerprint, allowed, notice, e := c.Design(ctx, w.Actor, w.DesignID)
		if connect.CodeOf(e) == connect.CodeFailedPrecondition {
			return c.pausedDesign(ctx, w, now)
		}
		if e != nil {
			return time.Time{}, fmt.Errorf("wake design: %w", e)
		}
		if !allowed {
			return time.Time{}, c.withdrawWake(ctx, w, now, "Design no longer available")
		}
		changed = fingerprint != w.Design
		mandatory = changed && notice
		if mandatory && w.Goal != "" {
			// The mandatory notice already woke the Director. Keep the finite
			// fallback armed if that turn did not report on this Goal.
			w.Design = fingerprint
			changed, mandatory = false, false
		}
	}
	results, err := c.wakeResults(ctx, w)
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return c.pausedDesign(ctx, w, now)
	}
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return time.Time{}, c.withdrawWake(ctx, w, now, "command no longer available")
	}
	if err != nil {
		return time.Time{}, err
	}
	updated := priorDesign != w.Design || !slices.Equal(w.Results, results)
	w.Results = results
	w.Status, w.Reason = wake.Evaluate(w.Request, now, results, changed && !mandatory)
	return c.commitDecision(ctx, w, now, kind, mandatory, updated)
}

func (c *Goals) commitDecision(
	ctx context.Context,
	w *wakeSchedule,
	now time.Time,
	kind string,
	mandatory, updated bool,
) (time.Time, error) {
	if mandatory && w.Status == wakePending {
		w.Status = wakeFired
		// The mandatory notice has no result references. Release the
		// selected completions to their ordinary routes.
		w.Reason = "covered by mandatory Design notice"
		w.Results = nil
		err := c.saveWake(ctx, w, now, true)
		if err == nil && c.WakeCaller != nil {
			c.WakeCaller()
		}
		return time.Time{}, err
	}
	if w.Status == wakePending {
		return c.nextWake(ctx, w, now, updated)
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
	switch w.Kind {
	case wakeExplicit:
		if refs := w.summary(); len(body)+len(refs) < store.StepEndBlockCap/2 {
			body += " " + refs
		}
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
	return DeliverRequest{After: w.After, ID: w.Actor, PromptID: id, Text: store.CallerEventBlock(kind, id, nil, body)}
}

func (c *Goals) deliverWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) error {
	r := w.prompt()
	sent, started, err := c.DB.WakeReceipt(ctx, w.Actor, r.PromptID, w.After)
	if err != nil {
		return fmt.Errorf("wake receipt: %w", err)
	}
	if started {
		return c.saveWake(ctx, w, now, true)
	}
	if sent {
		return nil
	}
	if w.DesignID != "" {
		_, allowed, _, e := c.Design(ctx, w.Actor, w.DesignID)
		if connect.CodeOf(e) == connect.CodeFailedPrecondition {
			return nil
		}
		if e != nil {
			return fmt.Errorf("confirm Design access: %w", e)
		}
		if !allowed {
			return c.withdrawWake(ctx, w, now, "Design authority ended")
		}
	}
	for id := range w.Scoped {
		_, _, e := c.Command(ctx, w.Actor, id)
		if connect.CodeOf(e) == connect.CodeFailedPrecondition {
			return nil
		}
		if connect.CodeOf(e) == connect.CodePermissionDenied {
			return c.withdrawWake(ctx, w, now, "command no longer available")
		}
		if e != nil {
			return fmt.Errorf("confirm command access: %w", e)
		}
	}
	return c.sendWake(ctx, w, r, now, kind)
}

func (c *Goals) sendWake(ctx context.Context, w *wakeSchedule, r DeliverRequest, now time.Time, kind string) error {
	var err error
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
	ws, err := c.actorWakes(ctx, actor)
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
		_, started, e := c.DB.WakeReceipt(ctx, actor, w.prompt().PromptID, w.After)
		if e != nil {
			return false, fmt.Errorf("read step wake: %w", e)
		}
		if !started {
			return true, nil
		}
	}
	return false, nil
}

func (c *Goals) stepResults(ctx context.Context, w *wakeSchedule, ids []string) ([]wake.Result, error) {
	out := make([]wake.Result, 0, len(ids))
	rows, err := c.DB.WakeSteps(ctx, w.Actor, ids)
	if err != nil {
		return nil, fmt.Errorf("wake results: %w", err)
	}
	if len(rows) != len(ids) {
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

func (c *Goals) nextWake(ctx context.Context, w *wakeSchedule, now time.Time, updated bool) (time.Time, error) {
	var reconsider time.Time
	if w.Goal != "" {
		g, e := c.load(ctx, w.Actor)
		if e != nil {
			return time.Time{}, e
		}
		reconsider = g.ReconsiderAt
		if !g.ReconsiderAt.IsZero() && !now.Before(g.ReconsiderAt) {
			w.Status, w.Reason = wakeFired, "reconsider: "+w.summary()
			return time.Time{}, c.saveWake(ctx, w, now, true)
		}
	}
	if updated {
		if err := c.saveWake(ctx, w, now, false); err != nil {
			return time.Time{}, err
		}
	}
	if w.At == "" {
		return reconsider, nil
	}
	due, e := time.Parse(time.RFC3339, w.At)
	return soonerOf(due, reconsider), errors.Join(e)
}

// Resume and transfer kick the scheduler. While paused, keep any independent
// Goal reconsideration finite without disclosing or consuming a Design result.
func (c *Goals) pausedDesign(ctx context.Context, w *wakeSchedule, now time.Time) (time.Time, error) {
	if w.Goal == "" {
		return time.Time{}, nil
	}
	g, err := c.load(ctx, w.Actor)
	if err != nil || now.Before(g.ReconsiderAt) {
		return g.ReconsiderAt, err
	}
	w.Status, w.Reason, w.Results = wakeFired, "reconsider: Design paused", nil
	if err = c.saveWake(ctx, w, now, true); err == nil && c.WakeCaller != nil {
		c.WakeCaller()
	}
	return time.Time{}, err
}

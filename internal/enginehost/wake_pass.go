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
	if w.Kind == wakeExplicit && w.version == 0 && len(w.Steps) > 0 {
		cursor, _, _ := c.DB.WakeStepChanges(0)
		w.progress = &wakeProgress{cursor: cursor}
	}
	steps, err := c.stepResultsForWake(ctx, w)
	if err != nil {
		return nil, err
	}
	return (wakePass{c, c.Command}).withCommands(ctx, w, steps)
}

func (c *Goals) stepResultsForWake(ctx context.Context, w *wakeSchedule) ([]wake.Result, error) {
	if len(w.Steps) == 0 {
		return nil, nil
	}
	if w.progress == nil || w.progress.steps == nil {
		return c.stepResults(ctx, w, w.Steps)
	}
	out := make([]wake.Result, 0, len(w.Steps)+len(w.Commands))
	for _, r := range w.progress.steps {
		out = append(out, r)
	}
	return out, nil
}

func (c wakePass) withCommands(ctx context.Context, w *wakeSchedule, out []wake.Result) ([]wake.Result, error) {
	done := make(map[string]bool)
	for _, r := range w.Results {
		if id, cmd := strings.CutPrefix(r.Ref, "command:"); cmd && r.Terminal && !w.Scoped[id] {
			out = append(out, r)
			done[r.Ref] = true
		}
	}
	out, err := c.appendCommands(ctx, w, done, out)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, compareCompletion)
	return out, nil
}

func (c wakePass) appendCommands(
	ctx context.Context, w *wakeSchedule, done map[string]bool, out []wake.Result,
) ([]wake.Result, error) {
	for _, id := range w.Commands {
		if done["command:"+id] {
			continue
		}
		read := c.Command
		if w.Scoped[id] {
			read = c.command
		}
		phase, ended, err := read(ctx, w.Actor, id)
		// Only an existing obligation can survive a pause. Missing results
		// stay open in Evaluate and cannot be included in a receipt.
		if w.version != 0 && w.Scoped[id] && connect.CodeOf(err) == connect.CodeFailedPrecondition {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read your command %q: %w", id, err)
		}
		r := wake.CommandResult(id, phase)
		if r.Terminal {
			r.Ended = ended.UTC()
		}
		out = append(out, r)
	}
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
	pass := wakePass{c, c.Command}
	if c.CommandPass != nil {
		pass.command = c.CommandPass()
	}
	var next time.Time
	var errs []error
	covered := make(map[commandKey]bool)
	for _, w := range ws {
		if w.Kind == wakeCommand || w.Kind == wakeRecovery {
			continue
		}
		before := *w
		due, e := pass.advanceWake(ctx, w, now)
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
		due, e := pass.advanceWake(ctx, w, now)
		if e != nil {
			errs = append(errs, e)
		}
		next = soonerOf(next, due)
	}
	return next, errors.Join(errs...)
}

func (c wakePass) advanceWake(ctx context.Context, w *wakeSchedule, now time.Time) (time.Time, error) {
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
	return c.decideWake(ctx, w, now, row.Kind)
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

func (c wakePass) decideWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) (time.Time, error) {
	// An aggregate may have consumed a decided command while its
	// individual delivery was refused by a busy session.
	if w.Kind == wakeCommand {
		handled, e := c.DB.CallerEventMarked(ctx, "command:"+w.ID, w.Actor)
		if e != nil {
			return time.Time{}, fmt.Errorf("command receipt: %w", e)
		}
		if handled {
			return time.Time{}, c.withdrawWake(ctx, w, now, "included in wake")
		}
	}
	if w.Status == wakePending {
		return c.evaluateWake(ctx, w, now, kind)
	}
	return c.deliverWake(ctx, w, now, kind)
}

type designTrigger struct {
	fingerprint                         string
	changed, mandatory, paused, revoked bool
}

func (c *Goals) designTrigger(ctx context.Context, w *wakeSchedule) (designTrigger, error) {
	if w.DesignID == "" {
		return designTrigger{}, nil
	}
	fingerprint, allowed, notice, err := c.Design(ctx, w.Actor, w.DesignID)
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return designTrigger{paused: true}, nil
	}
	if err != nil {
		return designTrigger{}, fmt.Errorf("wake design: %w", err)
	}
	changed := fingerprint != w.Design
	return designTrigger{
		fingerprint: fingerprint,
		revoked:     !allowed,
		changed:     changed && !notice,
		mandatory:   changed && notice,
	}, nil
}

func (c wakePass) evaluateWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) (time.Time, error) {
	d, err := c.designTrigger(ctx, w)
	if err != nil {
		return time.Time{}, err
	}
	if d.revoked {
		return time.Time{}, c.withdrawWake(ctx, w, now, "Design no longer available")
	}
	if len(w.Steps) > 0 {
		if readErr := c.refreshProgress(ctx, w); readErr != nil {
			return time.Time{}, readErr
		}
		if w.waitingOnSteps(now) {
			c.rememberProgress(w)
			return w.deadline()
		}
	}
	steps, err := c.stepResultsForWake(ctx, w)
	if err != nil {
		return time.Time{}, err
	}
	results, err := c.withCommands(ctx, w, steps)
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return time.Time{}, c.withdrawWake(ctx, w, now, "command no longer available")
	}
	if err != nil {
		return time.Time{}, err
	}
	updated := w.commandsChanged(results)
	w.Results = results
	w.Status, w.Reason = wake.Evaluate(w.Request, now, results, d.changed)
	if d.mandatory && w.Goal != "" {
		// The mandatory notice already woke the Director. Keep the finite
		// fallback armed if that turn did not report on this Goal.
		w.Design, updated = d.fingerprint, true
	}
	return c.commitDecision(ctx, w, now, kind, d, updated)
}

func (c *Goals) commitDecision(
	ctx context.Context,
	w *wakeSchedule,
	now time.Time,
	kind string,
	d designTrigger,
	updated bool,
) (time.Time, error) {
	if d.mandatory && w.Status == wakePending && w.Goal == "" {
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
		paused := d.paused || len(w.Results) < len(w.Steps)+len(w.Commands)
		return c.nextWake(ctx, w, now, updated, paused)
	}
	if saveErr := c.saveWake(ctx, w, now, w.Goal != ""); saveErr != nil || w.Goal != "" {
		return time.Time{}, saveErr
	}
	return c.deliverWake(ctx, w, now, kind)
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
		if refs := w.summary(false); len(body)+len(refs) < store.StepEndBlockCap/2 {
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

func (c *Goals) deliverWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) (time.Time, error) {
	r := w.prompt()
	sent, started, err := c.DB.WakeReceipt(ctx, w.Actor, r.PromptID, w.After)
	if err != nil {
		return time.Time{}, fmt.Errorf("wake receipt: %w", err)
	}
	if started {
		return time.Time{}, c.saveWake(ctx, w, now, true)
	}
	if sent {
		return time.Time{}, nil
	}
	if w.revocable() {
		return c.confirmWake(ctx, w, now, kind)
	}
	return time.Time{}, c.sendWake(ctx, w, r, now, kind)
}

// Recheck only results actually in the unsent decision. A pause after a
// busy enqueue can remove one of them. Never add newer completions here:
// those already have independent delivery.
func (c *Goals) confirmWake(ctx context.Context, w *wakeSchedule, now time.Time, kind string) (time.Time, error) {
	d, err := c.designTrigger(ctx, w)
	if err != nil {
		return time.Time{}, err
	}
	if d.revoked {
		return time.Time{}, c.withdrawWake(ctx, w, now, "Design authority ended")
	}
	visible, err := c.visibleResults(ctx, w)
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return time.Time{}, c.withdrawWake(ctx, w, now, "command no longer available")
	}
	if err != nil {
		return time.Time{}, err
	}
	if d.mandatory && w.designWon() {
		w.Status = wakePending
		return c.commitDecision(ctx, w, now, kind, d, false)
	}
	if d.paused || len(visible) != len(w.Results) {
		status, reason := wake.Evaluate(w.Request, now, visible, d.changed)
		if status == wakePending {
			// Resume will recheck the committed winner. The clock remains
			// an alternative while it is unavailable.
			return w.deadline()
		}
		if reason != w.Reason || len(visible) != len(w.Results) {
			w.Status, w.Reason, w.Results = status, reason, visible
			if saveErr := c.saveWake(ctx, w, now, false); saveErr != nil {
				return time.Time{}, saveErr
			}
		}
	}
	return time.Time{}, c.sendWake(ctx, w, w.prompt(), now, kind)
}

func (c *Goals) visibleResults(ctx context.Context, w *wakeSchedule) ([]wake.Result, error) {
	if w.Status == wakePending && len(w.Steps) > 0 {
		if err := c.refreshPendingSteps(ctx, w); err != nil {
			return nil, err
		}
	}
	if len(w.Scoped) == 0 {
		return w.Results, nil
	}
	var revoked error
	visible := make([]wake.Result, 0, len(w.Results))
	for _, result := range w.Results {
		if id, cmd := strings.CutPrefix(result.Ref, "command:"); cmd && w.Scoped[id] {
			_, _, err := c.Command(ctx, w.Actor, id)
			switch connect.CodeOf(err) {
			case connect.CodeFailedPrecondition:
				continue
			case connect.CodePermissionDenied:
				revoked = err
				continue
			default:
				if err != nil {
					return nil, fmt.Errorf("confirm command access: %w", err)
				}
			}
		}
		visible = append(visible, result)
	}
	return visible, revoked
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

func (w *wakeSchedule) summary(paused bool) string {
	states := make([]string, 0, len(w.Results))
	for _, r := range w.Results {
		states = append(states, r.Ref+" "+r.Phase)
	}
	if paused {
		states = append(states, "Design paused")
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

func (c *Goals) nextWake(ctx context.Context, w *wakeSchedule, now time.Time, updated, paused bool) (time.Time, error) {
	var reconsider time.Time
	if w.Goal != "" {
		g, e := c.load(ctx, w.Actor)
		if e != nil {
			return time.Time{}, e
		}
		reconsider = g.ReconsiderAt
		if !g.ReconsiderAt.IsZero() && !now.Before(g.ReconsiderAt) {
			w.Status, w.Reason = wakeFired, "reconsider: "+w.summary(paused)
			return time.Time{}, c.saveWake(ctx, w, now, true)
		}
	}
	if updated {
		if err := c.saveWake(ctx, w, now, false); err != nil {
			return time.Time{}, err
		}
	}
	c.rememberProgress(w)
	due, err := w.deadline()
	return soonerOf(due, reconsider), err
}

func (w *wakeSchedule) deadline() (time.Time, error) {
	if w.At == "" {
		return time.Time{}, nil
	}
	due, err := time.Parse(time.RFC3339, w.At)
	return due, errors.Join(err)
}

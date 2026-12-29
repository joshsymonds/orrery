package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

const digestMinimum = 2

// PrepareWakes preserves ends stranded by the old whole-session hold before the first
// caller pass. No automatic turn is authorized by this migration. Later
// starts see the marker even if the owner never explicitly recovers them.
func (c *Goals) PrepareWakes(ctx context.Context) error {
	if c.Manager != nil {
		c.Manager.goals = c
	}
	const marker = "caller-wake-upgrade"
	v, _, err := c.DB.SchedulingRecord(ctx, marker)
	if err != nil {
		return errors.Join(err)
	}
	if repairErr := c.repairMarks(ctx); repairErr != nil {
		return repairErr
	}
	if v != 0 {
		return nil
	}
	rows, err := c.DB.OwedStepEnds(ctx)
	if err != nil {
		return fmt.Errorf("upgrade pending steps: %w", err)
	}
	return c.preserveDebt(ctx, marker, rows)
}

func (c *Goals) preserveDebt(ctx context.Context, marker string, rows []store.OwedStepEnd) error {
	var ops []store.EngineOp
	for actor, ids := range groupEnds(rows) {
		g, e := c.load(ctx, actor)
		if e != nil {
			return e
		}
		if !g.Open() || g.Status == goalActive {
			continue
		}
		var debt []string
		for _, id := range ids {
			if id != g.Dependency {
				debt = append(debt, id)
			}
		}
		if len(debt) == 0 {
			continue
		}
		w, e := c.digest(ctx, actor, debt)
		if e != nil {
			return e
		}
		w.Kind, w.ID, w.Status, w.Reason = wakeRecovery, wakeRecovery, "held", "pre-upgrade step ends; inspect results or request a combined wake"
		op, e := w.write(true)
		if e != nil {
			return e
		}
		ops = append(ops, op)
	}
	ops = append(ops, store.WakeWrite{Key: marker, Version: 1, Data: []byte("1")})
	return errors.Join(c.DB.ApplyEngine(ctx, ops, time.Now()))
}

func groupEnds(rows []store.OwedStepEnd) map[string][]string {
	groups := make(map[string][]string)
	for _, row := range rows {
		if row.Caller.Kind == store.KindEngine {
			groups[row.Caller.ID] = append(groups[row.Caller.ID], row.Step.ID)
		}
	}
	return groups
}

func (c *Goals) digest(ctx context.Context, actor string, ids []string) (*wakeSchedule, error) {
	id := fmt.Sprintf("steps-%x", sha256.Sum256([]byte(fmt.Sprintf("%q", ids))))
	w := &wakeSchedule{Actor: actor, Kind: wakeDigest, wakeView: wakeView{
		Request: wake.Request{ID: id, Steps: ids}, Status: wakeFired, Reason: "steps ended",
	}}
	results, err := c.wakeResults(ctx, w)
	if err != nil {
		return nil, err
	}
	w.Results = results
	return w, nil
}

// Called with the registration lock held, starting before OwedStepEnds.
// Filter pending wait membership before reading any result payloads.
func (c *Goals) routeSteps(ctx context.Context, rows []store.OwedStepEnd) ([]store.OwedStepEnd, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	absorbed, err := c.absorbedSteps(ctx, rows)
	if err != nil {
		return nil, err
	}
	var ready []store.OwedStepEnd
	for _, row := range rows {
		if absorbed[row.Step.ID] {
			if e := c.DB.MarkCallerEvent(ctx, row.Step.Event, row.Caller.ID, time.Now()); e != nil {
				return nil, fmt.Errorf("mark step receipt: %w", e)
			}
			continue
		}
		ready = append(ready, row)
	}
	return c.filterPriorSteps(ctx, ready)
}

// Apply Absorb's step rules to one locked pass. Only steps outside the
// caller's existing receipts and dependency need a child Goal lookup.
func (c *Goals) absorbedSteps(ctx context.Context, rows []store.OwedStepEnd) (map[string]bool, error) {
	groups := make(map[string][]string)
	for _, row := range rows {
		if row.Caller.Kind != "" {
			groups[row.Caller.ID] = append(groups[row.Caller.ID], row.Step.ID)
		}
	}
	callers, err := c.stepGoals(ctx, slices.Collect(maps.Keys(groups)))
	if err != nil {
		return nil, err
	}
	absorbed := make(map[string]bool)
	parents := make(map[string]*goal.State)
	for actor, ids := range groups {
		if g := callers[actor]; g != nil && g.ID != "" {
			classifyGoalSteps(g, ids, absorbed, parents)
		} else if protocol.DeliverySession(actor) && !c.permitted(ctx, actor) {
			for _, id := range ids {
				absorbed[id] = true
			}
		}
	}
	children, err := c.stepGoals(ctx, slices.Collect(maps.Keys(parents)))
	if err != nil {
		return nil, err
	}
	for id, child := range children {
		g := parents[id]
		if child.Parent != "" && (child.Parent != g.ID || !g.Open()) {
			absorbed[id] = true
		}
	}
	return absorbed, nil
}

func classifyGoalSteps(g *goal.State, ids []string, absorbed map[string]bool, parents map[string]*goal.State) {
	received := make(map[string]bool, len(g.Received))
	for _, id := range g.Received {
		received[id] = true
	}
	for _, id := range ids {
		if received[id] || g.Open() && g.Dependency == id {
			absorbed[id] = true
		} else {
			parents[id] = g
		}
	}
}

func (c *Goals) stepGoals(ctx context.Context, ids []string) (map[string]*goal.State, error) {
	rows, err := c.DB.GoalSnapshots(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("step Goals: %w", err)
	}
	states := make(map[string]*goal.State, len(rows))
	for _, row := range rows {
		var g goal.State
		if len(row.Data) > 0 {
			if e := json.Unmarshal(row.Data, &g); e != nil {
				return nil, fmt.Errorf("step Goal %q: %w", row.SessionID, e)
			}
		}
		states[row.SessionID] = &g
	}
	return states, nil
}

// A single prompt may already have committed before its mark was lost.
// Restore those marks by caller before grouping the remaining ends into digests.
func (c *Goals) filterPriorSteps(ctx context.Context, ready []store.OwedStepEnd) ([]store.OwedStepEnd, error) {
	events := make(map[string][]string)
	for _, row := range ready {
		if row.Caller.Kind != "" {
			events[row.Caller.ID] = append(events[row.Caller.ID], row.Step.Event)
		}
	}
	sent := make(map[string]map[string]bool)
	for actor, keys := range events {
		prior, err := c.DB.RestoreStepReceipts(ctx, actor, keys, time.Now())
		if err != nil {
			return nil, fmt.Errorf("prior delivery: %w", err)
		}
		sent[actor] = prior
	}
	ready = slices.DeleteFunc(ready, func(row store.OwedStepEnd) bool {
		return sent[row.Caller.ID][row.Step.Event]
	})
	return c.batchSteps(ctx, ready)
}

func (c *Goals) batchSteps(ctx context.Context, ready []store.OwedStepEnd) ([]store.OwedStepEnd, error) {
	groups := groupEnds(ready)
	for actor, ids := range groups {
		if len(ids) < digestMinimum {
			continue
		}
		w, e := c.digest(ctx, actor, ids)
		if e != nil {
			return nil, e
		}
		if saveErr := c.saveWake(ctx, w, time.Now(), false); saveErr != nil {
			return nil, saveErr
		}
		c.Wake()
	}
	out := ready[:0]
	for _, row := range ready {
		if len(groups[row.Caller.ID]) < digestMinimum {
			out = append(out, row)
		}
	}
	return out, nil
}

// Recover only missing marks for this caller. A receipt can cover a
// subset of its requested results when an alternative fires early.
func (c *Goals) repairMarks(ctx context.Context) error {
	callers, err := c.DB.MissingStepMarks(ctx)
	if err != nil || len(callers) == 0 {
		return errors.Join(err)
	}
	active, err := c.openWakes(ctx)
	if err != nil {
		return err
	}
	for actor, ids := range callers {
		prefix := fmt.Sprintf("settled/wake/%x", sha256.Sum256([]byte(actor)))
		records, e := c.DB.SettledStepWakes(ctx, prefix)
		if e != nil {
			return fmt.Errorf("wake recovery: %w", e)
		}
		marks, readErr := repairableMarks(active, records, actor, ids)
		if readErr != nil {
			return readErr
		}
		if len(marks) > 0 {
			op := store.CallerReceipts{Session: actor, Events: marks}
			if e = c.DB.ApplyEngine(ctx, []store.EngineOp{op}, time.Now()); e != nil {
				return fmt.Errorf("repair marks: %w", e)
			}
		}
	}
	return nil
}

func (w *wakeSchedule) restore(missing map[string]bool) {
	if w.Status == wakePending || w.Status == wakeCancelled {
		return
	}
	for _, result := range w.Results {
		if result.Terminal && missing[result.Ref] {
			missing[result.Ref] = false
		}
	}
}

func repairableMarks(active []*wakeSchedule, records [][]byte, actor string, ids []string) ([]string, error) {
	missing := make(map[string]bool, len(ids))
	for _, id := range ids {
		missing["step:"+id] = true
	}
	for _, w := range active {
		if w.Actor == actor && !w.revocable() {
			w.restore(missing)
		}
	}
	for _, b := range records {
		w, decodeErr := decodeWake(0, b)
		if decodeErr != nil {
			return nil, decodeErr
		}
		w.restore(missing)
	}
	var marks []string
	for key, owed := range missing {
		if !owed {
			marks = append(marks, key)
		}
	}
	return marks, nil
}

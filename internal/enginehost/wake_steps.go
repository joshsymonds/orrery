package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

const digestMinimum = 2

// PrepareWakes preserves ends stranded by the old whole-session hold before the first
// caller pass. No automatic turn is authorized by this migration. Later
// starts see the marker even if the owner never explicitly recovers them.
func (c *Goals) PrepareWakes(ctx context.Context) error {
	const marker = "caller-wake-upgrade"
	v, _, err := c.DB.SchedulingRecord(ctx, marker)
	if err != nil || v != 0 {
		return errors.Join(err)
	}
	rows, err := c.DB.OwedStepEnds(ctx)
	if err != nil {
		return fmt.Errorf("upgrade pending steps: %w", err)
	}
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
	ws, err := c.openWakes(ctx)
	if err != nil {
		return nil, err
	}
	var ready []store.OwedStepEnd
	for _, row := range rows {
		if row.Caller.Kind == "" {
			ready = append(ready, row)
			continue
		}
		if covered(ws, row.Caller.ID, row.Step.ID, "") {
			continue
		}
		skip, e := c.Absorb(ctx, DeliverRequest{ID: row.Caller.ID, PromptID: row.Step.Event}, false)
		if e != nil {
			return nil, e
		}
		if skip {
			if e = c.DB.MarkCallerEvent(ctx, row.Step.Event, row.Caller.ID, time.Now()); e != nil {
				return nil, fmt.Errorf("mark step receipt: %w", e)
			}
			continue
		}
		ready = append(ready, row)
	}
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

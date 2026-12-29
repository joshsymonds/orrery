package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// goalTurn reports whether the Goal handles this turn and whether the step stays open.
func (r *stepRun) goalTurn(ctx context.Context, ended session.TurnEnded) (bool, bool) {
	c := r.goals
	g, err := c.load(ctx, r.id)
	if err == nil && g.Open() {
		err = c.observe(ctx, &g, r.now())
	}
	if err != nil {
		r.retryFinal = r.Done(ended)
		r.retryRead(ctx, fmt.Errorf("read step goal: %w", err), func() bool {
			return r.resolveTurn(ctx, ended)
		})
		return true, true
	}
	if g.ID == "" || g.Status == "complete" {
		return false, false
	}
	c.Wake()
	if g.Status == goalLimited {
		return true, true
	}
	if g.Status == goalBlocked {
		if len(ended.StructuredOutput) > 0 && !r.Done(ended) {
			return true, r.checkReturn(ctx, r.round+1, ended)
		}
		r.finish(ctx, stepLoopEndFailed, "", g.Reason)
		return true, false
	}
	if ended.IsError && !r.Done(ended) && g.Status == goalActive {
		return true, r.checkReturn(ctx, r.round+1, ended)
	}
	return true, true
}

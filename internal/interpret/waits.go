package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store"
)

// waitHolds reports whether an epic condition of a standing wait holds once the epic it names is in phase: the epic is
// released, done, ended_with_gaps, met_at_base, or closed.
func waitHolds(phase string) bool {
	switch phase {
	case phaseReleased, phaseDone, phaseEndedWithGaps, phaseMetAtBase:
		return true
	}
	return store.IsClosedPhase(phase)
}

// passWaits judges the standing wait of every epic, whatever epics the pass names (see passEpics). Each epic condition
// of a wait names an epic, and the condition holds once that epic's phase holds it (waitHolds). When a condition holds
// at a sight the wait has not woken the planner for, the store adds the wait's pending trigger and records the sight
// (Store.WakeWait), so the same sight wakes the planner no second time. A read that fails is logged, and the next pass
// judges the waits again.
func (r *Runner) passWaits(ctx context.Context) {
	waits, err := r.store.StandingWaits(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list standing waits", "err", err)
		return
	}
	if len(waits) == 0 {
		return
	}
	epics, err := r.store.Epics(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list epics", "err", err)
		return
	}
	phases := make(map[string]string, len(epics))
	for _, epic := range epics {
		phases[epic.ID] = epic.Phase
	}
	for _, wait := range waits {
		for i, condition := range wait.Until {
			phase, known := phases[condition.Epic]
			if !known || !waitHolds(phase) || wait.SawPhase(i, phase) {
				continue
			}
			if err = r.store.WakeWait(ctx, wait.Epic, wait.Seq, i, phase, r.now()); err != nil {
				r.logger.ErrorContext(ctx, "wake the planner for a standing wait", "epic", wait.Epic, "err", err)
			}
		}
	}
}

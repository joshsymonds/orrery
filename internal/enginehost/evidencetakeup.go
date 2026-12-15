package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// Judging reports whether a drive of this Evidence holds the run with id. For a judging run that is its judge: from its
// start, which runs before the judge's step is stored and on a remote host can take minutes, through the wait on the step to
// the record of its verdict. The store holds no row for a start in flight, so the stall check asks here before it counts a
// judging run with no open judge step as one nothing judges.
func (e *Evidence) Judging(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, driven := e.cancels[id]
	return driven
}

// TakeUpJudging takes up each run of ids, judging runs the stall check found with no open judge step and no drive of this
// Evidence, and returns the ids it started a drive for, in the order given. A run whose drive is under way already keeps
// it, so no second judge starts (see driveOnce). Each drive reads its run again before it judges, since the stall check
// read it earlier: a run that has ended since, or that is no longer judging, is left as it is. Any other run is judged as
// Resume judges it after a restart (readoptJudge): a judge step stored under the run's next derived id is adopted and
// waited for, a recorded judge step that ended is decided on by its end, and otherwise the run's next judge starts. It
// returns errEvidenceClosed, wrapped, once Close has been called, with the ids it took up before that.
func (e *Evidence) TakeUpJudging(ctx context.Context, ids []string) ([]string, error) {
	defer e.calls.enter()()
	var taken []string
	for _, id := range ids {
		if ledger, ok := e.store.(interface {
			ProofOwnsRun(context.Context, string) (bool, error)
		}); ok {
			owned, err := ledger.ProofOwnsRun(ctx, id)
			if err != nil {
				return taken, fmt.Errorf("check judging owner: %w", err)
			}
			if owned {
				continue
			}
		}
		started, err := e.driveOnce(ctx, id, func(driveCtx context.Context) { e.takeUpDrive(driveCtx, id) })
		if err != nil {
			return taken, fmt.Errorf("take up judging evidence run %s: %w", id, err)
		}
		if started {
			taken = append(taken, id)
		}
	}
	return taken, nil
}

// takeUpDrive judges the run with id, which the stall check found judging with no judge under way, at its epic's
// repository, as readoptJudge judges a run after a restart. It reads the run again first and leaves it as it is when it is
// no longer judging. A run or epic that cannot be read is logged, and the run stays judging for a later pass to take up.
func (e *Evidence) takeUpDrive(ctx context.Context, id string) {
	run, err := e.store.EvidenceRun(ctx, id)
	if err != nil {
		e.logger.WarnContext(ctx, "judging evidence run not taken up, left for a later pass", "run", id, "err", err)
		return
	}
	if run.State != store.RunJudging {
		return
	}
	row, err := e.store.Epic(ctx, run.Epic)
	if err != nil {
		e.logger.WarnContext(ctx, "judging evidence run not taken up, left for a later pass", "run", id, "err", err)
		return
	}
	e.logger.WarnContext(ctx, "judging evidence run taken up: no judge was under way for it",
		"run", id, "epic", run.Epic, "judges", run.Judges, "judge_step", run.JudgeStep)
	e.readoptJudge(ctx, row.Repository, run)
}

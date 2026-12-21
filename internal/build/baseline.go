package build

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Keep the durable cursor at the first red while the checks run. Their ends
// wake the build independently. Only enter the synchronous proof driver once
// all due checks have ended, so the first one cannot serialize its siblings.
func (r *Runner) readBaselines(ctx context.Context, view *View) error {
	slots := make([]View, 1+len(view.Task.AdditionalEvidence))
	ready := true
	for i := range slots {
		slots[i] = *view
		slot := &slots[i]
		slot.Task.Build.ProofPos = int64(i)
		if slot.Task.RunItem(StageRed).AfterRelease {
			continue
		}
		check, found, err := r.nodeCheck(ctx, ordinaryCheckID(view.Epic, slot.Task, 0))
		if err != nil {
			return err
		}
		if !found {
			ready = false
			continue
		}
		slot.ordinaryCheck = &check
		if check.State != store.NodeEnded {
			ready = false
		}
	}
	view.baselines = slots
	if !ready || unitStopped(*view) {
		return nil
	}
	if err := r.assessBaselines(ctx, slots); err != nil {
		return err
	}
	return r.currentBaselines(ctx, *view)
}

func (r *Runner) assessBaselines(ctx context.Context, slots []View) error {
	var wg sync.WaitGroup
	errs := make([]error, len(slots))
	for i := range slots {
		if slots[i].ordinaryCheck == nil {
			continue
		}
		wg.Go(func() {
			if err := r.readOrdinaryResult(ctx, &slots[i]); err != nil {
				errs[i] = fmt.Errorf("%s: %w", proofLabel(slots[i].Task), err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// A sibling can spend time in judgment after another has settled. Check the
// live task and the exact receipts the writer would see after that wait.
func (r *Runner) currentBaselines(ctx context.Context, view View) error {
	epic, err := r.store.Epic(ctx, view.Epic)
	if err != nil {
		return fmt.Errorf("refresh baseline task: %w", err)
	}
	task, ok := taskOf(epic, view.Task.Seq)
	if !ok || epic.Paused || epic.Parked != "" || !sameBaselineTask(view.Task, task) {
		return proof.ErrStale
	}
	reds, err := r.ordinaryBaseline(ctx, view.Epic, task)
	if err != nil {
		return err
	}
	if len(reds) != len(view.baselines) {
		return proof.ErrStale
	}
	// A checking version records the primary receipt on its final red.
	view.baselines[len(reds)-1].ordinaryReds = reds
	for i, slot := range view.baselines {
		check := slot.ordinaryCheck
		if check != nil && check.NotRun == "" && !store.EnvironmentExited(check.Exit, check.TimedOut) &&
			reds[i].ID != check.ID {
			return fmt.Errorf(
				"%s baseline %s superseded by %s: %w",
				proofLabel(slot.Task),
				check.ID,
				reds[i].ID,
				proof.ErrStale,
			)
		}
	}
	return nil
}

func sameBaselineTask(before, current store.ChangeTask) bool {
	previous, _ := before.Checking()
	pending, _ := current.Checking()
	return current.Status == taskOpen && current.ParallelBaseline() && before.Build == current.Build &&
		before.Version == current.Version && before.Generation == current.Generation && previous.Version == pending.Version
}

// Reduce in proof order, regardless of completion order. Commit the clean
// prefix together with the first park or retry, or move to implementation
// after the final slot. The write still compares against the original build.
func decideBaselines(view View) Action {
	if unitStopped(view) {
		return Action{Kind: ActNone}
	}
	for _, slot := range view.baselines {
		if slot.ordinaryCheck == nil && !slot.Task.RunItem(StageRed).AfterRelease {
			return Action{Kind: ActBaselines}
		}
	}
	for _, slot := range view.baselines {
		if slot.ordinaryCheck != nil && slot.ordinaryCheck.State != store.NodeEnded {
			return Action{Kind: ActNone}
		}
	}
	var action Action
	for _, slot := range view.baselines {
		action = Decide(slot)
		if action.Kind != ActMove || action.Next.ProofPos != slot.Task.Build.ProofPos+1 {
			break
		}
	}
	return action
}

func (r *Runner) startBaselines(ctx context.Context, epic store.ChangeRow, slots []View) bool {
	for _, slot := range slots {
		if slot.ordinaryCheck != nil || slot.Task.RunItem(StageRed).AfterRelease {
			continue
		}
		if !r.runOrdinaryCheck(ctx, epic, slot, decideOrdinary(slot)) {
			return false
		}
	}
	return true
}

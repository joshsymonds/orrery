package build

import (
	"context"
	"fmt"
	"strings"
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
	errs := r.assessBaselines(ctx, slots)
	return r.currentBaselines(ctx, view, errs)
}

func (r *Runner) assessBaselines(ctx context.Context, slots []View) []error {
	var wg sync.WaitGroup
	errs := make([]error, len(slots))
	for i := range slots {
		if slots[i].ordinaryCheck == nil {
			continue
		}
		wg.Go(func() {
			errs[i] = r.readOrdinaryResult(ctx, &slots[i])
		})
	}
	wg.Wait()
	return errs
}

// Judgment can outlast a change in authority. Refresh the stop flags before
// reporting a failure or advancing the task under its original build.
func (r *Runner) refreshBaseline(ctx context.Context, view *View) error {
	epic, err := r.store.Epic(ctx, view.Epic)
	if err != nil {
		return fmt.Errorf("refresh baseline task: %w", err)
	}
	task, ok := taskOf(epic, view.Task.Seq)
	view.Paused, view.Parked = epic.Paused, epic.Parked != ""
	if ok {
		view.TaskParked = task.Park.Parked()
	}
	if unitStopped(*view) {
		return nil
	}
	if !ok || !sameBaselineTask(view.Task, task) || len(view.baselines) > 0 && !task.ParallelBaseline() {
		return fmt.Errorf("task T%d changed during baseline judgment: %w", view.Task.Seq, proof.ErrStale)
	}
	return nil
}

// Keep the clean prefix through the first wait, park or retry. A later
// sibling's error matters only once every earlier proof can advance.
func (r *Runner) currentBaselines(ctx context.Context, view *View, errs []error) error {
	if err := r.refreshBaseline(ctx, view); err != nil || unitStopped(*view) {
		return err
	}
	reds, err := r.ordinaryBaseline(ctx, view.Epic, view.Task)
	if err != nil {
		return err
	}
	if len(reds) != len(view.baselines) {
		return fmt.Errorf("baseline receipts: got %d, want %d: %w", len(reds), len(view.baselines), proof.ErrStale)
	}
	// A checking version records the primary receipt on its final red.
	view.baselines[len(reds)-1].ordinaryReds = reds
	for i, slot := range view.baselines {
		if errs[i] != nil {
			return fmt.Errorf("%s: %w", proofLabel(slot.Task), errs[i])
		}
		if stale := currentBaseline(slot, reds[i]); stale != nil {
			return stale
		}
		if i < len(view.baselines)-1 {
			action := Decide(slot)
			if !advancesBaseline(slot, action) {
				view.baselines = view.baselines[:i+1]
				break
			}
		}
	}
	return nil
}

func currentBaseline(slot View, latest store.NodeCheck) error {
	check := slot.ordinaryCheck
	if check == nil || check.NotRun != "" || store.EnvironmentExited(check.Exit, check.TimedOut) ||
		latest.ID == check.ID {
		return nil
	}
	return fmt.Errorf("%s baseline %s superseded by %s: %w",
		proofLabel(slot.Task), check.ID, latest.ID, proof.ErrStale)
}

// A serial retry can outlive a change to the receipts selected by path.
// Before settling a checking version, require its own applicable measurements,
// including when the final slot is deferred. Earlier slots can precede a
// rerun of the current slot but cannot belong to another attempt or item.
func checkPriorBaselines(view View) error {
	task := view.Task
	_, checking := task.Checking()
	last := task.Build.ProofPos
	if !checking || last != int64(len(task.AdditionalEvidence)) || last == 0 {
		return nil
	}
	if len(view.ordinaryReds) != 1+len(task.AdditionalEvidence) {
		return fmt.Errorf("checking baseline receipts for T%d: %w", task.Seq, proof.ErrMissingProgress)
	}
	for pos := range last {
		task.Build.ProofPos = pos
		if task.RunItem(StageRed).AfterRelease {
			continue
		}
		red := view.ordinaryReds[pos]
		if !checkingMeasurement(task, red) || !matchesCheckingBaseline(view.Epic, task, red) {
			return fmt.Errorf(
				"%s checking baseline %s at %s: %w",
				proofLabel(task),
				red.ID,
				task.Build.Base,
				proof.ErrStale,
			)
		}
	}
	return nil
}

func matchesCheckingBaseline(epic string, task store.ChangeTask, check store.NodeCheck) bool {
	for ; task.Build.Rerun >= 0; task.Build.Rerun-- {
		if task.MatchesCapture(epic, check) {
			return true
		}
	}
	return false
}

func sameBaselineTask(before, current store.ChangeTask) bool {
	previous, _ := before.Checking()
	pending, _ := current.Checking()
	return current.Status == taskOpen && before.Build == current.Build &&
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
	return jointBaselineDecision(view.baselines)
}

// A surprise consumes a real measurement and advances the cursor. A
// refusal, timeout or retry stays on its slot and cannot be consumed.
func advancesBaseline(slot View, a Action) bool {
	return (a.Kind == ActMove || a.Kind == ActPark) && a.Next.ProofPos == slot.Task.Build.ProofPos+1
}

// Group surprises on the way to implementation or a necessary park.
// Otherwise stop at the first unresolved slot, retaining later captures.
func jointBaselineDecision(slots []View) Action {
	last := Decide(slots[len(slots)-1])
	if len(slots) == 1 {
		return last
	}
	var reasons []string
	var prefix store.TaskBuild
	for _, slot := range slots[:len(slots)-1] {
		a := Decide(slot)
		if a.Kind != ActPark {
			continue
		}
		prefix = a.Next
		reasons = append(reasons, a.Reason)
	}
	if len(reasons) == 0 {
		return last
	}
	next := last.Next
	if last.Kind == ActPark {
		reasons = append(reasons, last.Reason)
	} else if last.Kind != ActMove || last.Next.Stage != StageImplement {
		next = prefix
	}
	next.Held = HeldParked
	return Action{Kind: ActPark, Next: next, Reason: strings.Join(reasons, "\n")}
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

package build

import (
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// retainedFailure is the failed green receipt a handoff already holds at its exact commit, and its proof position. The
// next try can return the same commit under a new step and attempt. Neither is an input of the capture, so the receipt
// still answers for it. It is only ever a failure: it ends the try and never advances one.
type retainedFailure struct {
	check store.NodeCheck
	pos   int64
}

// unchangedAt returns the retained failure of task at commit, nil when there is none or when the orchestrator asked
// for another sample (seen.Remeasure).
func unchangedAt(checks []store.NodeCheck, task store.ChangeTask, commit string) *retainedFailure {
	if commit == "" || !task.OrdinaryCaptures() || remeasures(task.Build.Decided) {
		return nil
	}
	check, pos, failed := store.FailedCandidate(checks, task, commit)
	if !failed {
		return nil
	}
	return &retainedFailure{check: check, pos: pos}
}

// failure returns the retained failure as the capture gave it, after a line that says nothing was measured again.
func (u *retainedFailure) failure(task store.ChangeTask) string {
	task.Build.ProofPos = u.pos
	return "unchanged handoff, not measured again: " + greenFailure(task, ordinaryGreenFailure(u.check))
}

// commissionHead keeps the checkout paired with the generation's comparison.
// A take_main can pass while that generation is collecting receipts or working.
// Earlier Git work stays on its branch until integration. Never start it on a
// newer upstream tree under older ownership checks.
func (r *Runner) commissionHead(ctx context.Context, epic store.ChangeRow, task store.ChangeTask) (string, error) {
	head := workHead(epic, task)
	if !task.DirectAssignment() || epic.Base == task.Build.Base || head == task.Build.Base {
		return head, nil
	}
	runs, err := r.store.NodeRuns(ctx, epic.ID)
	if err != nil {
		return "", fmt.Errorf("read upstream merges for %s: %w", epic.ID, err)
	}
	for _, run := range runs {
		if run.Kind != store.TakeMainKind || run.State != store.NodeEnded || run.Outcome != "passed" {
			continue
		}
		merge, parseErr := kinds.ParseTakeMainResult(run.Result)
		if parseErr != nil {
			return "", fmt.Errorf("read upstream merge %s: %w", run.Path, parseErr)
		}
		if merge.PreviousOrigin == task.Build.Base && merge.Base != "" && merge.Merge != "" {
			return merge.Base, nil
		}
	}
	return "", fmt.Errorf("no integrated tip recorded for %s at comparison %s", epic.ID, task.Build.Base)
}

// readHandoff sets what an ended implementer step left: the HEAD and tree of its worktree, the refs it moved, and the
// failure a done handoff retains at that HEAD.
func (r *Runner) readHandoff(ctx context.Context, epic store.ChangeRow, view *View) error {
	view.Head = r.head(ctx, epic, view.Step.Workspace)
	retained, headErr := r.commissionHead(ctx, epic, view.Task)
	if headErr != nil {
		return headErr
	}
	if retained != view.Task.Build.Base {
		view.returnedHead = retained
	}
	view.Tree = r.tree(ctx, epic, view.Step.Workspace, view.Step.ID)
	if build := view.Task.Build; build.Refs != "" {
		moves, err := r.refMoves(ctx, epic, build.Refs, build.Base, view.Head)
		if err != nil {
			return err
		}
		view.RefMoves = moves
	}
	if view.Step.End != endDone || view.Head == "" || !view.Task.OrdinaryCaptures() {
		return nil
	}
	checks, err := r.store.OrdinaryChecks(ctx, view.Epic, view.Task, StageGreen, view.Head)
	if err != nil {
		return fmt.Errorf("read receipts of handoff %s: %w", view.Head, err)
	}
	view.unchanged = unchangedAt(checks, view.Task, view.Head)
	return nil
}

// remeasures reports whether this try still owes a sample of an unchanged handoff.
func remeasures(decided string) bool {
	entries := seenOf(decided)
	return len(entries) > 0 && entries[len(entries)-1].Remeasure
}

// sampled returns decided with no sample owed, once the try that owed it has ended.
func sampled(decided string) string {
	if !remeasures(decided) {
		return decided
	}
	kept := ""
	for _, entry := range seenOf(decided) {
		entry.Remeasure = false
		kept = remember(kept, entry)
	}
	return kept
}

// releasedDecisions returns what a released park keeps of build's decisions: a sample still owed to the open try. It
// has no key, so it repeats no later decision.
func releasedDecisions(build store.TaskBuild) string {
	if build.Stage == StageOrchestrate || !remeasures(build.Decided) {
		return ""
	}
	entries := seenOf(build.Decided)
	return remember("", seen{Name: entries[len(entries)-1].Name, Remeasure: true})
}

// UnchangedHandoff returns the StepsConfig.Unchanged of the build's steps: the id of the failed receipt a task's
// current implementer step hands back unchanged at commit, "" when its gate is due.
func UnchangedHandoff(st interface {
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	OrdinaryChecks(
		ctx context.Context, epic string, task store.ChangeTask, phase, revision string,
	) ([]store.NodeCheck, error)
},
) func(ctx context.Context, epic, task, step, commit string) (string, error) {
	return func(ctx context.Context, epic, label, step, commit string) (string, error) {
		if epic == "" || label == "" {
			return "", nil
		}
		row, err := st.Epic(ctx, epic)
		if err != nil {
			return "", fmt.Errorf("read epic %s for handoff: %w", epic, err)
		}
		i := slices.IndexFunc(row.Tasks, func(task store.ChangeTask) bool { return taskLabel(task.Seq) == label })
		if i < 0 || row.Tasks[i].Build.Stage != StageImplement {
			return "", nil
		}
		// Start returns before the step ID is recorded. Use the same identity
		// as the builder, even while the write is outstanding.
		task := row.Tasks[i]
		_, current := unitIDs(unitScope(epic, task), task, task.Build)
		if current != step {
			return "", nil
		}
		if !task.OrdinaryCaptures() || remeasures(task.Build.Decided) {
			return "", nil
		}
		checks, err := st.OrdinaryChecks(ctx, epic, task, StageGreen, commit)
		if err != nil {
			return "", fmt.Errorf("read receipts of epic %s for handoff: %w", epic, err)
		}
		if unchanged := unchangedAt(checks, task, commit); unchanged != nil {
			return unchanged.check.ID, nil
		}
		return "", nil
	}
}

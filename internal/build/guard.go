package build

import (
	"context"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/guard"
	"github.com/joshsymonds/orrery/internal/store"
)

// taskFailed is the status of a task that failed. Its evidence is no longer guarded.
const taskFailed = "failed"

// guardSpec returns what the guard judges task's commit against: the test files and captures of the epic's Requirements'
// items and of all proofs of each task not failed, this task included, all its own proofs' test files and test changes.
func guardSpec(epic store.ChangeRow, task store.ChangeTask) guard.Spec {
	var spec guard.Spec
	for _, requirement := range epic.Requirements {
		spec.Guarded = append(spec.Guarded, requirement.Item.Tests...)
		spec.CaptureArgs = append(spec.CaptureArgs, requirement.Item.Capture...)
	}
	for _, other := range epic.Tasks {
		if other.Status == taskFailed {
			continue
		}
		spec.Guarded = append(spec.Guarded, other.Evidence.Tests...)
		spec.CaptureArgs = append(spec.CaptureArgs, other.Evidence.Capture...)
		for _, proof := range other.AdditionalEvidence {
			spec.Guarded = append(spec.Guarded, proof.Tests...)
			spec.CaptureArgs = append(spec.CaptureArgs, proof.Capture...)
		}
	}
	spec.Own = append(spec.Own, task.Evidence.Tests...)
	for _, proof := range task.AdditionalEvidence {
		spec.Own = append(spec.Own, proof.Tests...)
	}
	spec.Owned = task.TestChanges
	return spec
}

// guardCommit checks the commit action.Next holds green against the guard before that build is stored. A commit the
// guard passes is stored with its declarations (storeGuarded); its facts are left to the task's floor reviewer, which
// guard.FactLines gives. A refusal stores its text as the build's guard, then ends the try with the text as the
// failure, and the task keeps its worktree, so the orchestrator's next try carries the refusal in its brief. A check
// that errs is reported, and the task waits for the next pass.
func (r *Runner) guardCommit(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	host, err := r.hostOf(epic)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "guard implementer commit", err)
		return false
	}
	judgments, err := guard.Check(
		ctx, host, epic.Repository, from.Base, action.Next.Revision, guardSpec(epic, view.Task),
	)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "guard implementer commit", err)
		return false
	}
	refusals := guard.Refusals(judgments)
	if len(refusals) != 0 {
		text := guardText(refusals)
		refused := from
		refused.Guard = text
		if !r.written(
			ctx,
			epic.ID,
			seq,
			"store guard refusal",
			r.store.SetTaskBuild(ctx, epic.ID, seq, from, refused),
		) {
			return false
		}
		view.Task.Build = refused
		return r.execute(ctx, epic, view, spend(view, text))
	}
	step := view.Step
	if step == nil || step.Schema != ImplementerSchema {
		return r.storeGuarded(ctx, epic, view, action)
	}
	head := action.Next.Revision
	if why := enginehost.WriterWorkspaceFailure(ctx, host, step.Workspace, head); why != "" {
		return r.execute(ctx, epic, view, spend(view, why))
	}
	why, err := enginehost.WriterDeclarationFailure(ctx, host, epic.Repository, from.Base, head, []byte(step.Result))
	if err != nil {
		r.failed(ctx, epic.ID, seq, "check implementer declarations", err)
		return false
	}
	if why != "" {
		return r.execute(ctx, epic, view, spend(view, why))
	}
	return r.storeGuarded(ctx, epic, view, action)
}

// storeGuarded stores action.Next, the build of a commit the guard passed, with the declarations its return made. The
// files the task does not own are granted first, by action.Version, which stores the build too, so the task owns each
// file before its declared list is stored. Then the gate-needed changes and the declared files, each as its whole list,
// are stored on the build, each in its own write. A return that declares nothing stores the build alone.
func (r *Runner) storeGuarded(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from, next := view.Task.Seq, view.Task.Build, action.Next
	stored := false
	if len(action.Version.Files) > 0 {
		err := r.store.GrantTaskFiles(ctx, epic.ID, seq, from, next, action.Version, r.now())
		if !r.written(ctx, epic.ID, seq, "grant declared files", err) {
			return false
		}
		from, stored = next, true
	}
	if len(action.GateChanges) > 0 {
		err := r.store.SetTaskBuildGateChanges(ctx, epic.ID, seq, from, next, action.GateChanges)
		if !r.written(ctx, epic.ID, seq, "move build declaring gate changes", err) {
			return false
		}
		from, stored = next, true
	}
	if len(action.Declared) > 0 {
		err := r.store.SetTaskBuildDeclaredFiles(ctx, epic.ID, seq, from, next, action.Declared)
		return r.written(ctx, epic.ID, seq, "move build declaring files", err)
	}
	if stored {
		return true
	}
	return r.written(ctx, epic.ID, seq, "move build", r.store.SetTaskBuild(ctx, epic.ID, seq, from, next))
}

// guardText returns the refusal text of a guard that refused: `guard refused: ` and each refusal in order, joined with
// `; `.
func guardText(refusals []guard.Refusal) string {
	texts := make([]string, 0, len(refusals))
	for _, refusal := range refusals {
		texts = append(texts, refusal.String())
	}
	return "guard refused: " + strings.Join(texts, "; ")
}

package build

import (
	"context"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/guard"
	"github.com/joshsymonds/orrery/internal/hostexec"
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
	if len(refusals) == 0 {
		if step := view.Step; step != nil && step.Schema == ImplementerSchema {
			head := action.Next.Revision
			if why := enginehost.WriterWorkspaceFailure(ctx, host, step.Workspace, head); why != "" {
				return r.execute(ctx, epic, view, spend(view, why))
			}
			ret, _ := parseImplementerReturn(step.Result)
			why, err := declarationFailure(ctx, host, epic.Repository, from.Base, head, ret)
			if err != nil {
				r.failed(ctx, epic.ID, seq, "check implementer declarations", err)
				return false
			}
			if why != "" {
				return r.execute(ctx, epic, view, spend(view, why))
			}
		}
		return r.storeGuarded(ctx, epic, view, action)
	}
	text := guardText(refusals)
	refused := from
	refused.Guard = text
	if !r.written(ctx, epic.ID, seq, "store guard refusal", r.store.SetTaskBuild(ctx, epic.ID, seq, from, refused)) {
		return false
	}
	view.Task.Build = refused
	return r.execute(ctx, epic, view, spend(view, text))
}

// Only fresh exceptions on done must describe the candidate diff. A
// needs_context grant request can precede the edit it would authorize.
func declarationFailure(
	ctx context.Context,
	host hostexec.Host,
	repo, base, head string,
	ret implementerReturn,
) (string, error) {
	if len(ret.DeclaredFiles)+len(ret.GateChanges) == 0 {
		return "", nil
	}
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir: repo, Args: []string{"diff", "--name-only", "-z", "--no-renames", base, head},
	})
	if err != nil {
		return "", err
	}
	changed := make(map[string]bool)
	for path := range strings.SplitSeq(string(out), "\x00") {
		changed[path] = true
	}
	for _, file := range ret.DeclaredFiles {
		if !changed[file.Path] {
			return "declared_files path absent from the checked diff: " + file.Path, nil
		}
	}
	for _, file := range ret.GateChanges {
		if !changed[file.Path] {
			return "gate_changes path absent from the checked diff: " + file.Path, nil
		}
	}
	return "", nil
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

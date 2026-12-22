package build

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

// OrdinaryBrief renders the prompt of an implementer step for task of epic: the
// task and its spec version lines, its Deliverable, owned files and test changes, its gate, the gate-needed changes
// its earlier tries declared, each proof's claim and capture with the baseline receipt the engine ran at the task's
// base (reds, by proof position), the Requirements it covers and the epic's Must Not Ship entries, the previous try and
// attempt when there was one, and the closing instructions: work test first, commit, and return. orreryd runs each
// capture again at the commit and keeps both runs as receipts for the independent verifier at release, so the brief
// names no gatherer and no evidence judge, and the implementer's own account is not proof.
func OrdinaryBrief(
	epic store.ChangeRow, task store.ChangeTask, gate gates.Gate, reds []store.NodeCheck, failure string,
	previous PreviousAttempt,
) string {
	lines := slices.Concat(
		[]string{
			fmt.Sprintf("You implement task T%d of epic %s (%s) in this worktree, whose task base is %s.",
				task.Seq, epic.ID, epic.Title, task.Build.Base),
			"Task: " + task.Title,
		},
		taskspec.Lines(task),
		[]string{"Deliverable: " + task.Deliverable, ownedFilesHeading},
		bullets(task.Files),
		[]string{
			writerFilesRule,
			"Test changes this task may make to the guarded tests:",
		},
		bullets(task.TestChanges),
		[]string{
			"Outside those test changes, orreryd's guard refuses a commit that changes a file a capture runs.",
			writerGate(task, gate),
			"Only make changes beyond the Deliverable when a gate or capture requires them. Keep each minimal " +
				"and give each path and reason in gate_changes, also in declared_files if outside the owned list.",
		},
		declaredLines(task.GateChanges),
		ordinaryProofLines(task, reds),
		[]string{requirementsHeading},
		requirementLines(epic.Requirements, task.Requirements),
		[]string{"Must Not Ship:"},
		bullets(epic.Exclusions),
	)
	if failure != "" {
		lines = append(lines, previousTryLines(task, failure)...)
	}
	lines = append(lines, previousAttemptLines(previous)...)
	lines = append(lines, worktreeLines(task.Build.Base,
		"Assess all baseline receipts together before editing. Check which assertions actually ran. "+
			"A passing control or an absent test can give exit 0. Neither demonstrates the change. "+
			"A result the plan did not expect is yours to assess. "+
			"If the base already satisfies the deliverable, return blocked before editing "+
			"with the receipt IDs and decisive evidence. Use needs_context for uncertainty you cannot resolve. "+
			"Confirm the named failure. If a test is missing, write it and run it to confirm the intended failure "+
			"before the fix. Reuse an applicable receipt.")...)
	lines = append(
		lines,
		"The controller collects the required captures at the applicable revisions for independent verification. "+
			"Leave after-release proofs to the release process.",
	)
	return strings.Join(append(lines, writerReturnLines()...), "\n")
}

// ordinaryProofLines renders each proof of task, in proof order: its claim, its capture with its limit, and the
// baseline receipt reds holds for it, with the check's id, revision, exit and the newest lines of its output. A proof
// due after release has no baseline.
func ordinaryProofLines(task store.ChangeTask, reds []store.NodeCheck) []string {
	var lines []string
	for pos := range 1 + len(task.AdditionalEvidence) {
		at := task
		at.Build.ProofPos = int64(pos)
		item := at.RunItem(StageGreen)
		if len(task.AdditionalEvidence) > 0 {
			lines = append(lines, fmt.Sprintf("Proof %d:", pos+1))
		}
		lines = append(lines,
			"Claim: "+item.Conclusion,
			fmt.Sprintf("Capture: %s (limit %ds)", shellWords(item.Capture), item.Limit),
		)
		if item.AfterRelease {
			lines = append(lines, "This proof is due after release: no baseline runs before it.")
			continue
		}
		if pos >= len(reds) || reds[pos].ID == "" {
			lines = append(lines, "Baseline receipt: none read.")
			continue
		}
		red := reds[pos]
		ended := fmt.Sprintf("exit %d", red.Exit)
		if red.TimedOut {
			ended = "timed out"
		}
		lines = append(lines, fmt.Sprintf("Baseline receipt %s at %s: %s", red.ID, red.Revision, ended))
		for _, stream := range []struct{ name, text string }{{"stdout", red.Stdout}, {"stderr", red.Stderr}} {
			if tail := failtext.Tail(stream.text); tail != "" {
				lines = append(lines, "Its "+stream.name+" ends:", "```", tail, "```")
			}
		}
	}
	return lines
}

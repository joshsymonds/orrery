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

// OrdinaryBrief renders the prompt of an implementer step for task of epic under the private ordinary delivery: the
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
		[]string{"Deliverable: " + task.Deliverable, "Owned files (change only these):"},
		bullets(task.Files),
		[]string{
			"Change every file the Deliverable needs. Declare each file beyond this list that you change in " +
				"declared_files, with the reason your work needs it.",
			"Test changes this task may make to the guarded tests:",
		},
		bullets(task.TestChanges),
		[]string{
			"Outside those test changes, orreryd's guard refuses a commit that changes a file a capture runs.",
			fmt.Sprintf("Gate: %s. After you return done, orreryd runs `%s` on your commit. When it fails, orreryd "+
				"sends you its output: fix the cause, commit the fix on top, and return done again.",
				task.Gate, shellWords(gate.Argv)),
			"A change the Deliverable does not name that the gate or a capture cannot pass without goes in " +
				"gate_changes, each file with the reason; keep it no larger than that need.",
		},
		declaredLines(task.GateChanges),
		ordinaryProofLines(task, reds),
		[]string{"Requirements:"},
		requirementLines(epic.Requirements, task.Requirements),
		[]string{"Must Not Ship:"},
		bullets(epic.Exclusions),
	)
	if failure != "" {
		lines = append(lines, previousTryLines(task, failure)...)
	}
	lines = append(lines, previousAttemptLines(previous)...)
	lines = append(lines, worktreeLines(task.Build.Base)...)
	lines = append(lines,
		"Work test first. Inspect the baseline receipt for the named failure before editing. If a test is missing, "+
			"write it first and run it through orrery command run before the fix. Reuse an applicable receipt. "+
			"Return your commit for the engine to measure it. Explain any additional runs.",
		fmt.Sprintf("Commit your work on top of the start commit %s, never amend or rewrite a commit, then return "+
			"status done with commit set to the full id of HEAD and a short summary that names anything you doubt.",
			task.Build.Base),
		"After you return, orreryd runs each capture at your commit and keeps that run and the baseline as "+
			"receipts; an independent verifier judges the claims from those receipts at release, not from your summary.",
		"needs_context means the work needs facts you do not have, named in summary. blocked means the task cannot "+
			"be done as written. Return one of them, with the reason in summary, when you cannot finish.",
		"Anything you ask, a decision you cannot make yourself, goes in question, whatever your status; a return "+
			"with a question is decided before your commit is checked.",
	)
	return strings.Join(lines, "\n")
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

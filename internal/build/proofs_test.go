package build

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestProofsThroughJudgement(t *testing.T) {
	t.Parallel()
	plan := reproPlan()
	extra := plan.Tasks[0].Evidence
	extra.Conclusion, extra.Judge = "the extra test proves persistence", "second judge"
	extra.Capture = []string{"scripts/check-extra"}
	plan.Tasks[0].Evidence = suppliedPlan().Tasks[0].Evidence
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{extra}
	f := newPlanFixture(t, plan)
	checks := &reproChecks{store: f.store}
	f.runner.checks = checks
	f.pass()
	firstRed := f.lastRun()
	f.addRun(firstRed.id, StageRed, f.base, 1, evidence.VerdictFails)
	f.pass()
	secondRed := f.lastRun()
	if secondRed.id == firstRed.id || secondRed.phase != StageRed || len(f.steps.starts) != 0 {
		t.Fatalf("after first red got %+v, want an independent second red before implementing", secondRed)
	}
	f.addRun(secondRed.id, StageRed, f.base, 0, evidence.VerdictHolds)
	f.pass()
	task := f.task()
	if task.Red == nil || task.Red.ID != firstRed.id || len(task.AdditionalRuns) != 1 ||
		task.AdditionalRuns[0].Red == nil || task.AdditionalRuns[0].Red.ID != secondRed.id ||
		len(task.Notes) != 1 || !strings.Contains(task.Notes[0], "proof 2 red") {
		t.Fatalf("reds or note missing: %+v", task)
	}
	if !strings.Contains(f.lastStart().Prompt, extra.Conclusion) ||
		!strings.Contains(strings.Join(reviewEvidenceLines(task), "\n"), extra.Conclusion) {
		t.Fatal("implementer or reviewer missing the extra conclusion")
	}
	commit := reproCommit(t, f.addTaskWorktree(task.Build.Step))
	f.setStep(task.Build.Step, endDone, guardDone(commit))
	f.pass()
	firstGreen := f.lastRun()
	if firstGreen.phase != StageGreen || firstGreen.revision != commit || len(checks.runs) != 0 {
		t.Fatalf("first proof = %+v, want green at commit without a reproduction", firstGreen)
	}
	f.addRun(firstGreen.id, StageGreen, commit, 0, evidence.VerdictHolds)
	f.pass()
	if len(checks.runs) != 1 || !slices.Equal(checks.runs[0].Argv, extra.Capture) {
		t.Fatalf("reproductions = %+v, want only the extra proof's command", checks.runs)
	}
	endReproPassing(t, f, checks)
	f.pass()
	judge := f.lastStart()
	if judge.AgentGate == nil || judge.AgentGate.Agent != extra.Judge ||
		!strings.Contains(
			judge.Prompt,
			"judged holds against the conclusion",
		) || !strings.Contains(judge.Prompt, extra.Conclusion) {
		t.Fatalf("second proof's reproduction judge got wrong input: %+v", judge)
	}
	f.setStep(judge.ID, endDone, reproJudgeReturn(verdictHolds, "a rename", ""))
	f.pass()
	secondGreen := f.lastRun()
	if secondGreen.id == firstGreen.id || secondGreen.phase != StageGreen || !secondGreen.retried {
		t.Fatalf("second green = %+v, want fresh judgement", secondGreen)
	}
	f.addRun(secondGreen.id, StageGreen, commit, 0, evidence.VerdictHolds)
	f.pass()
	task = f.task()
	if task.Green == nil || task.Green.ID != firstGreen.id || task.AdditionalRuns[0].Green == nil ||
		task.AdditionalRuns[0].Green.ID != secondGreen.id || task.Status != "done" {
		t.Fatalf("both proofs should be kept on acceptance: %+v", task)
	}
}

func TestProofsVersionChangeRechecksAllItems(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{approachCheckItem()}
	f := newPlanFixture(t, plan)
	f.writeRoles(orchAgent, plannerAgent)
	f.pass()
	if len(f.checks.runs) != 2 {
		t.Fatalf("expected two initial red captures, got %+v", f.checks.runs)
	}
	f.finishCheck(f.checks.runs[0].ID, store.NodeCheckEnd{Exit: 1})
	old := f.lastCheck()
	f.finishCheck(old.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	f.setStep(f.task().Build.Step, endDone, guardDone(f.base))
	f.pass()
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 0})
	f.pass()
	failed := f.lastCheck()
	f.finishCheck(failed.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	if got := f.task(); got.Build.Stage != StageOrchestrate || !strings.Contains(got.Build.Failure, "proof 2") ||
		!strings.Contains(got.Build.Failure, failed.ID) {
		t.Fatalf("failed proof not visible: %+v", got)
	}
	approachWithItem(t, f, redCheckItem())
	before := len(f.checks.runs)
	f.pass()
	if len(f.checks.runs) != before+2 {
		t.Fatalf("expected both checking version captures together, got %+v", f.checks.runs[before:])
	}
	primary := f.checks.runs[before]
	if got := f.task(); primary.Path != store.OrdinaryReceiptPath(1, 0, StageRed, 0) || got.Build.ProofPos != 0 ||
		got.AdditionalRuns[0].Green != nil {
		t.Fatalf("version change did not restart at primary red with greens cleared: %+v", got)
	}
	f.finishCheck(primary.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	again := f.lastCheck()
	_, checking := f.task().Checking()
	if !checking || again.Path != store.OrdinaryReceiptPath(1, 0, StageRed, 1) || again.ID == old.ID ||
		again.ID == primary.ID {
		t.Fatalf("version settled without an independent second red: %+v", again)
	}
	f.finishCheck(again.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	got := f.task()
	if got.Build.Stage != StageImplement || got.Versions[0].RedRun != primary.ID || got.Version != 2 ||
		!strings.Contains(f.lastStart().Prompt, again.ID) {
		t.Fatalf("checking version did not apply with both fresh reds: %+v", got)
	}
	f.setStep(got.Build.Step, endDone, guardDone(f.base))
	f.pass()
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 0})
	f.pass()
	retry := f.lastCheck()
	if retry.Path != store.OrdinaryReceiptPath(1, 0, StageGreen, 1) || retry.ID == failed.ID ||
		f.task().Build.ProofPos != 1 {
		t.Fatalf("second green after re-brief = %+v, want an independent retry", retry)
	}
	f.finishCheck(retry.ID, store.NodeCheckEnd{Exit: 0})
	f.pass()
	if done := f.task(); done.Status != "done" || store.OrdinaryCandidate(f.receipts(), done)[1].ID != retry.ID {
		t.Fatalf("fresh green did not settle the task: %+v", done)
	}
}

func TestProofsEachProtectTheirTestsAndCapture(t *testing.T) {
	t.Parallel()
	own := evidence.Item{Tests: []string{"own_test.go"}, Capture: []string{"own.sh"}}
	other := evidence.Item{Tests: []string{"other_test.go"}, Capture: []string{"other.sh"}}
	task := store.ChangeTask{Seq: 1, AdditionalEvidence: []evidence.Item{own}}
	spec := guardSpec(store.ChangeRow{Tasks: []store.ChangeTask{
		task, {Seq: 2, AdditionalEvidence: []evidence.Item{other}},
		{Seq: 3, Status: taskFailed, AdditionalEvidence: []evidence.Item{other}},
	}}, task)
	if !slices.Equal(spec.Own, own.Tests) || !slices.Equal(spec.Guarded, []string{"own_test.go", "other_test.go"}) ||
		!slices.Equal(spec.CaptureArgs, []string{"own.sh", "other.sh"}) {
		t.Fatalf("guard = %+v, want both live proofs guarded and only T1's tests its own", spec)
	}
}

func TestProofsInterruptedRedResumesBeforeImplementing(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{
		Seq: 1, Evidence: passPlan().Tasks[0].Evidence, AdditionalEvidence: []evidence.Item{redCheckItem()},
		Build: store.TaskBuild{Stage: StageImplement, Attempt: 2, Base: "base"},
	}
	view := View{Task: task, ordinaryReds: []store.NodeCheck{{ID: "primary"}, {}}}
	if got := Decide(view); got.Kind != ActMove || got.Next.Stage != StageRed || got.Next.ProofPos != 0 {
		t.Fatalf("missing secondary red after a change of approach: %+v, want a fresh red cycle", got)
	}
	view.ordinaryReds[1].ID = "secondary"
	if got := Decide(view); got.Kind != ActSnapshot {
		t.Fatalf("complete reds: %+v, want implementer snapshot", got)
	}
}

func TestProofsRetriesStayWithTheActiveProof(t *testing.T) {
	t.Parallel()
	item := reproPlan().Tasks[0].Evidence
	task := store.ChangeTask{
		Seq: 1, Evidence: suppliedPlan().Tasks[0].Evidence, AdditionalEvidence: []evidence.Item{item, item},
		Build: store.TaskBuild{Stage: StageGreen, Attempt: 1, Revision: "tip"},
	}
	primaryRepro := RunID(passEpic, task, unitRepro, 1, 0)
	primaryJudge := reproJudgeID(passEpic, 1, task.Build, 0)
	task.Build.ProofPos = 1
	if primaryRepro == RunID(passEpic, task, unitRepro, 1, 0) ||
		primaryJudge == reproJudgeID(passEpic, 1, task.Build, 0) {
		t.Fatal("identical proofs share a reproduction or judge")
	}
	revised := task.Build
	revised.RedRun = "new primary red"
	if reproJudgeID(passEpic, 1, task.Build, 0) == reproJudgeID(passEpic, 1, revised, 0) {
		t.Fatal("the new primary red reused an earlier reproduction judge")
	}
	view := View{Epic: passEpic, Task: task, Run: &store.EvidenceRun{
		ID: RunID(passEpic, task, StageGreen, 1, 0), Ended: passClock(), Spec: item,
	}}
	retry := Decide(view)
	if retry.Kind != ActMove || retry.Next.ProofPos != 1 || retry.Next.Rerun != 1 || retry.Next.NoVerdicts == "" {
		t.Fatalf("no verdict should retry only proof 2: %+v", retry)
	}
	view.Task.Build = retry.Next
	view.Run.ID = RunID(passEpic, task, StageGreen, 1, 1)
	view.Run.Passed, view.Run.Verdict = true, evidence.VerdictHolds
	third := Decide(view)
	if third.Kind != ActMove || third.Next.ProofPos != 2 || third.Next.NoVerdicts != "" || third.Next.Rerun != 0 {
		t.Fatalf("proof 3 inherited proof 2's retries: %+v", third)
	}
	view.Task.Build = third.Next
	view.Run = nil
	if action := Decide(view); action.Kind != ActRepro || action.ID == primaryRepro ||
		action.ID == RunID(passEpic, task, unitRepro, 1, 0) {
		t.Fatalf("proof 3 did not start an independent reproduction: %+v", action)
	}
}

func TestProofsFailingSecondGreenEndsTry(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 1, Evidence: passPlan().Tasks[0].Evidence,
		AdditionalEvidence: []evidence.Item{{Conclusion: "second conclusion"}},
		Build:              store.TaskBuild{Stage: StageGreen, Attempt: 1, Revision: "tip"}}
	view := View{Epic: passEpic, Task: task, Run: &store.EvidenceRun{
		ID: "first", Verdict: evidence.VerdictHolds, Passed: true, Ended: passClock(),
	}}
	next := Decide(view)
	if next.Kind != ActMove || next.Next.Stage != StageGreen || next.Next.ProofPos != 1 {
		t.Fatalf("after proof one: %+v, want second green before review", next)
	}
	view.Task.Build = next.Next
	view.Run = &store.EvidenceRun{ID: "second", Verdict: evidence.VerdictFails, Ended: passClock(),
		JudgeReason: "missing second result"}
	failure := Decide(view)
	if failure.Kind != ActFail || !strings.Contains(failure.Reason, "proof 2") ||
		!strings.Contains(failure.Reason, view.Run.JudgeReason) || unitFailureKind(view, failure) != failureGreen {
		t.Fatalf("second green: %+v, want a signed failure naming proof 2 and the judge's reason", failure)
	}
}

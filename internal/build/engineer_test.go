package build

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestEngineerOwnsCorrection(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 1, Build: store.TaskBuild{Base: "agreed", Attempt: 2}}
	epic := store.ChangeRow{ID: "change", Base: "agreed", StoredBase: "rejected", Phase: "correcting"}
	brief := OrdinaryBrief(epic, task, gates.Gate{}, nil, "wrong punctuation", PreviousAttempt{})
	for _, want := range []string{"responsible Engineer", "step_start", "rejected", "wrong punctuation", "agreed"} {
		if !strings.Contains(brief, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// A different defect can be exposed by the same gate after a correction.
// Preserve the exact failed work. There is no request for a ruling here.
func TestEngineerCorrectsChangedWorkAtTheSameGate(t *testing.T) {
	t.Parallel()
	st := &correctionStore{excStore: excStore{calls: &excCalls{}}}
	runner := &Runner{store: st, now: excNow}
	task := store.ChangeTask{
		Seq:    1,
		Status: taskOpen,
		Build:  store.TaskBuild{Stage: StageVerify, Attempt: 2, Revision: "changed"},
		Rungs: []store.TaskRung{
			{Rung: 1, Outcome: store.RungFailed, Tree: "earlier", Signature: signatureOf(findingFacts("review"))},
		},
	}
	const key = "earlier decision"
	task.Build.Decisions = 1
	task.Build.Decided = remember("", seen{Name: "T1-request-1", Key: key, Remeasure: true})
	view := View{Epic: passEpic, Task: task, ReviewGates: []string{"review"}}
	issue := Action{
		Kind:   ActFail,
		Reason: "a second finding",
		Move:   store.RungMove{MovedBy: store.MovedByFinding, Gate: "review"},
	}
	if !runner.fail(t.Context(), store.ChangeRow{ID: passEpic}, view, issue) || len(st.ends) != 1 {
		t.Fatal("no correction checkpoint")
	}
	end := st.ends[0]
	if end.to.Stage != StageImplement || end.to.Attempt != 3 || end.move.Tree != "changed" || end.park != "" ||
		end.decision != nil {
		t.Fatalf("unnecessary handoff: %+v", end)
	}
	if _, kept := repeatOf(end.to.Decided, key); !kept || end.to.Decisions != 1 || remeasures(end.to.Decided) {
		t.Fatalf("lost previous decision or repeated a sample: %+v", end.to)
	}
	view.Task.Build = end.to
	for _, change := range []func(*View){
		func(v *View) { v.Paused = true },
		func(v *View) { v.Parked = true },
		func(v *View) { v.TaskParked = true },
	} {
		held := view
		change(&held)
		if next := Decide(held); next.Kind != ActNone {
			t.Errorf("correction ran during hold: %+v", next)
		}
	}
}

type correctionStore struct{ excStore }

func (s *correctionStore) CorrectTry(_ context.Context, _ string, _ int64, from, to store.TaskBuild,
	move store.RungMove, _ *store.TaskVersionInput, _ time.Time) error {
	s.ends = append(s.ends, excEnd{from: from, to: to, move: move})
	return nil
}

// An intervention between the review and the first corrective checkout can
// add a turn without changing the assignment or its comparison base.
func TestCorrectionAfterIntervention(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	epic := setup.epic
	epic.Base = setup.base
	task := startTask(setup.base)
	task.Seq, task.Build.Attempt = 1, 2
	epic.Turns = []store.EpicTurn{{Seq: 1, State: "succeeded"}}
	epic.Phase = "correcting"
	epic.StoredBase = looseCommit(t, epic.Repository, setup.base, "retained submission")
	r := startRunner(setup, &startSteps{}, &startEvidence{})
	start, err := r.implementerStart(t.Context(), epic, task, "correction")
	if err != nil {
		t.Fatal(err)
	}
	if got := buildHead(t, start.Workspace); got != epic.StoredBase || start.Revision != setup.base ||
		!strings.Contains(start.Prompt, "retained submission "+epic.StoredBase) {
		t.Errorf("checkout %s, checks against %s, want retained %s against %s",
			got, start.Revision, epic.StoredBase, setup.base)
	}
}

// A successful HEAD check against the agreement alone cannot distinguish
// a correction from handing back exactly the submission the reviewer refused.
func TestCorrectionRequiresWork(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	epic := setup.epic
	epic.Base = setup.base
	task := startTask(setup.base)
	task.Seq, task.Build.Attempt = 1, 2
	epic.Phase = "correcting"
	epic.StoredBase = looseCommit(t, epic.Repository, setup.base, "refused")
	r := startRunner(setup, &startSteps{}, &startEvidence{})
	start, err := r.implementerStart(t.Context(), epic, task, "correction")
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range []bool{false, true} {
		if changed {
			guardCommitFiles(t, start.Workspace, map[string]string{"thing.go": "package thing\n"})
		}
		head := buildHead(t, start.Workspace)
		step := &store.StepRow{ID: start.ID, Workspace: start.Workspace, End: endDone,
			Schema: ImplementerSchema, Revision: start.Revision, LoopRound: 1,
			Checks: []store.StepCheck{{Name: "head", Round: 1, Revision: head, OK: true}}}
		view := View{Task: task, Step: step}
		if err := r.readHandoff(t.Context(), epic, &view); err != nil {
			t.Fatal(err)
		}
		action, refused := completionRefusal(view, step)
		if refused == changed ||
			refused && (action.Kind != ActFail || action.Park == "" || !strings.Contains(action.Reason, head)) {
			t.Errorf(
				"head %s changed=%t refusal=%t action=%s reason=%s",
				head,
				changed,
				refused,
				action.Kind,
				action.Reason,
			)
		}
	}
}

type rerunRecorder struct {
	startStore
	next store.TaskBuild
}

func (s *rerunRecorder) RerunTask(_ context.Context, _ string, _ int64, _, next store.TaskBuild,
	_ store.TaskVersionInput, _ store.TaskDecision, _ time.Time) error {
	s.next = next
	return nil
}

func (s *rerunRecorder) StartTry(_ context.Context, _ string, _ int64, _, next store.TaskBuild,
	_ string, _ *store.TaskVersionInput, _ *store.TaskDecision, _ time.Time) error {
	s.next = next
	return nil
}

func TestCorrectionPreservesComparisonThroughRuling(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	epic := setup.epic
	epic.Base = setup.base
	epic.Phase = "correcting"
	epic.StoredBase = looseCommit(t, epic.Repository, setup.base, "submission")
	task := startTask(setup.base)
	const finding = "Reviewer rejected the extra space before hello."
	task.Seq, task.Build.Attempt, task.Build.RedRun = 1, 2, "redrun"
	task.Build.Failure = finding
	task.Rungs = []store.TaskRung{{
		Rung: 2, MovedBy: store.MovedByFinding, Step: "review", Cause: finding,
	}}
	r := startRunner(setup, &startSteps{}, &startEvidence{})
	r.steps = &passSteps{
		rows: map[string]store.StepRow{"review": {ID: "review", Role: "release-reviewer", End: endDone}},
	}
	start, err := r.implementerStart(t.Context(), epic, task, "correction")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(start.Prompt, finding) != 1 {
		t.Errorf("missing or repeated initial finding: %s", start.Prompt)
	}
	record := &rerunRecorder{}
	r.store = record
	task.Build.Stage = StageOrchestrate
	view := View{Task: task}
	act := Action{Next: task.Build, Decision: &store.TaskDecision{}}
	act.Next.Stage, act.Next.Failure = StageImplement, "Please clarify punctuation."
	check := func(label string, next store.TaskBuild) {
		t.Helper()
		if next.Base != setup.base || next.RedRun != "redrun" || next.Stage != StageImplement {
			t.Errorf("%s lost original comparison: base=%s red=%s stage=%s", label, next.Base, next.RedRun, next.Stage)
		}
		again := task
		again.Build = next
		brief := OrdinaryBrief(epic, again, gates.Gate{}, nil, next.Failure, PreviousAttempt{})
		if strings.Count(brief, finding) != 1 || !strings.Contains(brief, next.Failure) {
			t.Errorf("%s needs the retained reviewer finding alongside %q", label, next.Failure)
		}
	}
	if !r.decide(t.Context(), epic, view, act) {
		t.Fatal("could not resume after needs_context")
	}
	check("rerun", record.next)
	task.Rungs[0].Outcome = store.RungFailed
	act.Next = store.ClimbedBuild(task.Build, 3, "timeout on previous try")
	if !r.nextTry(t.Context(), epic, view, act) {
		t.Fatal("could not retry after park")
	}
	check("retry", record.next)
	task.Rungs = append(
		task.Rungs,
		store.TaskRung{Rung: 3, MovedBy: store.MovedByFinding, Gate: "quality", Cause: "gate finding"},
	)
	check("capture", store.ClimbedBuild(task.Build, 4, "failed a new capture"))
	if got := buildHead(t, start.Workspace); got != epic.StoredBase {
		t.Errorf("retained work changed to %s", got)
	}
}

func TestReopenedCommissionKeepsMeasurement(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	epic := setup.epic
	epic.Base = setup.base
	epic.StoredBase = looseCommit(t, epic.Repository, setup.base, "submission")
	task := startTask(setup.base)
	task.Seq, task.Generation, task.Build.Attempt, task.Build.RedRun = 1, 1, 1, "measurement-before"
	task.Build.Failure = "Restore punctuation."
	task.Rungs = []store.TaskRung{{Rung: 1, MovedBy: store.MovedBySendBack, Cause: task.Build.Failure}}
	r := startRunner(setup, &startSteps{}, &startEvidence{})
	start, err := r.implementerStart(t.Context(), epic, task, "correction")
	if err != nil {
		t.Fatal(err)
	}
	if got := buildHead(t, start.Workspace); got != epic.StoredBase || start.Revision != setup.base {
		t.Errorf("checkout %s, checks on %s, want %s and %s", got, start.Revision, epic.StoredBase, setup.base)
	}
	next := onBase(task, task.Build, epic.StoredBase)
	if next.Base != setup.base || next.RedRun != task.Build.RedRun {
		t.Errorf("rerun lost original comparison: %+v", next)
	}
	epic.Candidate = looseCommit(t, epic.Repository, epic.StoredBase, "another candidate")
	next, _, ok := r.carry(t.Context(), epic, View{Task: task}, store.ClimbedBuild(task.Build, 2, "retry"))
	if got := buildHead(t, start.Workspace); got != epic.StoredBase {
		t.Errorf("a retry switched to the unrelated candidate %s", got)
	}
	if !ok || next.Base != setup.base || next.RedRun != task.Build.RedRun {
		t.Errorf("retry lost original comparison: %+v", next)
	}
	task.Rungs[0].Step, task.Rungs[0].Assertion = "review", "Untranslated greeting."
	if step := failureStep(task, task.Build.Failure); step != "" {
		t.Errorf("planner's reason attributed to %s", step)
	}
}

func TestLeftOutCommissionDescribesTheIntegratedTip(t *testing.T) {
	t.Parallel()
	task := startTask("upstream")
	task.Seq, task.Generation = 1, 1
	epic := store.ChangeRow{Base: "upstream", StoredBase: "merged-tip"}
	brief := strings.Join(assignmentLines(epic, task, "Merge conflict"), "\n")
	if !strings.Contains(brief, epic.StoredBase) || strings.Contains(brief, "retained submission") {
		t.Errorf("a left-out contribution was never integrated: %s", brief)
	}
}

type movedCommissionStore struct {
	startStore
	runs []store.NodeRun
}

func (s movedCommissionStore) NodeRuns(context.Context, string) ([]store.NodeRun, error) {
	return s.runs, nil
}

// A take_main that passes after reopening must not add upstream edits
// to a correction checked against the older comparison base.
func TestReopenedCommissionAcrossTakeMain(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	epic := setup.epic
	refused := looseCommit(t, epic.Repository, setup.base, "submission")
	epic.Base = looseCommit(t, epic.Repository, setup.base, "new upstream")
	epic.StoredBase = looseCommit(t, epic.Repository, refused, "merged upstream")
	task := startTask(setup.base)
	task.Seq, task.Generation = 1, 1
	result := fmt.Sprintf(`{"previousOrigin":%q,"base":%q,"origin":%q,"merge":%q}`,
		setup.base, refused, epic.Base, epic.StoredBase)
	take := store.NodeRun{Kind: store.TakeMainKind, State: store.NodeEnded, Outcome: "passed", Result: result}
	r := startRunner(setup, &startSteps{}, &startEvidence{})
	failed := take
	failed.Outcome = "failed"
	failed.Result = strings.Replace(result, refused, epic.StoredBase, 1)
	r.store = movedCommissionStore{runs: []store.NodeRun{failed}}
	if head, missing := r.commissionHead(t.Context(), epic, task); missing == nil || head != "" {
		t.Errorf("trusted an unconfirmed comparison pair: %s, %v", head, missing)
	}
	r.store = movedCommissionStore{runs: []store.NodeRun{failed, take}}
	start, err := r.implementerStart(t.Context(), epic, task, "first-start")
	if err != nil {
		t.Fatal(err)
	}
	if got := buildHead(t, start.Workspace); got != refused || start.Revision != setup.base ||
		!strings.Contains(start.Prompt, refused) {
		t.Errorf("checkout %s for %s, want %s for %s", got, start.Revision, refused, setup.base)
	}
	restarted := startRunner(setup, &startSteps{}, &startEvidence{})
	restarted.store = r.store
	view := View{Task: task, Step: &store.StepRow{ID: start.ID, Workspace: start.Workspace, End: endDone}}
	if err := restarted.readHandoff(t.Context(), epic, &view); err != nil || view.returnedHead != refused {
		t.Errorf("unchanged-submission check used %s, want %s: %v", view.returnedHead, refused, err)
	}
}

// after_tasks deliberately changes the checkout. Sibling work must not
// appear in this writer's ownership diff or reuse the old baseline.
func TestCommissionResumingOnSibling(t *testing.T) {
	t.Parallel()
	task := startTask("before")
	task.Seq, task.Generation = 1, 1
	task.Build.After, task.Build.Held = "2", HeldWaiting
	task.Build.RedRun = "old-comparison"
	act := resumeWait(View{Task: task, NewBase: "with-sibling"}, task.Build)
	if act.Next.Base != act.Revision || act.Next.RedRun != "" || act.Next.Stage != StageRed {
		t.Errorf("the comparison did not follow the explicit move: %+v", act.Next)
	}
	task.Build = act.Next
	epic := store.ChangeRow{Base: "origin", StoredBase: "later-tip", Phase: "correcting"}
	if got := workHead(epic, task); got != act.Revision {
		t.Errorf("resumed on %s, want %s", got, act.Revision)
	}
}

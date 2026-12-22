package build

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// unchangedHandoff ends task 1's current implementer step done at its worktree's HEAD and runs the pass that reads it.
// A gated row passed the task's command gate. The other had none run.
func unchangedHandoff(f *passFixture, gated bool) string {
	f.t.Helper()
	id := f.task().Build.Step
	dir := ImplementWorktree(f.stateDir, passEpic, f.task())
	head := buildHead(f.t, dir)
	row := store.StepRow{
		ID: id, Schema: ImplementerSchema, End: endDone, Status: statusDone, Workspace: dir, Revision: f.base,
		LoopRound: 1, Result: `{"status":"done"}`, Gate: []string{"scripts/check"},
		Checks: []store.StepCheck{{Name: "head", Round: 1, OK: true, Revision: head}},
	}
	if gated {
		row.Checks = append(row.Checks, store.StepCheck{Name: gateCheck, Round: 1, OK: true})
	}
	f.steps.rows[id] = row
	f.pass()
	return head
}

// unchangedFixture has a first try whose capture failed at its commit, with the engineer started on the correction. With
// extra, the engineer returned blocked and an orchestrator's rerun that gave extra started it again on the same try. It
// returns the failed receipt.
func unchangedFixture(t *testing.T, extra map[string]any) (*passFixture, string) {
	t.Helper()
	f := newImplementerFixture(t)
	dir := ImplementWorktree(f.stateDir, passEpic, f.task())
	guardCommitFiles(t, dir, map[string]string{"thing.go": "package thing\n"})
	unchangedHandoff(f, true)
	failed := f.lastCheck()
	if f.task().Build.Stage != StageGreen || failed.Revision != buildHead(t, dir) {
		t.Fatalf("first handoff has no capture: %+v", f.task().Build)
	}
	f.finishCheck(failed.ID, store.NodeCheckEnd{Exit: 1, Stdout: testOutput("TestLedgerBalances", "0.03")})
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	f.pass()
	if extra != nil {
		id := f.task().Build.Step
		f.steps.rows[id] = store.StepRow{
			ID:        id,
			Schema:    ImplementerSchema,
			End:       endReturned,
			Status:    statusBlocked,
			Workspace: dir,
			Revision:  f.base,
			Result:    `{"status":"blocked","reason":"the capture looks flaky"}`,
		}
		unchangedDecide(f, extra)
	}
	if build := f.task().Build; build.Stage != StageImplement || build.Attempt != 2 || build.Step == "" {
		t.Fatalf("no second try: %+v", build)
	}
	return f, failed.ID
}

func unchangedDecide(f *passFixture, extra map[string]any) {
	f.t.Helper()
	f.pass()
	ret := map[string]any{"decision": "rerun", "writer": writerImplementer, "reason": "the spec stands"}
	maps.Copy(ret, extra)
	f.endOrchestrator(repeatTurnOf(f), orchReturn(f.t, ret))
	f.pass()
}

// The capture already failed at this commit. A new try that returns it unchanged keeps that receipt as its failure,
// whether or not its gate ran, and the planner decides the repeat.
func TestUnchangedHandoffKeepsTheFailedReceipt(t *testing.T) {
	t.Parallel()
	for name, gated := range map[string]bool{"gate not repeated": false, "gate already ran": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, failed := unchangedFixture(t, nil)
			ran := len(f.checks.runs)
			unchangedHandoff(f, gated)
			f.pass()
			if len(f.checks.runs) != ran {
				t.Errorf("captured the same commit again: %+v", f.lastCheck())
			}
			parked := repeatParkedFor(f, 2)
			if !strings.Contains(parked, "the failure repeats try 1") {
				t.Errorf("park reason %q does not name the repeated try", parked)
			}
			task := f.task()
			i := slices.IndexFunc(task.Rungs, func(rung store.TaskRung) bool { return rung.Rung == 2 })
			if i < 0 || task.Rungs[i].Outcome != store.RungFailed ||
				!strings.Contains(task.Build.Failure, "(check "+failed+")") ||
				!strings.Contains(task.Build.Failure, "TestLedgerBalances") {
				t.Errorf("lost the retained failure: %+v", task)
			}
			if task.Status != taskOpen || task.Build.Revision != "" || task.Build.Stage != StageOrchestrate {
				t.Errorf("advanced an unmeasured handoff: %+v", task.Build)
			}
		})
	}
}

func TestChangedHandoffIsMeasured(t *testing.T) {
	t.Parallel()
	f, _ := unchangedFixture(t, nil)
	ran := len(f.checks.runs)
	guardCommitFiles(t, ImplementWorktree(f.stateDir, passEpic, f.task()),
		map[string]string{"thing.go": "package thing\n\nconst Held = true\n"})
	head := unchangedHandoff(f, true)
	if len(f.checks.runs) != ran+1 || f.lastCheck().Revision != head {
		t.Errorf("changed work was not measured: %+v", f.checks.runs)
	}
}

// The orchestrator can ask for another sample of the same commit. The request covers the try it starts, and the
// ordinary capture decides it either way.
func TestRemeasureTakesAnotherSample(t *testing.T) {
	t.Parallel()
	for name, exit := range map[string]int{"passes": 0, "fails again": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, failed := unchangedFixture(t, map[string]any{"remeasure": true})
			ran := len(f.checks.runs)
			head := unchangedHandoff(f, true)
			if len(f.checks.runs) != ran+1 || f.lastCheck().ID == failed {
				t.Fatalf("requested sample was not taken: %+v", f.task().Build)
			}
			f.finishCheck(f.lastCheck().ID,
				store.NodeCheckEnd{Exit: exit, Stdout: testOutput("TestLedgerBalances", "7.41")})
			f.pass()
			if exit == 0 {
				if build := f.task().Build; build.Stage == StageOrchestrate || build.Revision != head {
					t.Errorf("passing sample did not advance: %+v", build)
				}
				return
			}
			repeatParkedFor(f, 2)
			retryBaseline(t, f)
			unchangedDecide(f, nil)
			ran = len(f.checks.runs)
			unchangedHandoff(f, false)
			if len(f.checks.runs) != ran {
				t.Error("one request authorized a second sample")
			}
		})
	}
}

// A park released before the sample is taken still owes it. One released after the try ended owes nothing, and the
// request differs from a plain rerun on the same state.
func TestRemeasureRequestOutlivesAPark(t *testing.T) {
	t.Parallel()
	view := orchView(0, orchDone(plainRerun+`}`))
	plain := Decide(view)
	view.Step = orchDone(plainRerun + `,"remeasure":true}`)
	asked := Decide(view)
	if remeasures(plain.Next.Decided) || !remeasures(asked.Next.Decided) ||
		seenOf(plain.Next.Decided)[0].Key == seenOf(asked.Next.Decided)[0].Key ||
		!strings.Contains(asked.Decision.Text, "another sample") {
		t.Fatalf("lost the distinction: %+v, %+v", plain.Next, asked.Next)
	}
	parked := asked.Next
	parked.Held = HeldParked
	view.Task.Build = parked
	if next := Decide(view).Next; next.Held != "" || !remeasures(next.Decided) || seenOf(next.Decided)[0].Key != "" {
		t.Errorf("released park lost the sample: %+v", next)
	}
	parked.Stage = StageOrchestrate
	view.Task.Build = parked
	if next := Decide(view).Next; next.Held != "" || next.Decided != "" {
		t.Errorf("ended try kept its request: %+v", next)
	}
}

// The step asks before its gate. Only the task's current writer at the failed commit is answered.
func TestUnchangedHandoffAnswersTheCurrentStep(t *testing.T) {
	t.Parallel()
	f, failed := unchangedFixture(t, nil)
	step := f.task().Build.Step
	commit := buildHead(t, ImplementWorktree(f.stateDir, passEpic, f.task()))
	ask := UnchangedHandoff(f.store)
	for _, tc := range []struct{ task, step, commit, want string }{
		{"T1", step, commit, failed},
		{"T1", step, f.base, ""},
		{"T1", "another-step", commit, ""},
		{"T9", step, commit, ""},
		{"", step, commit, ""},
	} {
		if got, err := ask(t.Context(), passEpic, tc.task, tc.step, tc.commit); err != nil || got != tc.want {
			t.Errorf("%+v: got %q, %v", tc, got, err)
		}
	}
}

// Without a gate or a retained failure the handoff has no evidence at all.
func TestUnmeasuredHandoffStillNeedsItsGate(t *testing.T) {
	t.Parallel()
	f, _ := unchangedFixture(t, map[string]any{"remeasure": true})
	ran := len(f.checks.runs)
	unchangedHandoff(f, false)
	f.pass()
	if build := f.task().Build; len(f.checks.runs) != ran ||
		!strings.Contains(build.Failure, "missing passing task gate") {
		t.Errorf("skipped the mandatory gate: %+v", build)
	}
}

func TestRemeasureFollowsOpenTry(t *testing.T) {
	t.Parallel()
	const grant = `{"status":"done","decision":"grant","writer":"implementer","reason":"requested","version":{"files":["b.go"]}}`
	for _, tc := range []struct {
		reply string
		want  ActionKind
	}{
		{grant, ActDecide},
		{plainRerun + "}", ActResumeHeld},
	} {
		view := orchView(1, orchDone(tc.reply))
		view.Task.Build.Decided = remember("", seen{Name: "prior", Key: "prior", Remeasure: true})
		if tc.want == ActResumeHeld {
			view.Returned.End = ""
		}
		ret, ok := parseOrchestratorReturn(view.Step)
		if !ok {
			t.Fatal("invalid decision fixture")
		}
		action := carry(view, ret, Action{})
		if action.Kind != tc.want || !remeasures(action.Next.Decided) {
			t.Errorf("wanted an outstanding sample after %s, got %s %s", tc.want, action.Kind, action.Next.Decided)
		}
	}
}

func TestUnchangedHandoffBeforeStepWrite(t *testing.T) {
	t.Parallel()
	f, failed := unchangedFixture(t, nil)
	row, err := f.store.Epic(t.Context(), passEpic)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := f.store.NodeChecks(t.Context(), passEpic)
	if err != nil {
		t.Fatal(err)
	}
	step := row.Tasks[0].Build.Step
	row.Tasks[0].Build.Step = ""
	ask := UnchangedHandoff(&assessmentStore{row: row, receipts: checks})
	commit := buildHead(t, ImplementWorktree(f.stateDir, passEpic, f.task()))
	if got, err := ask(t.Context(), passEpic, "T1", step, commit); err != nil || got != failed {
		t.Fatalf("before step write: got receipt %q, %v, want %q", got, err, failed)
	}
	if got, err := ask(t.Context(), passEpic, "T1", "previous", commit); err != nil || got != "" {
		t.Fatalf("answered a stale step with %q, %v", got, err)
	}
}

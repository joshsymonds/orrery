package build

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// redCheckItem is the evidence item the red checks rerun task 1 with: a conclusion the planner's item does not hold.
func redCheckItem() evidence.Item {
	return evidence.Item{
		Capture: []string{"scripts/check"}, Limit: 60, Conclusion: "thing.go:3 holds the field", Judge: "the judge",
		Kind: evidence.KindCapture,
	}
}

// carryRerun carries out the rerun of task 1 that the orchestrator returned as ret, with execute, so the decision is
// stored and no red run starts.
func (f *passFixture) carryRerun(ret string) {
	f.t.Helper()
	view := requestView(f, ret)
	if !f.runner.execute(f.ctx, f.epic(), view, Decide(view)) {
		f.t.Fatal("execute changed nothing, want the rerun carried out")
	}
}

// redCheckRerun is the orchestrator's rerun that changes task 1's evidence to redCheckItem.
func redCheckRerun(t *testing.T) string {
	t.Helper()
	return orchReturn(t, map[string]any{
		"decision": "rerun", "reason": "the evidence names the wrong capture", "version": versionWith(map[string]any{
			"changed": []string{"evidence"}, "evidence": redCheckItem(),
		}),
	})
}

// TestTaskVersionEvidenceChangeRunsRedAtTheTaskBase: a carried rerun that changes the evidence stores version 2
// checking and moves the build to red, keeping its attempt. The next pass starts the red run at the task's base under
// the derived id of its attempt and rerun.
func TestTaskVersionEvidenceChangeRunsRedAtTheTaskBase(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))

	task := f.task()
	if task.Build.Stage != StageRed || task.Build.Attempt != 1 || task.Build.Rerun != 1 {
		t.Fatalf("build stage %q attempt %d rerun %d, want red at attempt 1 and rerun 1",
			task.Build.Stage, task.Build.Attempt, task.Build.Rerun)
	}
	if version, ok := task.Checking(); !ok || version.Version != 2 {
		t.Fatalf("Checking() = %+v, %t, want version 2 checking", version, ok)
	}

	f.pass()
	if got := f.lastCheck(); got.ID != f.checkID(StageRed, 1, 1) || got.Revision != task.Build.Base {
		t.Errorf("last capture = %+v, want rerun at task base", got)
	}
}

// TestTaskVersionEvidenceChangeAppliedWhenRedDoesNotHold: a red run whose conclusion does not hold at the base applies
// the checking version. The task reads the version's evidence at version 2, and the build is at implement with that run
// as its red run.
func TestTaskVersionEvidenceChangeAppliedWhenRedDoesNotHold(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))
	red := f.recordCheck(f.task(), store.NodeCheckEnd{Exit: 1})

	f.pass()
	task := f.task()
	if task.Version != 2 || task.Evidence.Conclusion != redCheckItem().Conclusion {
		t.Errorf("task at version %d with evidence %q, want version 2 with the version's evidence", task.Version,
			task.Evidence.Conclusion)
	}
	if task.Build.Stage != StageImplement || store.OrdinaryBaseline(f.receipts(), task)[0].ID != red {
		t.Errorf(
			"build stage %q red run %q, want implement with red run %s",
			task.Build.Stage,
			store.OrdinaryBaseline(f.receipts(), task)[0].ID,
			red,
		)
	}
	if len(task.Versions) != 1 || task.Versions[0].State != store.VersionApplied || task.Versions[0].RedRun != red {
		t.Errorf("Versions = %+v, want version 2 applied with red run %s", task.Versions, red)
	}
	if task.Status != taskOpen {
		t.Errorf("task status %q, want open", task.Status)
	}
}

func TestTaskVersionEvidenceChangeReassessesPassingBaseline(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))
	red := f.recordCheck(f.task(), store.NodeCheckEnd{})
	f.pass()
	task := f.task()
	if version, ok := task.Checking(); !ok || version.Version != 2 || task.Build.Held != HeldParked ||
		!strings.Contains(task.Park.Reason, red) || !strings.Contains(task.Park.Reason, "passed at the base") {
		t.Fatalf("passing baseline must reach the planner before applying version 2: %+v", task)
	}
	scopedClearPark(t, f, 1)
	f.pass()
	fresh := f.lastCheck()
	if fresh.ID == red {
		t.Fatal("reused the passing baseline")
	}
	f.finishCheck(fresh.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	task = f.task()
	if task.Version != 2 || task.Evidence.Conclusion != redCheckItem().Conclusion ||
		task.Versions[0].State != store.VersionApplied || task.Versions[0].RedRun != fresh.ID ||
		task.Build.Stage != StageImplement || task.Status != taskOpen || !strings.Contains(f.lastStart().Prompt, fresh.ID) {
		t.Fatalf("checking version did not apply after fresh red: %+v", task)
	}
}

// TestTaskVersionGrantMayNotChangeTheEvidence: the orchestrator check refuses a grant whose version names evidence,
// with the one line that says a grant may not change it.
func TestTaskVersionGrantMayNotChangeTheEvidence(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 1, Files: []string{"a.go"}, Status: taskOpen}
	check := OrchestratorCheck(task, []Peer{{Task: task}}, recoveryRoles())
	ret := orchReturn(t, map[string]any{
		"decision": "grant", "version": versionWith(map[string]any{
			"changed": []string{"files", "evidence"}, "files": []string{"b.go"}, "evidence": redCheckItem(),
		}),
	})
	want := []string{"version.evidence: not changed on a grant"}
	if got := check(t.Context(), json.RawMessage(ret)); !slices.Equal(got, want) {
		t.Errorf("check = %q, want %q", got, want)
	}
}

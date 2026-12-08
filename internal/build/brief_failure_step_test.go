package build

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// gateTailFailingEnd is the end of the gate output of gateTailReason: the failing test, its message and its package.
const gateTailFailingEnd = "--- FAIL: TestThingHolds (0.00s)\n    thing_test.go:9: got 2, want 3\n" +
	"FAIL\texample.test/thing\t0.01s"

// gateTailReason returns the reason of an implementer step whose gate failed, as the step loop ends it: the gate check,
// its exit and the gate's stdout tail, which lists 300 passing packages before the failing test at its end, far more
// than the 1 KiB a climb cause keeps.
func gateTailReason() string {
	var reason strings.Builder
	reason.WriteString("gate: gate exited 1; stdout tail: ok  \texample.test/p000\t0.10s")
	for n := 1; n <= 300; n++ {
		fmt.Fprintf(&reason, "\nok  \texample.test/p%03d\t0.10s", n)
	}
	reason.WriteString("\n" + gateTailFailingEnd)
	return reason.String()
}

// TestClimbOffALongGateFailureBriefsItsEndAndItsStep: an implementer that ends checks_failed on a gate whose output is
// far longer than a climb cause climbs the task, and the cause keeps the end of the output, where the failing test is.
// The rung it climbs to names the step, and the next implementer's brief carries the failure with that end and names
// the step and the commands that read its checks whole. The cut used to keep the first 1 KiB, passing packages only.
func TestClimbOffALongGateFailureBriefsItsEndAndItsStep(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	failed := passStep(StageImplement, 1, 0)
	f.steps.rows[failed] = store.StepRow{
		ID: failed, End: endChecksFailed, Reason: gateTailReason(), Workspace: f.steps.rows[failed].Workspace,
	}
	f.pass()
	ladderNextTry(f, writerImplementer)

	task := f.task()
	next := passStep(StageImplement, 2, 0)
	if task.Build.Attempt != 2 || task.Build.Step != next {
		t.Fatalf("build = %+v, want the implementer of attempt 2 started as %s", task.Build, next)
	}
	failure := task.Build.Failure
	if len(failure) > store.TurnReasonMax {
		t.Errorf("failure is %d bytes, want at most %d", len(failure), store.TurnReasonMax)
	}
	if !strings.HasPrefix(failure, "checks_failed: gate: gate exited 1; stdout tail: ") {
		t.Errorf("failure does not keep its first line, which names the check:\n%s", failure)
	}
	if !strings.HasSuffix(failure, gateTailFailingEnd) {
		t.Errorf("failure does not keep the failing test at the end of the gate output:\n%s", failure)
	}
	var named bool
	for _, rung := range task.Rungs {
		named = named || rung.Rung == 2 && rung.Cause == failure && rung.Step == failed
	}
	if !named {
		t.Errorf("rungs = %+v, want rung 2 moved by the failure from step %s", task.Rungs, failed)
	}

	brief := f.lastStart().Prompt
	if !strings.Contains(brief, "From your previous try on this task: "+failure+"\n") {
		t.Errorf("brief does not carry the failure with its end:\n%s", brief)
	}
	for _, want := range []string{
		"That failure came from step " + failed + ", whose checks keep its whole output",
		"step_status with {\"id\":\"" + failed + "\"} lists them",
		"step_check with {\"id\":\"" + failed + "\",\"check\":\"<check>\"} reads one",
		"its before argument pages back",
		"its match argument keeps only the lines that hold its text",
		"`orrery tool step_status` or `orrery tool step_check` with that JSON on stdin",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief does not say %q:\n%s", want, brief)
		}
	}
}

// TestBriefNamesNoStepForAFailureNoClimbStored: a failure that is not the cause of the rung the task is on, such as a
// send_back's reason or a grant's note, names no step.
func TestBriefNamesNoStepForAFailureNoClimbStored(t *testing.T) {
	t.Parallel()
	task := briefTask()
	task.Build.Attempt = 2
	task.Rungs = []store.TaskRung{
		{Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Cause: "other", Step: "s1"},
	}
	got := Brief(briefEpic(), task, briefGate(), store.EvidenceRun{}, nil, nil, "the planner's reason")
	if !strings.Contains(got, "From your previous try on this task: the planner's reason\n") {
		t.Errorf("brief does not carry the failure:\n%s", got)
	}
	if strings.Contains(got, "That failure came from step") {
		t.Errorf("brief names a step for a failure no climb stored:\n%s", got)
	}
}

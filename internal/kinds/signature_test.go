package kinds

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestGateSignatureNamesHowTheGateEndedAndWhatFailed: a gate's signature names the gate and how it ended, not run,
// timed out or its exit, and then the tests, packages and files its output's failure lines name, sorted and each once.
// Timings, failure messages and other lines are no part of it, so two runs that fail the same tests compare equal and a
// run that fails another test does not.
func TestGateSignatureNamesHowTheGateEndedAndWhatFailed(t *testing.T) {
	t.Parallel()
	output := func(test string, seconds string) string {
		return strings.Join([]string{
			"=== RUN   " + test,
			"    --- FAIL: " + test + " (" + seconds + "s)",
			"        x_test.go:12: got 3, want 4 at 0x" + seconds,
			"FAIL\tgithub.com/x/pkg\t" + seconds + "s",
			"pkg/a.go:3:7: undefined: y",
			"ok  \tgithub.com/x/other\t0.1s",
		}, "\n")
	}
	cases := []struct {
		name  string
		check store.NodeCheck
		want  string
	}{
		{"not run", store.NodeCheck{NotRun: "no box"}, "gate lint not run"},
		{"timed out", store.NodeCheck{TimedOut: true, Exit: -1}, "gate lint timed out"},
		{"an exit with no failure line", store.NodeCheck{Exit: 2, Stderr: "something broke"}, "gate lint exit 2"},
		{
			"an exit with failure lines",
			store.NodeCheck{Exit: 1, Stdout: output("TestA", "1.23")},
			"gate lint exit 1 [TestA, github.com/x/pkg, pkg/a.go]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := gateSignature(failedGate{name: "lint", check: tc.check}); got != tc.want {
				t.Errorf("gateSignature = %q, want %q", got, tc.want)
			}
		})
	}
	first := gateSignature(failedGate{name: "lint", check: store.NodeCheck{Exit: 1, Stdout: output("TestA", "1.23")}})
	again := gateSignature(failedGate{name: "lint", check: store.NodeCheck{Exit: 1, Stdout: output("TestA", "9.87")}})
	other := gateSignature(failedGate{name: "lint", check: store.NodeCheck{Exit: 1, Stdout: output("TestB", "1.23")}})
	if first != again || first == other {
		t.Errorf("signatures %q, %q and %q: want the first two equal and the third, another test, apart", first, again,
			other)
	}
}

// TestGapSignatureHasNoFreeText: each gap key gives a signature with none of its reason's text: a reviewer's costly
// gap gives its step's end, a reviewer's own gap verdict `verdict gap`, verify and closure gaps their finding and
// result, an open finding its id, a task gap the task and how its last rung was moved, and no review its own.
func TestGapSignatureHasNoFreeText(t *testing.T) {
	t.Parallel()
	rows := Rows{
		Review: store.Review{Verdicts: []store.ReviewVerdict{
			{Reviewer: "security", Step: "s1", Verdict: "gap", Reason: "reviewer 1 ended: failed: exit 2 at 3.1s"},
			{Reviewer: "tests", Step: "s2", Verdict: "gap", Reason: "the tests pin the output"},
		}},
		Steps: []store.StepRow{
			{ID: "s1", End: "checks_failed", Checks: []store.StepCheck{{Round: 1, Name: "return", Detail: "x"}}},
			{ID: "s2", End: "done"},
		},
		Epic: store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 4, Status: "gap", Rungs: []store.TaskRung{
			{Rung: 1}, {Rung: 6, MovedBy: "unit", Gate: "just check", Cause: "boom at 12:00"},
		}}}},
	}
	for key, want := range map[string]string{
		"reviewer:security": "end checks_failed:return",
		"reviewer:tests":    "verdict gap",
		"verify:F1":         "verify F1 undetermined",
		"closure:F1:2":      "closure F1 undetermined",
		"open:F2":           "open F2",
		"task:T4":           "task T4 moved_by unit gate just check",
		"review":            "no review",
		"reviewer:missing":  "",
	} {
		if got := GapSignature(key, rows); got != want {
			t.Errorf("GapSignature(%q) = %q, want %q", key, got, want)
		}
	}
}

// TestRoundsStalledWakesThePlannerWithTheRoundHistory: rounds that end on a round repeating an earlier one, or on two
// rounds in a row lost at a restart, give the planner a cause naming the task, the run, why and each costly round's
// signature; rounds that end on a clash, or that go on, as after a single restart, give none.
func TestRoundsStalledWakesThePlannerWithTheRoundHistory(t *testing.T) {
	t.Parallel()
	run := batchNode("cand-1", conflictLeftOut(), true).Run
	failed := func(round int64, signature string) store.IntegrateRound {
		return signedRound(recordedRound(round, RoundMerged, "m", outcomeFailed, "text"), signature)
	}
	stalled := Rows{Rounds: []store.IntegrateRound{
		failed(1, "gate lint exit 1 [TestA]"), failed(2, "gate lint exit 1 [TestB]"),
		failed(3, "gate lint exit 1 [TestA]"),
	}}
	got := RoundsStalled(stalled, run, 2)
	want := "T2's task integrator rounds in " + run.Path + " made no progress, the last ending as an earlier one " +
		"did: round 1: gate lint exit 1 [TestA]; round 2: gate lint exit 1 [TestB]; round 3: gate lint exit 1 [TestA]."
	if !strings.HasPrefix(got, want) {
		t.Errorf("RoundsStalled = %q, want it to start %q", got, want)
	}
	restart := func(round int64) store.IntegrateRound {
		return signedRound(endedRound(round, "the task integrator ended engine_restarted"), RoundRestarted)
	}
	lost := Rows{Rounds: []store.IntegrateRound{failed(1, "gate lint exit 1 [TestA]"), restart(2), restart(3)}}
	wantLost := "T2's task integrator rounds in " + run.Path + " made no progress, rounds 2 and 3 were lost at a " +
		"restart in a row, with nothing between them: round 1: gate lint exit 1 [TestA]; round 2: end " +
		"engine_restarted; round 3: end engine_restarted."
	if got := RoundsStalled(lost, run, 2); !strings.HasPrefix(got, wantLost) {
		t.Errorf("RoundsStalled after two restarts = %q, want it to start %q", got, wantLost)
	}
	if got := TaskEnding(lost, run, 2); got != "task integrator round 3 was lost at a restart, as round 2 was, "+
		"with nothing between them" {
		t.Errorf("TaskEnding after two restarts = %q", got)
	}
	for name, rows := range map[string]Rows{
		"a clash":   {Rounds: []store.IntegrateRound{recordedRound(1, RoundClash, "", "", "")}},
		"rounds on": {Rounds: []store.IntegrateRound{failed(1, "gate lint exit 1 [TestA]")}},
		"no rounds": {},
	} {
		if got := RoundsStalled(rows, run, 2); got != "" {
			t.Errorf("%s: RoundsStalled = %q, want none", name, got)
		}
	}
}

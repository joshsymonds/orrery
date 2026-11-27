package store

import (
	"strings"
	"testing"
)

// noSlotStderr and noSlotAgain are the stderr of two runs of one exit-75 failure, a gate that found no slot, as two
// runs print it: their load figures, timings, box and request ids differ. boxGoneStderr is the stderr of another one, a
// box that went away mid-run.
const (
	noSlotStderr = "gate-remote: load 3.12 2.80 2.11 nproc 64\n" +
		"gate-remote: no slot on i-0abc1234 after 12s (request 0f8e2c1a-77b4-4c2e-9a51-3d1e0b6f9a10)\n"
	noSlotAgain = "gate-remote: load 41.07 39.90 30.00 nproc 64\n" +
		"gate-remote: no slot on i-0fed9876 after 1m2.5s (request 9a0b1c2d-3e4f-4a5b-8c6d-7e8f9a0b1c2d)\n"
	boxGoneStderr = "gate-remote: load 2.00 2.00 2.00 nproc 64\n" +
		"gate-remote: box i-0abc1234 went away after the command started (0.03s)\n"
)

// TestEnvironmentRepeated: two checks repeat each other only when both exited EnvironmentExit without timing out, at
// the same revision, with stderr that reads the same once its numbers and ids are taken out; any other change is
// progress.
func TestEnvironmentRepeated(t *testing.T) {
	t.Parallel()
	exited := NodeCheck{State: NodeEnded, Revision: "rev-1", Exit: EnvironmentExit, Stderr: noSlotStderr}
	cases := []struct {
		name    string
		earlier func(NodeCheck) NodeCheck
		want    bool
	}{
		{"the same exit, revision and stderr repeats", func(c NodeCheck) NodeCheck { return c }, true},
		{
			"the same failure with other timings, loads and ids repeats",
			func(c NodeCheck) NodeCheck { c.Stderr = noSlotAgain; return c }, true,
		},
		{"another failure is progress", func(c NodeCheck) NodeCheck { c.Stderr = boxGoneStderr; return c }, false},
		{"another revision is progress", func(c NodeCheck) NodeCheck { c.Revision = "rev-2"; return c }, false},
		{"an earlier run that exited 1 is not repeated", func(c NodeCheck) NodeCheck { c.Exit = 1; return c }, false},
		{"an earlier run that timed out is not repeated",
			func(c NodeCheck) NodeCheck { c.TimedOut = true; return c }, false},
		{"an earlier run lost at a restart is not repeated",
			func(c NodeCheck) NodeCheck { c.NotRun = LostAtRestart; return c }, false},
		{"an earlier run still running is not repeated",
			func(c NodeCheck) NodeCheck { c.State = NodeRunning; return c }, false},
	}
	for _, tc := range cases {
		if got := EnvironmentRepeated(exited, tc.earlier(exited)); got != tc.want {
			t.Errorf("%s: EnvironmentRepeated = %v, want %v", tc.name, got, tc.want)
		}
	}
	long, longer := exited, exited
	long.Stderr = strings.Repeat("ok  \tpkg/a\n", 40) + strings.Repeat("compiling\n", 6) + noSlotStderr
	longer.Stderr = strings.Repeat("FAIL\tpkg/b\n", 3) + strings.Repeat("compiling\n", 6) + noSlotAgain
	if !EnvironmentRepeated(long, longer) {
		t.Errorf("EnvironmentRepeated = false for two stderrs whose newest lines are the same, want true")
	}
}

// TestEnvironmentRepeatedRun: two evidence runs repeat each other only when both exited EnvironmentExit without timing
// out, at the same revision, with reasons that hold stderr reading the same once its numbers and ids are taken out, and
// the earlier one has ended.
func TestEnvironmentRepeatedRun(t *testing.T) {
	t.Parallel()
	exited := EvidenceRun{
		State: runEnded, Revision: "rev-1", Exit: EnvironmentExit, NotCaptured: EnvironmentNotCaptured(noSlotStderr),
	}
	cases := []struct {
		name    string
		earlier func(EvidenceRun) EvidenceRun
		want    bool
	}{
		{"the same exit, revision and stderr repeats", func(r EvidenceRun) EvidenceRun { return r }, true},
		{
			"the same failure with other timings, loads and ids repeats",
			func(r EvidenceRun) EvidenceRun { r.NotCaptured = EnvironmentNotCaptured(noSlotAgain); return r }, true,
		},
		{
			"another failure is progress",
			func(r EvidenceRun) EvidenceRun { r.NotCaptured = EnvironmentNotCaptured(boxGoneStderr); return r }, false,
		},
		{"another revision is progress", func(r EvidenceRun) EvidenceRun { r.Revision = "rev-2"; return r }, false},
		{"an earlier run that exited 1 is not repeated",
			func(r EvidenceRun) EvidenceRun { r.Exit = 1; return r }, false},
		{"an earlier run not ended is not repeated",
			func(r EvidenceRun) EvidenceRun { r.State = runJudging; return r }, false},
	}
	for _, tc := range cases {
		if got := EnvironmentRepeatedRun(exited, tc.earlier(exited)); got != tc.want {
			t.Errorf("%s: EnvironmentRepeatedRun = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestEnvironmentNotCaptured: the reason of a capture that exited EnvironmentExit opens with NotCapturedEnvironment and
// quotes the newest lines of its stderr, and is NotCapturedEnvironment alone when it printed none.
func TestEnvironmentNotCaptured(t *testing.T) {
	t.Parallel()
	want := NotCapturedEnvironment + "; its stderr ends:\n" + strings.TrimSpace(noSlotStderr)
	if got := EnvironmentNotCaptured(noSlotStderr); got != want {
		t.Errorf("EnvironmentNotCaptured = %q, want %q", got, want)
	}
	if got := EnvironmentNotCaptured(" \n"); got != NotCapturedEnvironment {
		t.Errorf("EnvironmentNotCaptured of no stderr = %q, want %q", got, NotCapturedEnvironment)
	}
}

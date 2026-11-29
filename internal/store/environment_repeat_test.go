package store

import (
	"strings"
	"testing"
)

// noSlotStderr and noSlotAgain are the stderr of two runs of one exit-75 failure, a remote gate that found no slot, as
// two runs print it: their load figures, timings, boxes, addresses and request ids differ, and so does the width of
// their reason lines. boxGoneStderr is the stderr of another one, a run killed on its box.
const (
	noSlotStderr = "gate-remote: load 3.12 2.80 2.11 nproc 64\n" +
		"gate-remote: waiting 12s for a slot (request 0f8e2c1a-77b4-4c2e-9a51-3d1e0b6f9a10)\n" +
		"gate-remote: wait on orrery@ip-10-0-12-123 (i-0abc1234) after 312s; the run ends without a slot (exit 75)\n"
	noSlotAgain = "gate-remote: load 41.07 39.90 30.00 nproc 64\n" +
		"gate-remote: wait on orrery@ip-172-31-5-9 (i-0fed9876) after 9s; the run ends without a slot (exit 75)\n" +
		"gate-remote: waiting 1m2.5s for a slot (request 9a0b1c2d-3e4f-4a5b-8c6d-7e8f9a0b1c2d)\n"
	boxGoneStderr = "gate-remote: load 2.00 2.00 2.00 nproc 64\n" +
		"gate-remote: the run on orrery@ip-10-0-12-123 ended without recording its exit (it was killed there); " +
		"environment result, not a test failure (exit 75)\n"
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
		t.Errorf("EnvironmentRepeated = false for two stderrs with the same reason line, want true")
	}
}

// TestEnvironmentRepeatedReadsFailureLinesAsASet: with no reason line, two checks repeat each other when the failure
// lines of their key lines and tails are the same set, read without their numbers and addresses, whatever their order
// and however often each came, and a cut tail's first line is not read.
func TestEnvironmentRepeatedReadsFailureLinesAsASet(t *testing.T) {
	t.Parallel()
	dump := func(goroutine, addr, took string) string {
		return "panic: runtime error: invalid memory address or nil pointer dereference\n" +
			"goroutine " + goroutine + " [running]:\nexample.test/pkg.f(" + addr + ")\n" +
			"\t/tmp/go-build" + goroutine + "/pkg/f.go:12 +0x1d\n" +
			"FAIL\texample.test/pkg\t" + took + "\n"
	}
	first := NodeCheck{
		State: NodeEnded, Revision: "rev-1", Exit: EnvironmentExit,
		Stdout:   "FAIL\texample.test/a\t0.10s\nok  \texample.test/b\t3.2s\n" + dump("7", "0xc0001a2b40", "0.031s"),
		KeyLines: []string{"FAIL\texample.test/c\t2.0s"},
	}
	second := first
	second.Stdout = dump("112", "0xc000ff0010", "1.204s") + "FAIL\texample.test/c\t0.4s\nok  \texample.test/b\n" +
		"FAIL\texample.test/a\t9.9s\nFAIL\texample.test/a\t9.9s\n"
	second.KeyLines = nil
	if !EnvironmentRepeated(second, first) {
		t.Errorf("EnvironmentRepeated = false for shuffled output with the same failure lines, want true:\n%q\n%q",
			CheckSign(second), CheckSign(first))
	}
	other := second
	other.Stdout = strings.Replace(second.Stdout, "example.test/a", "example.test/d", 2)
	if EnvironmentRepeated(other, first) {
		t.Errorf("EnvironmentRepeated = true for another failing package, want false")
	}
	cut := first
	cut.Stderr = "FAIL\tsplit-by-the-cut\n" + strings.Repeat("x", NodeOutputMax)
	if CheckSign(cut) != CheckSign(first) {
		t.Errorf("CheckSign read the first line of a cut tail: %q", CheckSign(cut))
	}
}

// TestEnvironmentRepeatedRun: two evidence runs repeat each other only when both exited EnvironmentExit without timing
// out, at the same revision, with reasons that hold stderr reading the same once its numbers and ids are taken out, and
// the earlier one has ended.
func TestEnvironmentRepeatedRun(t *testing.T) {
	t.Parallel()
	exited := EvidenceRun{
		State:       runEnded,
		Revision:    "rev-1",
		Exit:        EnvironmentExit,
		NotCaptured: EnvironmentNotCaptured("", noSlotStderr),
	}
	cases := []struct {
		name    string
		earlier func(EvidenceRun) EvidenceRun
		want    bool
	}{
		{"the same exit, revision and stderr repeats", func(r EvidenceRun) EvidenceRun { return r }, true},
		{
			"the same failure with other timings, loads and ids repeats",
			func(r EvidenceRun) EvidenceRun { r.NotCaptured = EnvironmentNotCaptured("", noSlotAgain); return r }, true,
		},
		{
			"another failure is progress",
			func(r EvidenceRun) EvidenceRun { r.NotCaptured = EnvironmentNotCaptured("", boxGoneStderr); return r },
			false,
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
// carries the signature of what said how it failed and then quotes the newest lines of its stderr, and is
// NotCapturedEnvironment alone when it printed none.
func TestEnvironmentNotCaptured(t *testing.T) {
	t.Parallel()
	want := NotCapturedEnvironment + environmentSignMark + "\n" +
		"gate-remote: wait on # (#) after #; the run ends without a slot (exit #)" +
		environmentTailMark + "\n" + strings.TrimSpace(noSlotStderr)
	if got := EnvironmentNotCaptured("", noSlotStderr); got != want {
		t.Errorf("EnvironmentNotCaptured = %q, want %q", got, want)
	}
	if got := EnvironmentNotCaptured("", " \n"); got != NotCapturedEnvironment {
		t.Errorf("EnvironmentNotCaptured of no stderr = %q, want %q", got, NotCapturedEnvironment)
	}
}

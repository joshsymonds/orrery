package releasestep

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// The commands a command step's tests run: a check, whose exit says whether the postcondition holds, and a run, which
// brings it about.
const (
	checkCmd = "check-it"
	runCmd   = "fix-it"
)

// commandParams are the parameters of a well-formed command step: a check and a run, each with CandidateSlot where the
// commit goes.
func commandParams() Params {
	return Params{Check: []string{checkCmd, CandidateSlot}, Run: []string{runCmd, CandidateSlot}}
}

// exitStatus returns the error a command that exits with status returns, as os/exec gives it: an *exec.ExitError from a
// real process that exits with status. status must not be zero.
func exitStatus(t *testing.T, status int) error {
	t.Helper()
	err := exec.Command("sh", "-c", fmt.Sprintf("exit %d", status)).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != status {
		t.Fatalf("a process that exits %d = %v, want an exit error with that status", status, err)
	}
	return err
}

// scriptCommands makes the fake machine run the step's check command with check, and its run command with run, and
// fails the test on any other command, so a test sees exactly the commands the step ran.
func scriptCommands(t *testing.T, m *fakeMachine, check, run func(stdout, stderr io.Writer) error) {
	t.Helper()
	m.command = func(_ context.Context, _ string, argv []string, stdout, stderr io.Writer) error {
		switch argv[0] {
		case checkCmd:
			return check(stdout, stderr)
		case runCmd:
			return run(stdout, stderr)
		}
		t.Errorf("the step ran %q, which no test expects", argv)
		return errFake
	}
}

// fixable programs the step's commands as a run that fixes what the check reads: the check exits 1 until the run has
// run, and 0 after it.
func fixable(t *testing.T, m *fakeMachine) {
	t.Helper()
	fixed := false
	scriptCommands(t, m, func(stdout, _ io.Writer) error {
		if fixed {
			fmt.Fprintln(stdout, "check passes")
			return nil
		}
		fmt.Fprintln(stdout, "check fails")
		return exitStatus(t, 1)
	}, func(stdout, _ io.Writer) error {
		fixed = true
		fmt.Fprintln(stdout, "run fixes")
		return nil
	})
}

// wantRuns fails the test unless the machine ran exactly the commands want, in order, each in the working directory.
func wantRuns(t *testing.T, w *world, want ...[]string) {
	t.Helper()
	runs := w.machine.runs()
	got := make([][]string, 0, len(runs))
	for _, c := range runs {
		if c.dir != w.repo {
			t.Errorf("command %q ran in %s, want %s", c.argv, c.dir, w.repo)
		}
		got = append(got, c.argv)
	}
	if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
		t.Errorf("commands run = %q, want %q", got, want)
	}
}

// TestCommandStepKindMetByCheckRunsNothing: a check that exits 0 means the postcondition held, so the step says so and
// runs no run.
func TestCommandStepKindMetByCheckRunsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	scriptCommands(t, w.machine, func(stdout, _ io.Writer) error {
		fmt.Fprintln(stdout, "already in place")
		return nil
	}, func(_, _ io.Writer) error {
		t.Error("run ran although the check held")
		return errFake
	})
	res := w.runStep(KindCommand, commandParams(), w.base)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "already in place", "the postcondition held, so run was not run")
	wantRuns(t, w, []string{checkCmd, w.base})
}

// TestCommandStepKindRunsThenChecks: a check that exits non-zero runs the run, then checks again, and the step is met
// when that check exits 0.
func TestCommandStepKindRunsThenChecks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fixable(t, w.machine)
	res := w.runStep(KindCommand, commandParams(), w.base)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "check fails", "run fixes", "check passes", "the postcondition holds")
	wantRuns(t, w, []string{checkCmd, w.base}, []string{runCmd, w.base}, []string{checkCmd, w.base})
}

// TestCommandStepKindRunFailureNamesCommandAndExit: a run that exits non-zero fails the step with a line that names its
// argv and exit, after its own output, and the check is not run again.
func TestCommandStepKindRunFailureNamesCommandAndExit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	scriptCommands(t, w.machine, func(stdout, _ io.Writer) error {
		fmt.Fprintln(stdout, "check fails")
		return exitStatus(t, 1)
	}, func(_, stderr io.Writer) error {
		fmt.Fprintln(stderr, "no such unit")
		return exitStatus(t, 3)
	})
	res := w.runStep(KindCommand, commandParams(), w.base)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "run "+runCmd+" "+w.base+" exited 3", "no such unit")
	wantRuns(t, w, []string{checkCmd, w.base}, []string{runCmd, w.base})
}

// TestCommandStepKindCheckStillFailingFails: a check that still exits non-zero after the run fails the step with a line
// that names its argv and exit.
func TestCommandStepKindCheckStillFailingFails(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	scriptCommands(t, w.machine, func(stdout, _ io.Writer) error {
		fmt.Fprintln(stdout, "still broken")
		return exitStatus(t, 2)
	}, func(stdout, _ io.Writer) error {
		fmt.Fprintln(stdout, "ran, changed nothing")
		return nil
	})
	res := w.runStep(KindCommand, commandParams(), w.base)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "check "+checkCmd+" "+w.base+" exited 2 after run")
	wantRuns(t, w, []string{checkCmd, w.base}, []string{runCmd, w.base}, []string{checkCmd, w.base})
}

// TestCommandStepKindCheckThatCannotStartIsAnError: a check that cannot start is an error that stops the step, and run
// does not run, so the postcondition is not judged not held.
func TestCommandStepKindCheckThatCannotStartIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	scriptCommands(t, w.machine, func(_, _ io.Writer) error {
		return errFake
	}, func(_, _ io.Writer) error {
		t.Error("run ran although the check could not start")
		return errFake
	})
	res := w.runStep(KindCommand, commandParams(), w.base)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "cannot run: "+errFake.Error())
	wantRuns(t, w, []string{checkCmd, w.base})
}

// TestCommandStepKindCandidateSlotIsFullID: a short candidate is resolved to its full id, which replaces every
// CandidateSlot in each element of the check and the run.
func TestCommandStepKindCandidateSlotIsFullID(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fixable(t, w.machine)
	params := Params{
		Check: []string{checkCmd, "--commit=" + CandidateSlot},
		Run:   []string{runCmd, CandidateSlot, "--rev=" + CandidateSlot},
	}
	res := w.runStep(KindCommand, params, w.base[:12])
	wantCode(t, res, exitHeld)
	wantRuns(t, w,
		[]string{checkCmd, "--commit=" + w.base},
		[]string{runCmd, w.base, "--rev=" + w.base},
		[]string{checkCmd, "--commit=" + w.base},
	)
}

// TestCommandStepKindProblem: a command step needs a check and a run, with no blank element in either, and an on that
// is empty or the controller, a limit that is not negative, and no other parameter.
func TestCommandStepKindProblem(t *testing.T) {
	t.Parallel()
	with := func(change func(*Params)) Params {
		params := commandParams()
		change(&params)
		return params
	}
	cases := []struct {
		name   string
		params Params
		field  string
		reason string
	}{
		{"missing run", Params{Check: []string{checkCmd}}, ParamRun, "missing"},
		{"missing check", Params{Run: []string{runCmd}}, ParamCheck, "missing"},
		{"blank check element", with(func(p *Params) { p.Check = []string{checkCmd, " "} }), ParamCheck, reasonBlank},
		{"blank run element", with(func(p *Params) { p.Run = []string{""} }), ParamRun, reasonBlank},
		{"bad on", with(func(p *Params) { p.On = "elsewhere" }), ParamOn, reasonOn},
		{"negative limit", with(func(p *Params) { p.Limit = -1 }), ParamLimit, reasonLimit},
		{"branch set", with(func(p *Params) { p.Branch = "main" }), ParamBranch, "not a parameter of a command step"},
		{"on the controller with a limit", with(func(p *Params) { p.On = OnControllerValue; p.Limit = 90 }), "", ""},
	}
	for _, c := range cases {
		field, reason := Problem(KindCommand, c.params)
		if field != c.field || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: Problem = %q, %q, want field %q with a reason holding %q", c.name, field, reason, c.field,
				c.reason)
		}
	}
}

// TestCommandStepKindArgvRoundTrip: the command reads back the check's elements and the run argv Argv writes for them,
// including a run argv that holds its own `--` and flags.
func TestCommandStepKindArgvRoundTrip(t *testing.T) {
	t.Parallel()
	params := Params{
		Check: []string{checkCmd, "--commit=" + CandidateSlot, "--quiet"},
		Run:   []string{runCmd, "-v", "--", CandidateSlot},
	}
	argv := Argv("orrery", KindCommand, params, "abc123", "")
	inv, err := parseArgs(argv[2:])
	if err != nil {
		t.Fatalf("parseArgs(%q): %v", argv, err)
	}
	if inv.kind != KindCommand || inv.candidate != "abc123" || !slices.Equal(inv.params.Check, params.Check) ||
		!slices.Equal(inv.params.Run, params.Run) {
		t.Errorf("parseArgs(%q) = %+v, want a command step from abc123 with %+v", argv, inv, params)
	}
}

// TestCommandStepKindLimitAndPlace: a command step runs for 1800 s unless its limit names another, and runs on the
// controller only when its on says so.
func TestCommandStepKindLimitAndPlace(t *testing.T) {
	t.Parallel()
	if got := Limit(KindCommand, commandParams()); got != 1800*time.Second {
		t.Errorf("Limit of a command step with no limit = %v, want 30m0s", got)
	}
	if got := Limit(KindCommand, Params{Limit: 90}); got != 90*time.Second {
		t.Errorf("Limit of a command step with limit 90 = %v, want 1m30s", got)
	}
	if !OnController(KindCommand, Params{On: OnControllerValue}) {
		t.Error("OnController of a command step on the controller = false, want true")
	}
	if OnController(KindCommand, commandParams()) {
		t.Error("OnController of a command step with no on = true, want false")
	}
}

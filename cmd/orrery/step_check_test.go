package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ReadStepCheck implements enginev1connect.StepsHandler. It records the request as "Check ID CHECK round=R lines=L
// before=B match=M" and answers one failed gate check of round 4 with the last three lines of a hundred, or the answer
// the request was given.
func (f *stepsFake) ReadStepCheck(
	ctx context.Context,
	req *connect.Request[v1.ReadStepCheckRequest],
) (*connect.Response[v1.ReadStepCheckResponse], error) {
	msg := req.Msg
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("Check %s %s round=%d lines=%d before=%d match=%s",
		msg.GetId(), msg.GetCheck(), msg.GetRound(), msg.GetLines(), msg.GetBefore(), msg.GetMatch()))
	f.mu.Unlock()
	if err := answerError(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ReadStepCheckResponse{
		Name: msg.GetCheck(), Round: 4, Detail: "gate exited 1", FirstLine: 98, Total: 100, Kept: true, NextBefore: 98,
		Output: "--- FAIL: TestThing (0.00s)\n    thing_test.go:9: got 2, want 3\nFAIL\texample.test/thing",
	}), nil
}

// TestStepCheckPrintsTheCheckAsStepCheckDoes runs `orrery step check` with every flag against a Steps fake. It sends one
// ReadStepCheck carrying the id, the check and each flag, prints step_check's text, and exits 0. Without flags it sends
// only the id and the check, so step_check's defaults apply.
func TestStepCheckPrintsTheCheckAsStepCheckDoes(t *testing.T) {
	t.Parallel()
	want := "gate round 4: failed\ngate exited 1\n[output lines 98-100 of 100 from the kept log]\n" +
		"--- FAIL: TestThing (0.00s)\n    thing_test.go:9: got 2, want 3\nFAIL\texample.test/thing\n" +
		"[earlier lines: continue with before 98]\n"
	for _, tc := range []struct {
		name string
		args []string
		call string
	}{
		{
			name: "every flag",
			args: []string{"check", "s1", "gate", "--round", "4", "--lines", "3", "--before", "101", "--match", "FAIL"},
			call: "Check s1 gate round=4 lines=3 before=101 match=FAIL",
		},
		{name: "no flag", args: []string{"check", "s1", "gate"}, call: "Check s1 gate round=0 lines=0 before=0 match="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &stepsFake{}
			daemon := filepath.Join(t.TempDir(), "orreryd.sock")
			serveStepsFake(t, daemon, fake)
			code, stdout, stderr := runStepCapture(t, newHoldClock(), daemon, tc.args...)
			if code != exitOK {
				t.Fatalf("exit status %d, want %d; stderr %q", code, exitOK, stderr)
			}
			if stdout != want {
				t.Errorf("stdout =\n%s\nwant\n%s", stdout, want)
			}
			if got := fake.received(); !slices.Equal(got, []string{tc.call}) {
				t.Errorf("orreryd received %q, want [%s]", got, tc.call)
			}
		})
	}
}

// TestStepCheckRefusedExitsOne exits 1 with step_check's refusal on stderr when orreryd refuses the read, as it does
// for a check the step did not run, whose refusal names the step's checks.
func TestStepCheckRefusedExitsOne(t *testing.T) {
	t.Parallel()
	refusal := "step s1 has no check lint; its checks are gate"
	fake := &stepsFake{tail: holdAnswer{err: connectErr(connect.CodeInvalidArgument, refusal)}}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	code, stdout, stderr := runStepCapture(t, newHoldClock(), daemon, "check", "s1", "lint")
	if code != exitFailure {
		t.Errorf("exit status %d, want %d; stderr %q", code, exitFailure, stderr)
	}
	if !strings.HasPrefix(stderr, "orrery step: invalid_argument: ") || !strings.Contains(stderr, refusal) {
		t.Errorf("stderr %q, want the refusal %q prefixed with orrery step:", stderr, refusal)
	}
	if stdout != "" {
		t.Errorf("stdout %q, want nothing", stdout)
	}
}

// TestStepCheckUsageErrorsExitTwo refuses each `orrery step check` line that is not ID CHECK followed by its flags. Each
// exits 2 with a usage error naming the form and sends nothing.
func TestStepCheckUsageErrorsExitTwo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no ID", []string{"check"}},
		{"no check", []string{"check", "s1"}},
		{"a flag before the check", []string{"check", "s1", "--round", "1", "gate"}},
		{"an argument after the flags", []string{"check", "s1", "gate", "--round", "1", "extra"}},
		{"a round that is not a number", []string{"check", "s1", "gate", "--round", "last"}},
		{"lines past 32 bits", []string{"check", "s1", "gate", "--lines", "4294967296"}},
		{"an unknown flag", []string{"check", "s1", "gate", "--all"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &stepsFake{}
			daemon := filepath.Join(t.TempDir(), "orreryd.sock")
			serveStepsFake(t, daemon, fake)
			code, _, stderr := runStepCapture(t, newHoldClock(), daemon, tc.args...)
			if code != exitUsage {
				t.Errorf("exit status %d, want %d; stderr %q", code, exitUsage, stderr)
			}
			if want := "orrery: step: want " + stepCheckForm + "\n"; !strings.HasPrefix(stderr, want) {
				t.Errorf("stderr %q, want it to start %q", stderr, want)
			}
			if got := fake.received(); len(got) != 0 {
				t.Errorf("orreryd received %q, want nothing", got)
			}
		})
	}
}

// TestUsageTextListsStepCheck: the usage text names the form of `orrery step check`.
func TestUsageTextListsStepCheck(t *testing.T) {
	t.Parallel()
	if !strings.Contains(usageText, "\n  step "+stepCheckForm+"\n") {
		t.Errorf("usage text does not list step %s:\n%s", stepCheckForm, usageText)
	}
}

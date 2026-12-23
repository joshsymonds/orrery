package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ReadStepCheck implements enginev1connect.StepsHandler. It records the request as "Check ID CHECK round=R lines=L
// before=B match=M" and answers one failed commit check of round 4 with the last three lines of a hundred, or refuse when
// that is set.
func (f *stepsFake) ReadStepCheck(
	_ context.Context,
	req *connect.Request[v1.ReadStepCheckRequest],
) (*connect.Response[v1.ReadStepCheckResponse], error) {
	msg := req.Msg
	f.record(fmt.Sprintf("Check %s %s round=%d lines=%d before=%d match=%s",
		msg.GetId(), msg.GetCheck(), msg.GetRound(), msg.GetLines(), msg.GetBefore(), msg.GetMatch()))
	if f.refuse != nil {
		return nil, f.refuse
	}
	return connect.NewResponse(&v1.ReadStepCheckResponse{
		Name: msg.GetCheck(), Round: 4, Detail: "tests exited 1", FirstLine: 98, Total: 100, NextBefore: 98,
		Output: "--- FAIL: TestThing (0.00s)\n    thing_test.go:9: got 2, want 3\nFAIL\texample.test/thing",
	}), nil
}

// TestStepCheckPrintsTheCheckAsStepCheckDoes runs step_check through `orrery tool` with every argument and with only
// the id and the check. Each sends one ReadStepCheck carrying what its JSON names, prints step_check's text, and exits
// 0. Without the optional arguments, step_check's defaults apply.
func TestStepCheckPrintsTheCheckAsStepCheckDoes(t *testing.T) {
	t.Parallel()
	want := "commit round 4: failed\ntests exited 1\n[output lines 98-100 of 100]\n" +
		"--- FAIL: TestThing (0.00s)\n    thing_test.go:9: got 2, want 3\nFAIL\texample.test/thing\n" +
		"[earlier lines: continue with before 98]\n"
	for _, tc := range []struct {
		name  string
		stdin string
		call  string
	}{
		{
			name:  "every argument",
			stdin: `{"id":"s1","check":"commit","round":4,"lines":3,"before":101,"match":"FAIL"}`,
			call:  "Check s1 commit round=4 lines=3 before=101 match=FAIL",
		},
		{
			name:  "no optional argument",
			stdin: `{"id":"s1","check":"commit"}`,
			call:  "Check s1 commit round=0 lines=0 before=0 match=",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &stepsFake{}
			daemon := filepath.Join(t.TempDir(), "orreryd.sock")
			serveStepsFake(t, daemon, fake)
			res := runToolCommand(t, envFrom(nil), daemon, tc.stdin, "step_check")
			if res.code != exitOK {
				t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
			}
			if res.stdout != want {
				t.Errorf("stdout =\n%s\nwant\n%s", res.stdout, want)
			}
			if got := fake.received(); !slices.Equal(got, []string{tc.call}) {
				t.Errorf("orreryd received %q, want [%s]", got, tc.call)
			}
		})
	}
}

// TestStepCheckRefusedExitsOne runs step_check through `orrery tool` for a check the step did not run. orreryd's
// refusal names the step's checks. The tool exits 1 with that refusal on stderr and writes nothing to stdout.
func TestStepCheckRefusedExitsOne(t *testing.T) {
	t.Parallel()
	refusal := "step s1 has no check lint; its checks are commit"
	fake := &stepsFake{refuse: connect.NewError(connect.CodeInvalidArgument, errors.New(refusal))}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	res := runToolCommand(t, envFrom(nil), daemon, `{"id":"s1","check":"lint"}`, "step_check")
	if res.code != exitFailure {
		t.Errorf("exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
	}
	if !strings.HasPrefix(res.stderr, "invalid_argument: ") || !strings.Contains(res.stderr, refusal) {
		t.Errorf("stderr %q, want the refusal %q prefixed with invalid_argument:", res.stderr, refusal)
	}
	if res.stdout != "" {
		t.Errorf("stdout %q, want nothing", res.stdout)
	}
}

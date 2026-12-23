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

// ReadStepCheck implements enginev1connect.StepsHandler. It records the request as "Check ID CHECK round=R" and
// answers one failed check of round 4 with its detail, or refuse when that is set.
func (f *stepsFake) ReadStepCheck(
	_ context.Context,
	req *connect.Request[v1.ReadStepCheckRequest],
) (*connect.Response[v1.ReadStepCheckResponse], error) {
	msg := req.Msg
	f.record(fmt.Sprintf("Check %s %s round=%d", msg.GetId(), msg.GetCheck(), msg.GetRound()))
	if f.refuse != nil {
		return nil, f.refuse
	}
	return connect.NewResponse(&v1.ReadStepCheckResponse{
		Name: msg.GetCheck(), Round: 4, Detail: "HEAD is elsewhere\nwant the step's commit",
	}), nil
}

// TestStepCheckPrintsTheCheckAsStepCheckDoes runs step_check through `orrery tool` with every argument and with only
// the id and the check. Each sends one ReadStepCheck carrying what its JSON names, prints step_check's text, and exits
// 0. Without a round, the request asks for round 0, the check's last.
func TestStepCheckPrintsTheCheckAsStepCheckDoes(t *testing.T) {
	t.Parallel()
	want := "head round 4: failed\nHEAD is elsewhere\nwant the step's commit\n"
	for _, tc := range []struct {
		name  string
		stdin string
		call  string
	}{
		{
			name:  "every argument",
			stdin: `{"id":"s1","check":"head","round":4}`,
			call:  "Check s1 head round=4",
		},
		{
			name:  "no optional argument",
			stdin: `{"id":"s1","check":"head"}`,
			call:  "Check s1 head round=0",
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
	refusal := "step s1 has no check lint; its checks are head"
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

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// stepsFake is an in-process Steps service for the step tests. It answers every request with refuse when that is set, and
// records each ResumeStep and StepStatus as "Resume ID" or "Status ID". rows holds the steps a StepStatus names.
type stepsFake struct {
	enginev1connect.UnimplementedStepsHandler

	refuse error
	rows   map[string]*v1.Step

	mu    sync.Mutex
	calls []string // calls the server answered
}

// record appends call to the calls the server answered.
func (f *stepsFake) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// received returns the calls the server answered, in order.
func (f *stepsFake) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// ResumeStep implements enginev1connect.StepsHandler.
func (f *stepsFake) ResumeStep(
	_ context.Context,
	req *connect.Request[v1.ResumeStepRequest],
) (*connect.Response[v1.ResumeStepResponse], error) {
	f.record("Resume " + req.Msg.GetId())
	if f.refuse != nil {
		return nil, f.refuse
	}
	return connect.NewResponse(&v1.ResumeStepResponse{}), nil
}

// stepEndedAt is the unix second every step the fake ends is ended at.
const stepEndedAt = 1700000100

// stepRow returns the row of step s1 as the fake holds it: running, or ended at stepEndedAt.
func stepRow(ended bool) *v1.Step {
	row := &v1.Step{Id: "s1", Agent: "claude", Workspace: "/work/s1", Started: 1700000000}
	if ended {
		row.End = "done"
		row.Status = "done"
		row.Ended = stepEndedAt
	}
	return row
}

// cloneStep returns a copy of row, so an answer does not share the fake's row.
func cloneStep(row *v1.Step) *v1.Step {
	out := &v1.Step{}
	proto.Merge(out, row)
	return out
}

// noStepError is the refusal orreryd sends for an id no step has: NotFound, with the store's text naming the id.
func noStepError(id string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("step %s: no step", id))
}

// StepStatus implements enginev1connect.StepsHandler. It answers the row of the step, or a refusal naming an id no row
// holds.
func (f *stepsFake) StepStatus(
	_ context.Context,
	req *connect.Request[v1.StepStatusRequest],
) (*connect.Response[v1.StepStatusResponse], error) {
	id := req.Msg.GetId()
	f.record("Status " + id)
	if f.refuse != nil {
		return nil, f.refuse
	}
	row, ok := f.rows[id]
	if !ok {
		return nil, noStepError(id)
	}
	return connect.NewResponse(&v1.StepStatusResponse{Step: cloneStep(row)}), nil
}

// serveStepsFake serves fake as Steps on the session socket beside the daemon socket at daemon. The server is closed at
// cleanup.
func serveStepsFake(t *testing.T, daemon string, fake *stepsFake) {
	t.Helper()
	serveSessionSocketAt(t, daemon, func(mux *http.ServeMux) {
		mux.Handle(enginev1connect.NewStepsHandler(fake))
	})
}

// TestStepResumeSendsResume runs step_resume on s1 through `orrery tool`, with JSON on stdin, against a Steps fake. It
// exits 0, sends one ResumeStep for s1, and writes the tool's result.
func TestStepResumeSendsResume(t *testing.T) {
	t.Parallel()
	fake := &stepsFake{}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	res := runToolCommand(t, envFrom(nil), daemon, `{"id":"s1"}`, "step_resume")
	if res.code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if got := fake.received(); !slices.Equal(got, []string{"Resume s1"}) {
		t.Errorf("orreryd received %q, want [Resume s1]", got)
	}
	if want := `{"id":"s1","resumed":true}` + "\n"; res.stdout != want {
		t.Errorf("stdout = %q, want %q", res.stdout, want)
	}
	if res.stderr != "" {
		t.Errorf("stderr = %q, want nothing", res.stderr)
	}
}

// TestStepResumeRefusedExitsOne runs step_resume on s1 through `orrery tool` against a refusal from orreryd. It exits 1
// with orreryd's reason on stderr, writes nothing to stdout, and sends the one call: a refusal is not retried.
func TestStepResumeRefusedExitsOne(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		refuse connect.Code
		reason string
	}{
		{"step not limited", connect.CodeFailedPrecondition, "step is not limited"},
		{"no such step", connect.CodeNotFound, "no step"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &stepsFake{refuse: connect.NewError(tc.refuse, errors.New(tc.reason))}
			daemon := filepath.Join(t.TempDir(), "orreryd.sock")
			serveStepsFake(t, daemon, fake)
			res := runToolCommand(t, envFrom(nil), daemon, `{"id":"s1"}`, "step_resume")
			if res.code != exitFailure {
				t.Errorf("exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
			}
			if !strings.Contains(res.stderr, tc.reason) {
				t.Errorf("stderr %q, want the reason %q", res.stderr, tc.reason)
			}
			if res.stdout != "" {
				t.Errorf("stdout %q, want nothing", res.stdout)
			}
			if got := fake.received(); !slices.Equal(got, []string{"Resume s1"}) {
				t.Errorf("orreryd received %q, want [Resume s1]", got)
			}
		})
	}
}

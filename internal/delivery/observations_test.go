package delivery

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// captureFixture is a Design with a running Engineer and a running Reviewer,
// who share the repository's own worktree.
type captureFixture struct {
	*checkFixture
	repo, base string
}

func newCaptureFixture(t *testing.T) *captureFixture {
	t.Helper()
	return captureFromCheck(t, newCheckFixture(t, "true"))
}

func captureFromCheck(t *testing.T, check *checkFixture) *captureFixture {
	t.Helper()
	f := &captureFixture{checkFixture: check}
	s := f.state(t)
	f.repo, f.base = s.agreement().Repository, s.agreement().Base
	s.Invocations = []*v1.Invocation{
		{
			Id: engineer, Role: engineer, State: running, Generation: 1,
			Workspace: f.repo, Base: f.base, Subject: subject(changeKind, "render"),
		},
		{
			Id: reviewer, Role: reviewer, ReviewTask: &v1.ReviewTask{Stage: experiment}, State: running, Generation: 1,
			Workspace: f.repo, Base: f.base, Subject: subject(candidateKind, "fixed"),
		},
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *captureFixture) shell(t *testing.T, script string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-ec", script)
	cmd.Dir = f.repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", script, err, out)
	}
	return strings.TrimSpace(string(out))
}

// capture sends one capture through the operation ledger, as Act does.
func (f *captureFixture) capture(
	ctx context.Context,
	c *Controller,
	actor, id string,
	a *v1.Capture,
) (*v1.Observation, error) {
	m := &v1.ActRequest{
		DesignId: "example", OperationId: id, Generation: 1, Action: &v1.ActRequest_Capture{Capture: a},
	}
	out := &v1.ActResponse{Id: id}
	err := c.write(ctx, actor, m, out, func(s *state) error {
		if err := c.observe(ctx, s, s.invocation(actor), m, out); err != nil {
			return err
		}
		out.Version = s.version + 1
		return nil
	})
	return out.Observation, err
}

// restarted is a controller that knows only what the database holds.
func (f *captureFixture) restarted() *Controller {
	return New(f.db, nil, filepath.Dir(f.root), "local", slog.New(slog.DiscardHandler), nil)
}

func (f *captureFixture) recorded(t *testing.T, id string) *v1.Observation {
	t.Helper()
	s := f.state(t)
	n := slices.IndexFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == id })
	if n < 0 {
		t.Fatalf("no observation %q in %v", id, s.Observations)
	}
	return s.Observations[n]
}

const commit = "git -c commit.gpgsign=false -c user.name=Example -c user.email=author@example.test commit -q --allow-empty -m Experiment"

// A Reviewer may experiment. The record says what each command really ran on.
func TestCaptureIdentifiesTheWorkspaceItRanIn(t *testing.T) {
	for name, tc := range map[string]struct {
		before, command string
		moved           bool // the command started on a commit after the Candidate
		limits          []string
	}{
		"clean":           {command: "true"},
		"edited before":   {before: "echo edit >list", command: "cat list", limits: []string{"uncommitted"}},
		"committed first": {before: commit, command: "true", moved: true},
		"edits itself":    {command: "echo edit >list; cat list", limits: []string{"uncommitted", "after"}},
		"commits itself":  {command: commit, limits: []string{"HEAD moved"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCaptureFixture(t)
			if tc.before != "" {
				f.shell(t, tc.before)
			}
			started := f.shell(t, "git rev-parse HEAD")
			if (started != f.base) != tc.moved {
				t.Fatalf("fixture starts at %s with base %s", started, f.base)
			}
			o, err := f.capture(t.Context(), f.Controller, reviewer, "see",
				&v1.Capture{Argv: []string{"sh", "-ec", tc.command}})
			if err != nil || o.GetExitCode() != 0 {
				t.Fatalf("experiment refused: %v, %v", o, err)
			}
			if o.Revision != started {
				t.Errorf("revision %s, want the actual HEAD %s", o.Revision, started)
			}
			for _, limit := range tc.limits {
				if !strings.Contains(o.Evidence.Limitations, limit) {
					t.Errorf("limitations %q do not mention %q", o.Evidence.Limitations, limit)
				}
			}
			if len(tc.limits) == 0 && o.Evidence.Limitations != "" {
				t.Errorf("clean workspace qualified: %q", o.Evidence.Limitations)
			}
		})
	}
}

// A command that cannot start leaves its attempt, and the same request always
// gets the same refusal, even after the cause has gone.
func TestCaptureThatCannotStartIsRecorded(t *testing.T) {
	missing := []string{"./absent", "--token", "private-example"}
	for name, tc := range map[string]struct {
		actor, cause, origin string
		request              *v1.Capture
		prepare, remedy      func(*testing.T, *captureFixture)
	}{
		"absent command": {
			actor: reviewer, cause: "./absent: no such file", origin: "capture",
			request: &v1.Capture{Argv: missing},
			remedy: func(t *testing.T, f *captureFixture) {
				t.Helper()
				f.shell(t, "printf '#!/bin/sh\necho ran >>../late\n' >absent; chmod +x absent")
			},
		},
		"no comparison checkout": {
			actor: engineer, cause: "comparison-", origin: "retrospective",
			request: &v1.Capture{Argv: missing},
			prepare: func(t *testing.T, f *captureFixture) {
				t.Helper()
				blocked := filepath.Join(f.root, "comparison-"+engineer+"-try")
				if err := os.MkdirAll(filepath.Join(blocked, "occupied"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCaptureFixture(t)
			if tc.prepare != nil {
				tc.prepare(t, f)
				tc.request.Revision = f.base
			}
			_, first := f.capture(t.Context(), f.Controller, tc.actor, "try", tc.request)
			if connect.CodeOf(first) != connect.CodeInvalidArgument || !strings.Contains(first.Error(), tc.cause) {
				t.Fatalf("refusal %v, want its cause %q", first, tc.cause)
			}
			if tc.remedy != nil {
				tc.remedy(t, f)
			}
			_, again := f.capture(t.Context(), f.restarted(), tc.actor, "try", tc.request)
			if again == nil || again.Error() != first.Error() || connect.CodeOf(again) != connect.CodeOf(first) {
				t.Errorf("replay %v, want the original refusal %v", again, first)
			}
			if _, err := os.Stat(filepath.Join(f.repo, "..", "late")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("replay ran the command: %v", err)
			}
			o := f.recorded(t, "try")
			if o.Actor != tc.actor || o.Origin != tc.origin || o.Revision != f.base || o.GetExitCode() != -1 ||
				!strings.Contains(o.Evidence.Limitations, tc.cause) {
				t.Errorf("attempt %v", o)
			}
			if !slices.Equal(o.Argv, []string{"./absent", "--token", "[redacted]"}) || !o.Redacted {
				t.Errorf("arguments %q redacted %v", o.Argv, o.Redacted)
			}
			var history []string
			for _, h := range f.state(t).History {
				if h.OperationId == "try" {
					history = append(history, h.Cause+" "+h.Detail)
				}
			}
			if !strings.Contains(strings.Join(history, "\n"), tc.cause) {
				t.Errorf("history does not explain the refusal: %q", history)
			}
		})
	}
}

// Losing the caller only detaches. Explicit cancellation stops the command
// and preserves the output written before the stop.
func TestStoppedCaptureKeepsItsOutput(t *testing.T) {
	f := newCaptureFixture(t)
	socket := filepath.Join(filepath.Dir(f.root), "held")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		if conn, acceptErr := listener.Accept(); acceptErr == nil {
			defer conn.Close()
			cancel()
			<-t.Context().Done()
		}
	}()
	request := &v1.Capture{Argv: []string{"python3", "-c", `import socket,sys
print("partial", flush=True)
s=socket.socket(socket.AF_UNIX)
s.connect(sys.argv[1])
s.recv(1)
`, socket}}
	done := make(chan error, 1)
	go func() {
		_, runErr := f.capture(ctx, f.Controller, reviewer, "long", request)
		done <- runErr
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case err = <-done:
	case <-guard:
		t.Fatal("caller failed to detach")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("detach: %v", err)
	}
	state := f.state(t)
	if len(state.Observations) != 0 || !state.stopCheck("long") {
		t.Fatal("lost contact ended capture")
	}
	if err = f.save(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if err = f.follow(t.Context(), state, state.attempt("long")); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	o := f.recorded(t, "long")
	if o.Evidence.Text != "partial\n" || o.GetExitCode() == 0 || !strings.Contains(o.Evidence.Limitations, "stopped") {
		t.Errorf("stopped capture %v", o)
	}
	replay, err := f.capture(t.Context(), f.restarted(), reviewer, "long", request)
	if err != nil || replay.GetEvidence().GetText() != "partial\n" {
		t.Errorf("replay %v, %v", replay, err)
	}
}

// A committed host receipt survives a rolled back controller write.
func TestInterruptedCaptureRecoversReceipt(t *testing.T) {
	f := newCaptureFixture(t)
	lost := errors.New("outcome lost")
	f.writes.Fail(func(store.Call) bool { _, err := os.Stat(f.runs); return err == nil }, lost)
	request := &v1.Capture{Argv: []string{"sh", "-c", `echo run >>"$1"`, "sh", f.runs}}
	if _, err := f.capture(t.Context(), f.Controller, reviewer, "once", request); !errors.Is(err, lost) {
		t.Fatalf("got %v", err)
	}
	got, err := f.capture(t.Context(), f.restarted(), reviewer, "once", request)
	if err != nil || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("replay %v, %v", got, err)
	}
	f.wantRuns(t, 1)
	if s := f.state(t); len(s.Observations) != 1 {
		t.Errorf("expected exactly one recovered outcome: %v", s.Observations)
	}
}

func TestCaptureBodyLivesOutsideTheDecisionRecord(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	a := &v1.Capture{Argv: []string{"sh", "-c", "printf '%050000d' 1"}}
	first, err := f.capture(ctx, f.Controller, engineer, "large", a)
	if err != nil || len(first.GetEvidence().GetText()) != 50000 {
		t.Fatalf("capture size %d, %v", len(first.GetEvidence().GetText()), err)
	}
	row, found, err := f.db.Delivery(ctx, "example")
	if err != nil || !found || strings.Contains(string(row.Data), first.Evidence.Text) {
		t.Errorf("decision record contains capture body, %d bytes: %v", len(row.Data), err)
	}
	restarted := f.restarted()
	replay, err := f.capture(ctx, restarted, engineer, "large", a)
	if err != nil || replay.GetEvidence().GetText() != first.Evidence.Text {
		t.Fatalf("lost capture on replay: %v", err)
	}
	state := f.state(t)
	for _, actor := range []string{"", engineer} {
		response, e := restarted.view(ctx, state, actor, &v1.InspectRequest{Part: "observations", Id: "large"})
		if e != nil || len(response.Msg.Design.Observations) != 1 ||
			response.Msg.Design.Observations[0].Evidence.Text != first.Evidence.Text {
			t.Fatalf("lost capture reading as %q: %v", actor, e)
		}
	}
}

func TestReportIndexSurvivesSeparateStorage(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	a := &v1.Capture{Argv: []string{"sh", "-c", "printf '%01024d' 1"}}
	o, err := f.capture(ctx, f.Controller, engineer, "medium", a)
	if err != nil {
		t.Fatal(err)
	}
	row, found, err := f.db.Delivery(ctx, "example")
	if err != nil || !found || strings.Contains(string(row.Data), o.Evidence.Text) {
		t.Errorf("repeated body in Design: %d bytes", len(row.Data))
	}
	restarted := f.restarted()
	out, err := restarted.view(ctx, f.state(t), engineer, &v1.InspectRequest{Part: "index"})
	if err != nil || len(out.Msg.Design.Observations[0].Evidence.Text) < 100 {
		t.Fatal("empty index entry", err)
	}
}

func TestDirectorCaptureScope(t *testing.T) {
	f := newCaptureFixture(t)
	s := f.state(t)
	s.DirectorSession = "origin"
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	for id, rev := range map[string]string{"implicit": "", "unchecked": "fixed", "commit": f.base} {
		_, err := f.capture(t.Context(), f.Controller, "origin", id, &v1.Capture{Argv: []string{"pwd"}, Revision: rev})
		if err == nil || !strings.Contains(err.Error(), "accepted Candidate") {
			t.Errorf("%s should require an accepted Candidate or confirmed Release, got %v", id, err)
		}
	}
	s = f.state(t)
	s.Reviews[0].Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
	probe := &v1.Capture{Argv: []string{"pwd"}, Revision: "fixed"}
	_, _, err := s.captureRevision(s.invocation("origin"), probe)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("expected to need an approved environment", err)
	}
	f.discover(t.Context(), s)
	s.Changes[0].Candidate = ""
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	_, err = f.capture(t.Context(), f.Controller, "origin", "superseded", probe)
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Error("expected refusal for a superseded Candidate", err)
	}
	if attempts := f.state(t).Attempts; len(attempts) != 0 {
		t.Fatal("staged a command outside the Design", attempts)
	}
}

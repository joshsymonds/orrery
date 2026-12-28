package delivery

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func submittedChange(t *testing.T) *captureFixture {
	t.Helper()
	f := newCaptureFixture(t)
	s := f.state(t)
	s.Candidates, s.Reviews = nil, nil
	s.agreement().Checks = nil
	ch := s.change("render")
	ch.Candidate = ""
	ch.Engineer = engineer
	ch.Commission.Owned = []string{"."}
	f.shell(t, "git worktree add -q --detach ../author HEAD")
	f.repo = filepath.Join(filepath.Dir(f.repo), "author")
	s.invocation(engineer).Workspace = f.repo
	f.shell(t, "echo frozen >list; git add list; "+commit)
	if err := s.submit(t.Context(), s.invocation(engineer), &v1.Submission{Id: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCandidateVerification(t *testing.T) {
	f := submittedChange(t)
	ctx := t.Context()
	socket := filepath.Join(t.TempDir(), "held")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	held := make(chan net.Conn, 1)
	go func() {
		if conn, e := listener.Accept(); e == nil {
			held <- conn
		}
	}()
	check := &v1.Capture{Async: true, Revision: "first", Argv: []string{"python3", "-c", `import socket,sys
s=socket.socket(socket.AF_UNIX)
s.connect(sys.argv[1])
s.recv(1)
print(open("list").read().strip())`, socket}}
	if _, err = f.capture(ctx, f.Controller, engineer, "slow", check); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "echo later >list")
	s := f.state(t)
	if err = f.advance(ctx, s); err != nil {
		t.Fatal(err)
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	var conn net.Conn
	select {
	case conn = <-held:
		defer conn.Close()
	case <-guard:
		t.Fatal("verification did not start")
	}
	k := s.candidate("first")
	e := s.invocation(engineer)
	e.Status, e.State, e.Revision = ready, ended, k.Revision
	s.engineered(e, f.now())
	r := s.lastReview(k)
	if r.GetStage() != planning || !f.progress(ctx, s, r) || r.Stage != discovery {
		t.Fatal("Review did not start", r)
	}
	for _, id := range r.Assignments {
		i := s.invocation(id)
		if i.Base != k.Revision || projectRole(i) {
			t.Fatal("discovery left the frozen source", i)
		}
		i.State, i.Status, i.Summary, i.ReviewTask.Sealed = ended, done, "no defects", 1
	}
	s.advance(r, f.now())
	lead := s.invocation(r.Assignments[len(r.Assignments)-1])
	lead.State, lead.Status, lead.Summary, lead.ReviewTask.Sealed = ended, done, "covered", 2
	s.advance(r, f.now())
	if r.Execution != lead.Id || !s.reviewAccepted(k) || r.Sealed == 0 || r.Gap != "" {
		t.Fatal("pending command delayed acceptance", r)
	}
	if err = f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	f.Wait()
	c := f.restarted()
	s = f.state(t)
	if err = c.reviews(ctx, s); err != nil {
		t.Fatal(err)
	}
	o := f.recorded(t, "slow")
	if o.Revision != k.Revision || o.Evidence.Text != "frozen\n" || o.Evidence.Subject.Id != "first" ||
		!s.reviewAccepted(s.candidate("first")) || len(s.Reviews) != 1 || s.lastReview(k).Execution != lead.Id {
		t.Fatal("receipt changed the original Review", o, s.Reviews)
	}
}

func TestCandidateVerificationFailure(t *testing.T) {
	f := submittedChange(t)
	ctx := t.Context()
	for _, run := range []struct{ id, command string }{{"required", "exit 7"}, {"other", "true"}} {
		check := &v1.Capture{Revision: "first", Argv: []string{"sh", "-c", run.command}}
		if _, err := f.capture(ctx, f.Controller, engineer, run.id, check); err != nil {
			t.Fatal(err)
		}
	}
	s := f.state(t)
	s.agreement().SingleReviewer = true
	k := s.candidate("first")
	e := s.invocation(engineer)
	e.Status, e.State, e.Revision = ready, ended, k.Revision
	s.engineered(e, f.now())
	r := s.lastReview(k)
	i := s.invocation(r.Execution)
	i.State, i.Status = ended, accepted
	s.recordOutcome(i)
	s.reviewed(i)
	if err := f.reviews(ctx, s); err != nil {
		t.Fatal(err)
	}
	ch := s.change("render")
	if !s.reviewAccepted(k) || ch.Engineer != e.Id || r.Gap != "" || ch.Candidate != k.Submission.Id ||
		s.attempt("required").Status.Phase != failed || len(s.Candidates) != 1 {
		t.Fatal("a failed command displaced an accepting Review or lost its evidence", ch, r)
	}
}

func TestCandidateVerificationSuperseded(t *testing.T) {
	f := submittedChange(t)
	ctx := t.Context()
	check := &v1.Capture{Async: true, Revision: "first", Argv: []string{"true"}}
	if _, err := f.capture(ctx, f.Controller, engineer, "late", check); err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	if err := s.submit(ctx, s.invocation(engineer), &v1.Submission{Id: "second"}); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := f.capture(ctx, f.Controller, engineer, "stale", check); err == nil {
		t.Fatal("accepted new work against a superseded Candidate")
	}
	check.Revision = "second"
	if _, err := f.capture(ctx, f.Controller, engineer, "current", check); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	k := s.candidate("second")
	e := s.invocation(engineer)
	e.Status, e.State, e.Revision = ready, ended, k.Revision
	s.engineered(e, f.now())
	r := s.lastReview(k)
	s.finalTask(r, closure, f.now())
	i := s.invocation(r.Execution)
	i.State, i.Status, i.Summary, i.ReviewTask.Sealed = ended, accepted, "delta covered", 1
	s.advance(r, f.now())
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := f.follow(ctx, s, s.attempt("late")); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	s = f.state(t)
	if err := f.reviews(ctx, s); err != nil {
		t.Fatal(err)
	}
	o := f.recorded(t, "late")
	if o.GetExitCode() != 0 || o.Evidence.Subject.Id != "first" || o.Revision != k.Revision ||
		!s.reviewAccepted(k) || s.attempt("current").Ended != 0 {
		t.Fatal("late receipt crossed Candidate identities", o, s.Reviews)
	}
	if err := f.follow(ctx, s, s.attempt("current")); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	s = f.state(t)
	s.Environment = &v1.ProjectEnvironment{Version: "new-binding"}
	if err := f.reviews(ctx, s); err != nil {
		t.Fatal(err)
	}
	if !s.reviewAccepted(k) || s.lastReview(k).Stage != closure || s.change("render").Engineer != engineer ||
		s.attempt("current").Manifest.Environment == s.Environment.Version {
		t.Fatal("changed binding rewrote the evidence or the Review", s.Reviews)
	}
}

func TestCandidateVerificationScope(t *testing.T) {
	f := submittedChange(t)
	s := f.state(t)
	ctx := t.Context()
	check := &v1.Capture{Revision: "first", Async: true, Argv: []string{"true"}}
	m := &v1.ActRequest{OperationId: "test", Action: &v1.ActRequest_Capture{Capture: check}}
	if err := f.observe(ctx, s, s.invocation(reviewer), m, new(v1.ActResponse)); err == nil {
		t.Fatal("Reviewer ran an Engineer capture")
	}
	e := s.invocation(engineer)
	s.Reviews = []*v1.Review{{Candidate: "first", Generation: s.Generation}}
	if err := f.observe(ctx, s, e, m, new(v1.ActResponse)); err == nil {
		t.Fatal("appended a check after Review began")
	}
	s.Reviews = nil
	s.candidate("first").Submission.Id = f.base
	s.change("render").Candidate = f.base
	check.Revision = f.base
	if err := f.observe(ctx, s, e, m, new(v1.ActResponse)); err == nil {
		t.Fatal("ambiguous Candidate ID silently selected a base comparison")
	}
}

func TestCandidateVerificationRetry(t *testing.T) {
	f := submittedChange(t)
	check := &v1.Capture{Revision: "first", Argv: []string{"test", "-f", filepath.Join(t.TempDir(), "ready")}}
	ctx := t.Context()
	if _, err := f.capture(ctx, f.Controller, engineer, "initial", check); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(check.Argv[2], nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.capture(ctx, f.restarted(), engineer, "retry", check); err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	first, retry := s.attempt("initial"), s.attempt("retry")
	if first.Status.Phase != failed || retry.Status.Phase != passed {
		t.Fatal(first, retry)
	}
	if retry.Previous != first.Id || f.recorded(t, first.Id).GetExitCode() == 0 {
		t.Fatal("lost retry history", first, retry)
	}
}

// All of these attempts have the same command line. Only a completed failed
// run on this Candidate with the same bindings is eligible for a retry.
func TestVerificationRetryScope(t *testing.T) {
	prior := &v1.CommandAttempt{
		Id: "failed-check", Origin: candidateCapture, Subject: subject(candidateKind, "a"), Agreement: 1,
		Host: "worker", Ended: 1, Observation: "failed-check", Status: &v1.ExecutionStatus{Phase: failed},
		Manifest: &v1.InputManifest{Argv: []string{"check"}, Revision: "rev", Environment: "env"},
	}
	s := &state{Design: &v1.Design{Attempts: []*v1.CommandAttempt{prior}}}
	next := proto.CloneOf(prior)
	next.Id, next.Observation, next.Ended, next.Submitted = "new-check", "", 0, 2
	next.Status = &v1.ExecutionStatus{Phase: running}
	if id := s.verificationRetry(next, next.Manifest.Argv); id != prior.Id {
		t.Fatalf("expected retry of %s, got %q", prior.Id, id)
	}
	for name, mutate := range map[string]func(*v1.CommandAttempt){
		"concurrent":            func(p *v1.CommandAttempt) { p.Ended = 0 },
		"different host":        func(p *v1.CommandAttempt) { p.Host = "other" },
		"workspace":             func(p *v1.CommandAttempt) { p.Origin = workspaceCapture },
		"other Candidate":       func(p *v1.CommandAttempt) { p.Subject.Id = "b" },
		"uncertain":             func(p *v1.CommandAttempt) { p.Status.Phase = uncertain },
		"different environment": func(p *v1.CommandAttempt) { p.Manifest.Environment = "new" },
	} {
		p := proto.CloneOf(prior)
		mutate(p)
		s.Attempts[0] = p
		if id := s.verificationRetry(next, next.Manifest.Argv); id != "" {
			t.Errorf("%s replaced %s", name, id)
		}
	}
}

// Prior releases persisted a completed verdict behind an unfinished command.
func TestResumeReviewedCapture(t *testing.T) {
	f := submittedChange(t)
	s := f.state(t)
	k := s.candidate("first")
	e := s.invocation(engineer)
	e.Status, e.State, e.Revision = ready, ended, k.Revision
	s.engineered(e, f.now())
	r := s.lastReview(k)
	s.finalTask(r, closure, f.now())
	lead := s.invocation(r.Execution)
	lead.State, lead.Status, lead.Summary, lead.ReviewTask.Sealed = ended, accepted, "fixed", 1
	r.Stage, r.Gap = "awaiting_verification", "Required verification outstanding: slow"
	s.Attempts = append(s.Attempts, &v1.CommandAttempt{
		Id: "slow", Subject: subject(candidateKind, "first"), Origin: "required verification",
		Status: &v1.ExecutionStatus{Phase: running},
	})
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	c := f.restarted()
	s = f.state(t)
	if err := c.reviews(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	k = s.candidate("first")
	r = s.lastReview(k)
	if !s.reviewAccepted(k) || r.Execution != lead.Id || r.Gap != "" || r.Stage != closure || r.Sealed == 0 {
		t.Fatal("upgrade lost the completed verdict", r)
	}
}

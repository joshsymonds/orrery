package delivery

import (
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/brief"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func verificationReport(t *testing.T, c *Controller, id string) string {
	t.Helper()
	out, err := c.inspect(t.Context(), engineer, &v1.InspectRequest{DesignId: "example", Part: "verification", Id: id})
	if err != nil {
		t.Fatal(err)
	}
	return out.Msg.Diff
}

func expectVerification(t *testing.T, report string, facts ...string) {
	t.Helper()
	for _, fact := range facts {
		if !strings.Contains(report, fact) {
			t.Errorf("missing %q in %s", fact, report)
		}
	}
}

func TestVerificationInspect(t *testing.T) {
	f := submittedChange(t)
	ctx := t.Context()
	initial := f.state(t)
	k := initial.candidate("first")
	initial.agreement().Blueprints = []*v1.Blueprint{{Id: "layout"}, {Id: "selection"}}
	initial.change("render").Commission.Blueprints = []string{"layout", "selection"}
	if err := f.save(ctx, initial); err != nil {
		t.Fatal(err)
	}
	for _, run := range []struct{ id, revision, script string }{
		{"baseline", f.base, "exit 2"},
		{"required", "first", "exit 7"},
		{"focused", "", "cat list"},
	} {
		check := &v1.Capture{Revision: run.revision, Argv: []string{"sh", "-c", run.script}}
		check.Blueprints = []string{"selection"}
		if run.id == "required" {
			check.Blueprints = []string{"layout"}
		}
		if _, err := f.capture(ctx, f.Controller, engineer, run.id, check); err != nil {
			t.Fatal(err)
		}
	}
	f.shell(t, "echo next >config; git add config; "+commit+"; echo dirty >scratch")
	head := f.shell(t, "git rev-parse HEAD")
	c := f.restarted()
	version := f.state(t).version
	work := verificationReport(t, c, "")
	expectVerification(t, work, "Change render", head, "uncommitted", "scratch", "config", "baseline", f.base,
		"exit=2", "focused", "cat list", k.Revision, "required", "exit=7")
	frozen := verificationReport(t, c, "first")
	expectVerification(t, frozen, "Candidate first", k.Revision, "list", "same revision",
		"required", "exit=7", "Review", "Blueprints layout",
		"No exit tagged for selection")
	if strings.Contains(frozen, head) || strings.Contains(frozen, "uncommitted") {
		t.Fatal("comparison followed workspace after submission", frozen)
	}
	s := f.state(t)
	if s.version != version || s.lastReview(k) != nil || len(s.Attempts) != 3 {
		t.Fatal("inspection started work or changed the ledger")
	}
	receipt, err := c.inspect(ctx, engineer, &v1.InspectRequest{DesignId: "example", Part: "attempt", Id: "focused"})
	if err != nil || receipt.Msg.Observation.Evidence.Text != "frozen\n" {
		t.Fatal("cannot drill down from capture ID", receipt, err)
	}
}

func TestVerificationScopeAndMissingEvidence(t *testing.T) {
	f := submittedChange(t)
	s := f.state(t)
	s.Changes = append(s.Changes, &v1.Change{Commission: &v1.Commission{Id: "other"}})
	s.Candidates = append(s.Candidates, &v1.Candidate{
		Submission: &v1.Submission{Id: "outside", Changes: []string{"other"}}, Revision: f.base,
	})
	s.Attempts = append(s.Attempts,
		&v1.CommandAttempt{Id: "hidden", Subject: subject(candidateKind, "outside"), Origin: candidateCapture},
		&v1.CommandAttempt{Id: "incomplete", Subject: subject(changeKind, "render"), Origin: workspaceCapture,
			Status: &v1.ExecutionStatus{Phase: running}, Manifest: &v1.InputManifest{Revision: f.base}},
	)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	report := verificationReport(t, f.Controller, "first")
	expectVerification(t, report, "incomplete", "running", "no receipt", "No completed")
	if strings.Contains(report, "hidden") || strings.Contains(report, "outside") {
		t.Fatal("revealed another commission", report)
	}
	for _, tc := range []struct{ actor, id string }{{engineer, "outside"}, {reviewer, "first"}, {"", ""}} {
		_, err := f.inspect(t.Context(), tc.actor, &v1.InspectRequest{
			DesignId: "example", Part: "verification", Id: tc.id,
		})
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

// Compare a real capture's tracked inputs against new committed content and
// a different approved binding. Neither a command's text nor its output can
// supply an identity or a Review conclusion.
func TestVerificationManifest(t *testing.T) {
	f := submittedChange(t)
	approve := func(value string) string {
		t.Helper()
		s := f.state(t)
		r := &v1.ProjectRecipe{
			Activate: hostTools, ApprovedRevision: s.candidate("first").Revision, Inputs: []string{"list"},
			Export: []string{"TEST_VALUE"}, Bindings: map[string]string{"TEST_VALUE": value},
		}
		if err := f.controlCommands(t.Context(), s, environmentControl(r)); err != nil {
			t.Fatal(err)
		}
		if err := f.save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		return s.Environment.Version
	}
	before := approve("previous-private")
	check := &v1.Capture{Revision: "first", Argv: []string{"sh", "-c", "echo no-cases-selected"}}
	if _, err := f.capture(t.Context(), f.Controller, engineer, "narrow", check); err != nil {
		t.Fatal(err)
	}
	after := approve("current-private")
	s := f.state(t)
	buryCandidateChecks(s)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "echo new >list; git add list; "+commit)
	report := verificationReport(t, f.restarted(), "")
	expectVerification(t, report, "binding="+after, "binding changed from "+before, "tree changed",
		"changed inputs", "list", "narrow", "exit=0", "No completed", "platform=")
	if strings.Contains(report, "private") {
		t.Fatal("leaked protected environment", report)
	}
	frozen := verificationReport(t, f.restarted(), "first")
	expectVerification(t, frozen, "same revision", "same tree", "binding changed from "+before,
		"narrow", "exit=0")
}

func TestVerificationHistoryPages(t *testing.T) {
	f := submittedChange(t)
	s := f.state(t)
	s.Assignments = []*v1.Assignment{{Change: "render", Brief: &v1.Delegate{Id: "part"}}}
	for n := range brief.VerificationPage + 1 {
		s.Attempts = append(s.Attempts, &v1.CommandAttempt{
			Id: fmt.Sprintf("run-%d", n), Subject: subject(assignmentKind, "part"), Origin: workspaceCapture,
			Status: &v1.ExecutionStatus{Phase: uncertain},
		})
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	req := &v1.InspectRequest{DesignId: "example", Part: "verification"}
	page, err := f.inspect(t.Context(), engineer, req)
	if err != nil {
		t.Fatal(err)
	}
	if page.Msg.Cursor == 0 || strings.Contains(page.Msg.Diff, "run-0:") {
		t.Fatal("expected another page", page.Msg)
	}
	req.Cursor = page.Msg.Cursor
	older, err := f.inspect(t.Context(), engineer, req)
	if err != nil {
		t.Fatal(err)
	}
	expectVerification(t, older.Msg.Diff, "run-0:", "assignment part", "uncertain", "no receipt")
	if older.Msg.Cursor != 0 || strings.Contains(older.Msg.Diff, "run-1:") {
		t.Fatal("overlapping pages", older.Msg)
	}
}

// Simulate the workspace activity between a frozen check and a correction.
func buryCandidateChecks(s *state) {
	for range 3 * brief.VerificationPage {
		s.Attempts = append(s.Attempts, &v1.CommandAttempt{
			Id: fmt.Sprintf("edit-%d", len(s.Attempts)), Subject: subject(changeKind, "render"),
			Origin: workspaceCapture, Agreement: s.Generation, Status: &v1.ExecutionStatus{Phase: running},
		})
	}
}

func TestVerificationCorrection(t *testing.T) {
	f := submittedChange(t)
	ctx := t.Context()
	for _, run := range []struct{ id, script string }{
		{"check-list", "grep frozen list"}, {"check-empty", "exit 7"},
	} {
		check := &v1.Capture{Revision: "first", Argv: []string{"sh", "-c", run.script}}
		if _, err := f.capture(ctx, f.Controller, engineer, run.id, check); err != nil {
			t.Fatal(err)
		}
	}
	s := f.state(t)
	prior := s.candidate("first").Revision
	s.change("render").Candidate = ""
	buryCandidateChecks(s)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "echo fixed >render; git add render; "+commit+"; echo local >scratch")
	work := verificationReport(t, f.restarted(), "")
	expectVerification(t, work, "Earlier Candidate first", prior, "A render", "scratch", "check-list", "check-empty")

	f.shell(t, "rm scratch")
	if err := s.submit(ctx, s.invocation(engineer), &v1.Submission{Id: "second"}); err != nil {
		t.Fatal(err)
	}
	s.agreement().Publication = v1.Publication_PUBLICATION_REQUIRED
	s.Reviews = []*v1.Review{{Candidate: "second", Generation: 1, Conclusion: v1.Conclusion_CONCLUSION_ACCEPTED}}
	s.Releases = []*v1.Release{{Candidate: "second", Execution: shipper}}
	s.Invocations = append(s.Invocations, &v1.Invocation{
		Id: shipper, Role: shipper, State: running, Generation: 1, Subject: subject(releaseKind, "second"),
	})
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	c := f.restarted()
	for _, actor := range []string{engineer, shipper} {
		req := &v1.InspectRequest{DesignId: "example", Part: "verification", Id: "second"}
		out, err := c.inspect(ctx, actor, req)
		if err != nil {
			t.Fatal(err)
		}
		report := out.Msg.Diff
		expectVerification(t, report, "Earlier Candidate first", prior, s.candidate("second").Revision,
			"A render", "1 passed, 1 failed, 0 incomplete", "check-list", "grep frozen list", "passed exit=0",
			"check-empty", "failed exit=7", "No completed", fmt.Sprintf("edit-%d:", len(s.Attempts)-1), "cursor=2")
		if out.Msg.Cursor != int64(len(s.Attempts)-brief.VerificationPage) || strings.Contains(report, "edit-2:") {
			t.Fatal("lost compact history page", out.Msg)
		}
		req.Cursor = 2
		older, err := c.inspect(ctx, actor, req)
		if err != nil {
			t.Fatal(err)
		}
		expectVerification(t, older.Msg.Diff, "check-empty:", "failed exit=7", "check-list:", "passed exit=0")
	}
	_, err := c.inspect(ctx, shipper, &v1.InspectRequest{DesignId: "example", Part: "verification", Id: "first"})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("Shipper selected another Candidate: %v", err)
	}
}

func TestVerificationEarlierMissing(t *testing.T) {
	f := submittedChange(t)
	s := f.state(t)
	first := s.candidate("first")
	s.Attempts = append(s.Attempts, &v1.CommandAttempt{
		Id: "lost", Subject: subject(candidateKind, "first"), Origin: candidateCapture,
		Manifest: &v1.InputManifest{Revision: first.Revision}, Status: &v1.ExecutionStatus{Phase: uncertain},
	})
	s.Candidates = append(s.Candidates, &v1.Candidate{
		Submission: &v1.Submission{Id: "empty", Changes: []string{"render"}}, Revision: f.base, Generation: 1,
	})
	buryCandidateChecks(s)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	report := verificationReport(t, f.Controller, "")
	expectVerification(t, report, "Earlier Candidate empty", "no attempts", "A list",
		"lost", "candidate first", "uncertain", "no receipt", "manifest identity unavailable", "No completed",
		"no tracked inputs recorded", "external inputs")
	if strings.Contains(report, "exit=0") {
		t.Fatal("missing evidence treated as a success", report)
	}
}

func TestVerificationCandidatePages(t *testing.T) {
	f := submittedChange(t)
	ctx := t.Context()
	s := f.state(t)
	first := s.candidate("first")
	// A stale phase and an Observation for a different revision cannot
	// supply a passing exit. Keep the original attempt available by cursor.
	s.Attempts = append(s.Attempts, &v1.CommandAttempt{
		Id: "stale", Subject: subject(candidateKind, "first"), Origin: candidateCapture,
		Manifest: &v1.InputManifest{Revision: first.Revision}, Status: &v1.ExecutionStatus{Phase: passed},
		Agreement: 1, Ended: 2, Observation: "stale",
	})
	exit := int32(0)
	s.Observations = append(s.Observations, &v1.Observation{
		Id: "stale", Attempt: "stale", Revision: f.base, Generation: 1, ExitCode: &exit,
		Evidence: &v1.Evidence{Subject: subject(candidateKind, "first")},
	})
	buryCandidateChecks(s)
	for n := range brief.VerificationPage {
		s.Attempts = append(s.Attempts, &v1.CommandAttempt{
			Id: fmt.Sprintf("wait-%d", n), Subject: subject(candidateKind, "first"), Origin: candidateCapture,
			Agreement: 1, Status: &v1.ExecutionStatus{Phase: running},
		})
	}
	jump := int64(len(s.Attempts))
	buryCandidateChecks(s)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	report := verificationReport(t, f.Controller, "")
	expectVerification(t, report, fmt.Sprintf("0 passed, 0 failed, %d incomplete", brief.VerificationPage+1),
		"wait-0:", fmt.Sprintf("cursor=%d", jump))
	if strings.Contains(report, "stale:") {
		t.Fatal("unbounded preview", report)
	}
	if _, err := f.capture(ctx, f.Controller, engineer, "newer", &v1.Capture{Argv: []string{"true"}}); err != nil {
		t.Fatal(err)
	}
	req := &v1.InspectRequest{DesignId: "example", Part: "verification", Cursor: jump}
	page, err := f.inspect(ctx, engineer, req)
	if err != nil {
		t.Fatal(err)
	}
	expectVerification(t, page.Msg.Diff, "wait-0:", "cursor=1")
	req.Cursor = 1
	last, err := f.inspect(ctx, engineer, req)
	if err != nil {
		t.Fatal(err)
	}
	expectVerification(t, last.Msg.Diff, "stale:", "no receipt")
	if last.Msg.Cursor != 0 || strings.Contains(last.Msg.Diff, "exit=0") {
		t.Fatal("attributed another revision's exit", last.Msg)
	}
}

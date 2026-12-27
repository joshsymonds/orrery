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
		"Required verification did not establish a pass: required", "Review", "Blueprints layout",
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
		&v1.CommandAttempt{Id: "hidden", Subject: subject(candidateKind, "outside"), Origin: requiredCapture},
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
	f.shell(t, "echo new >list; git add list; "+commit)
	report := verificationReport(t, f.restarted(), "")
	expectVerification(t, report, "binding="+after, "binding changed from "+before, "tree changed",
		"changed inputs", "list", "narrow", "exit=0", "No completed", "platform=")
	if strings.Contains(report, "private") {
		t.Fatal("leaked protected environment", report)
	}
	frozen := verificationReport(t, f.restarted(), "first")
	expectVerification(t, frozen, "same revision", "same tree", "binding changed from "+before,
		"Required verification did not establish a pass: narrow")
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

package delivery

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func projectionBaseline() *state {
	s := sampleState()
	a := s.agreement()
	a.Intent, a.Constraints = "deliver unattended", "preserve settings"
	a.Publication, a.Audience = publicationRequired, "all enrolled hosts"
	a.Blueprints = []*v1.Blueprint{
		{Id: "baseline", Expected: "maintain continuity", References: []string{"PRIVATE advice"}},
	}
	d := &v1.Deliberation{
		Proposal: "PRIVATE original", Revision: "PRIVATE revision",
		Request: &v1.DesignReviewRequest{
			OwnerWords: []string{"ship it automatically"}, ReviewerProfile: "PRIVATE name",
			ProjectFacts: []*v1.ProjectExcerpt{{Path: "hosts", Quote: "nodes reboot"}},
		},
		Synthesis: &v1.DesignSynthesis{
			Summary: "PRIVATE summary", Extras: "PRIVATE extras",
			Resolutions: []*v1.DesignResolution{{Explanation: "PRIVATE argument", Reuse: "PRIVATE suggestion"}},
		},
	}
	s.Deliberations = []*v1.Deliberation{d}
	s.History = []*v1.HistoryEntry{{OperationId: d.Revision, Proposal: a, Detail: "PRIVATE detail"}}
	return s
}

func draftProjection() (*state, *v1.Invocation) {
	s := projectionBaseline()
	d := s.Deliberations[0]
	d.Generation = s.Generation
	before := &v1.AgreeRequest{
		OperationId: d.Proposal, Intent: "original intent",
		Blueprints: []*v1.Blueprint{{Id: "removed", Expected: "original task"}},
	}
	s.History = []*v1.HistoryEntry{{OperationId: d.Proposal, Proposal: before, Detail: "PRIVATE history"}}
	s.Draft = &v1.AgreeRequest{
		OperationId: d.Revision,
		Intent:      "changed intent",
		Constraints: "new limits",
		Publication: publicationRequired,
		Audience:    "two nodes",
		Blueprints: []*v1.Blueprint{
			{Id: "added", Expected: "approve every node", References: []string{"PRIVATE test"}},
		},
	}
	i := s.draftTask(s.Draft, d, scopeStage, scopeRigidity)
	i.State = running
	d.Assignments, d.ScopeReviewers = []string{i.Id}, []string{i.Id}
	return s, i
}

func candidateProjection(count int) (*state, *v1.Invocation) {
	s := projectionBaseline()
	s.Candidates = []*v1.Candidate{{Submission: &v1.Submission{Id: "k"}, Generation: 1, Revision: "head"}}
	r := &v1.Review{Candidate: "k", Generation: 1, Stage: materiality, Risk: "PRIVATE risk"}
	s.Reviews = []*v1.Review{r}
	m := s.task(r, "PRIVATE judgment", nil, nil)
	r.Stage = assessment
	a := s.task(r, "PRIVATE assessment", nil, nil)
	claims := make([]string, 0, count)
	for n := range count {
		id := fmt.Sprintf("PRIVATE-%d", count-n)
		claims = append(claims, id)
		s.Findings = append(s.Findings, &v1.Finding{Id: id, Claim: &v1.Claim{Failure: "PRIVATE claim"}})
		v := &v1.Verdict{
			Finding: id, Result: correctClaim, Expected: fmt.Sprintf("obligation %d", n+1),
			Evidence: "PRIVATE evidence", Change: "PRIVATE route", Rating: &v1.ReviewRating{Impact: 3},
		}
		if n == 0 {
			m.Verdicts = append(m.Verdicts, &v1.Verdict{Finding: id, Result: observeClaim, Evidence: "PRIVATE probe"})
			a.Verdicts = append(a.Verdicts, v)
		} else {
			m.Verdicts = append(m.Verdicts, v)
		}
	}
	m.Verdicts = append(m.Verdicts, &v1.Verdict{Finding: "unassigned", Result: correctClaim, Expected: "PRIVATE extra"})
	r.Stage = scopeStage
	peer := s.task(r, scopeRigidity, nil, claims)
	peer.Expectations = "PRIVATE sibling"
	peer.ScopeReport = &v1.ScopeReport{Concerns: []*v1.ScopeConcern{{Basis: "PRIVATE basis"}}}
	for _, id := range r.Assignments {
		call := s.invocation(id)
		call.State, call.Status, call.Summary, call.ReviewTask.Sealed = ended, done, "PRIVATE summary", 1
	}
	s.task(r, scopeConformance, nil, claims)
	i := s.invocation(r.Assignments[len(r.Assignments)-1])
	i.State = running
	return s, i
}

func TestScopeProjectionPrompt(t *testing.T) {
	for _, draft := range []bool{true, false} {
		s, i := draftProjection()
		if !draft {
			s, i = candidateProjection(2)
			s.Deliberations = append(s.Deliberations, &v1.Deliberation{
				Generation: 1, Request: &v1.DesignReviewRequest{OwnerWords: []string{"PRIVATE pending amendment"}},
			})
		}
		p, err := s.reviewPrompt(t.Context(), i)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{i.ReviewTask.Scope, "delivery_act", "expectations", "delivery_inspect",
			"comparison", "cursor", "scopeReport", "counterexample", "deliver unattended", "preserve settings",
			"maintain continuity", "all enrolled hosts", "ship it automatically", "nodes reboot"} {
			if !strings.Contains(p, want) {
				t.Errorf("draft=%t, prompt missing %q", draft, want)
			}
		}
		for _, denied := range []string{"PRIVATE", "original intent", "changed intent", "approve every node", "obligation 1"} {
			if strings.Contains(p, denied) {
				t.Errorf("draft=%t, leaked %q in prompt", draft, denied)
			}
		}
	}
}

func projectionExpectation(text string) *v1.ActRequest {
	return &v1.ActRequest{Action: &v1.ActRequest_Expectations{Expectations: text}}
}

func projectionReport(concerns ...*v1.ScopeConcern) *v1.ActRequest {
	return &v1.ActRequest{Action: &v1.ActRequest_ScopeReport{ScopeReport: &v1.ScopeReport{Concerns: concerns}}}
}

func TestScopeProjectionAccess(t *testing.T) {
	y := &yard{t: t, repo: t.TempDir()}
	y.git("init", "-q")
	y.git("config", "user.name", "Example")
	y.git("config", "user.email", "author@example.test")
	y.git("commit", "--allow-empty", "-qm", "base")
	base := y.git("rev-parse", "HEAD")
	y.write("hosts", "frozen content\n")
	y.git("add", "hosts")
	y.git("commit", "-qm", "head")
	head := y.git("rev-parse", "HEAD")
	c := new(Controller)
	for _, draft := range []bool{true, false} {
		s, i := draftProjection()
		if draft {
			s.Draft.Repository, i.Base = y.repo, head
		} else {
			s, i = candidateProjection(2)
			s.agreement().Repository = y.repo
			s.Candidates[0].Submission.Base, s.Candidates[0].Revision = base, head
		}
		checkReads := func(ready bool) {
			t.Helper()
			for _, part := range strings.Fields("agreement request work findings history observations deliberation notes diff verification") {
				for _, id := range []string{"", "k", "PRIVATE-2"} {
					req := &v1.InspectRequest{Part: part, Id: id}
					res, err := c.view(t.Context(), s, i.Id, req)
					if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
						t.Errorf("draft=%t ready=%t allowed %v: %v", draft, ready, req, err)
					}
				}
			}
			reads := map[string]string{
				"source":     "hosts",
				"search":     "frozen",
				"patch":      "hosts",
				"files":      "",
				"comparison": "",
			}
			for part, id := range reads {
				res, err := c.view(t.Context(), s, i.Id, &v1.InspectRequest{Part: part, Id: id})
				if ready && (!draft || part == "comparison") {
					if err != nil || res.Msg.Diff == "" {
						t.Errorf("missing %s: %v", part, err)
					}
				} else if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Errorf("draft=%t ready=%t allowed %s: %v", draft, ready, part, err)
				}
			}
		}
		checkReads(false)
		if err := c.reviewAction(t.Context(), s, i, projectionExpectation("independent view"), nil); err != nil {
			t.Fatal(err)
		}
		checkReads(true)
		i.ReviewTask.Sealed = 1
		checkReads(false)
	}
}

func TestScopeProjectionLedger(t *testing.T) {
	const size = 550
	s, i := candidateProjection(size)
	i.ReviewTask.Expectations = "independent view"
	c := new(Controller)
	req := &v1.InspectRequest{Part: "comparison"}
	var count, pages int
	for {
		res, err := c.view(t.Context(), s, i.Id, req)
		if err != nil {
			t.Fatal(err)
		}
		page := res.Msg
		if strings.Contains(page.String(), "PRIVATE") || strings.Contains(page.Diff, "rating") ||
			len(page.Diff) > 16<<10 {
			t.Fatalf("unexpected comparison data in %d byte page", len(page.Diff))
		}
		var rows []struct{ Subject, Expected string }
		if err := json.Unmarshal([]byte(page.Diff), &rows); err != nil || len(rows) == 0 {
			t.Fatal("comparison", err)
		}
		pages++
		for _, row := range rows {
			count++
			if row.Subject != strconv.Itoa(count) || row.Expected != fmt.Sprintf("obligation %d", count) {
				t.Fatalf("row %d got %+v", count, row)
			}
		}
		if page.Cursor == 0 {
			break
		}
		if page.Cursor <= req.Cursor {
			t.Fatal("cursor did not advance")
		}
		req.Cursor = page.Cursor
	}
	if count != size || pages < 2 {
		t.Fatalf("read %d of %d in %d pages", count, size, pages)
	}
	for _, bad := range []*v1.InspectRequest{
		{Part: "comparison", Cursor: -1}, {Part: "comparison", Cursor: 1 << 62}, {Part: "comparison", Id: "PRIVATE-1"},
	} {
		if _, err := c.view(t.Context(), s, i.Id, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestScopeProjectionDraft(t *testing.T) {
	s, i := draftProjection()
	s.Generation, i.Generation, s.deliberation().Generation = 0, 0, 0
	s.Execution, s.Agreements = paused, nil
	p, err := s.reviewPrompt(t.Context(), i)
	if err != nil || !strings.Contains(p, "ship it automatically") || strings.Contains(p, "PRIVATE") {
		t.Error("initial draft prompt", err)
	}
	c := new(Controller)
	for _, action := range []*v1.ActRequest{projectionExpectation("preserve autonomy"), projectionReport()} {
		if !recordsDuringPause(action) {
			t.Errorf("initial draft cannot record %T", action.Action)
		}
	}
	if err := c.reviewAction(t.Context(), s, i, projectionExpectation("preserve autonomy"), nil); err != nil {
		t.Fatal(err)
	}
	res, err := c.view(t.Context(), s, i.Id, &v1.InspectRequest{Part: "comparison"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"before", "original intent", "removed", "original task", "after", "changed intent",
		"new limits", "two nodes", "PUBLICATION_REQUIRED", "added", "approve every node", "@design"} {
		if !strings.Contains(res.Msg.Diff, want) {
			t.Errorf("missing %q in %s", want, res.Msg.Diff)
		}
	}
	if !json.Valid([]byte(res.Msg.Diff)) || strings.Contains(res.Msg.String(), "PRIVATE") {
		t.Error(res.Msg)
	}
}

func TestScopeProjectionReport(t *testing.T) {
	c := new(Controller)
	for _, draft := range []bool{true, false} {
		s, i := draftProjection()
		subjects := []string{"removed", "added", "@design"}
		invalid := []string{"baseline", "1", "unknown"}
		if !draft {
			s, i = candidateProjection(2)
			subjects = []string{"1", "2"}
			invalid = []string{"PRIVATE-2", "@design", "0", "3", "01", "+1", " 1"}
		}
		act := func(m *v1.ActRequest) error { return c.reviewAction(t.Context(), s, i, m, nil) }
		task := i.ReviewTask
		long := strings.Repeat("x", maxClaimBytes+1)
		if act(projectionReport()) == nil || act(projectionExpectation(" ")) == nil ||
			act(projectionExpectation(long)) == nil {
			t.Fatal("accepted premature report or invalid baseline")
		}
		if err := act(projectionExpectation("autonomy")); err != nil {
			t.Fatal(err)
		}
		if act(projectionExpectation("revised")) == nil || task.Expectations != "autonomy" {
			t.Fatal("replaced independent baseline")
		}
		concern := &v1.ScopeConcern{
			Subjects:       subjects,
			Basis:          "owner asked for autonomy",
			Counterexample: "no operator online",
		}
		for _, bad := range invalid {
			item := proto.CloneOf(concern)
			item.Subjects = []string{subjects[0], bad}
			if act(projectionReport(concern, item)) == nil || task.ScopeReport != nil {
				t.Errorf("accepted invalid subject %q", bad)
			}
		}
		for _, bad := range []*v1.ScopeConcern{
			nil, {Basis: "a", Counterexample: "b"}, {Subjects: subjects, Basis: "a"},
			{Subjects: subjects, Basis: " ", Counterexample: "b"}, {Subjects: subjects, Basis: "a", Counterexample: long},
			{Subjects: []string{subjects[0], subjects[0]}, Basis: "a", Counterexample: "b"},
		} {
			if act(projectionReport(bad)) == nil || task.ScopeReport != nil {
				t.Errorf("accepted invalid concern %v", bad)
			}
		}
		if act(&v1.ActRequest{Action: &v1.ActRequest_Capture{Capture: &v1.Capture{}}}) == nil {
			t.Fatal("allowed capture")
		}
		m := projectionReport(concern)
		if err := act(
			m,
		); err != nil || !proto.Equal(task.ScopeReport, m.GetScopeReport()) ||
			act(projectionReport()) == nil {
			t.Fatal("expected one cumulative report", err)
		}
	}
	s, i := candidateProjection(1)
	i.ReviewTask.Expectations = "unattended"
	if err := c.reviewAction(
		t.Context(),
		s,
		i,
		projectionReport(),
		nil,
	); err != nil ||
		i.ReviewTask.ScopeReport == nil {
		t.Fatal("missing explicit zero concerns", err)
	}
}

func TestScopeProjectionMissingCommitment(t *testing.T) {
	s, i := candidateProjection(2)
	i.ReviewTask.Expectations = "verified"
	m := s.invocation(s.reviewFor(i).Assignments[0]).ReviewTask
	m.Verdicts[1].Expected = ""
	c := new(Controller)
	if res, err := c.view(t.Context(), s, i.Id, &v1.InspectRequest{Part: "comparison"}); err == nil || res != nil ||
		strings.Contains(err.Error(), "PRIVATE") {
		t.Errorf("revealed partial comparison or private details: %v", err)
	}
	if err := c.reviewAction(t.Context(), s, i, projectionReport(), nil); err == nil {
		t.Fatal("accepted an incomplete ledger")
	}
}

func TestScopeProjectionManyExamplesOnOneBlueprint(t *testing.T) {
	s, i := draftProjection()
	i.ReviewTask.Expectations = "unattended delivery"
	const subject = "added"
	examples := strings.Repeat("Acceptance: deliver to 東京 without an extra click.\n", 550)
	s.Draft.Blueprints[0].Expected = examples
	req := &v1.InspectRequest{Part: "comparison"}
	var seen strings.Builder
	for {
		out := new(v1.InspectResponse)
		if err := s.scopeComparison(i, req, out); err != nil {
			t.Fatal(err)
		}
		if len(out.Diff) > 16<<10 {
			t.Fatalf("one Blueprint defeated paging with a %d-byte page", len(out.Diff))
		}
		var rows []scopeCommitment
		if err := json.Unmarshal([]byte(out.Diff), &rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Subject == subject && r.Side == "after" {
				seen.WriteString(r.Expected)
			}
		}
		if out.Cursor == 0 {
			break
		}
		if out.Cursor <= req.Cursor {
			t.Fatal("cursor stalled")
		}
		req.Cursor = out.Cursor
	}
	if seen.String() != examples {
		t.Fatal("lost or reordered acceptance examples")
	}
}

func TestScopeRequestTracksPublication(t *testing.T) {
	s, i := candidateProjection(1)
	a := proto.CloneOf(s.agreement())
	a.Audience = "different audience"
	s.Agreements[0] = a
	if s.scopeRequest(i.ReviewTask) != nil {
		t.Fatal("imported owner excerpts from an unrelated proposal")
	}
}

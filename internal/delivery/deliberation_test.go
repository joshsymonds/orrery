package delivery

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestDraftAlongsideAgreement(t *testing.T) {
	s, _ := blockedCorrection()
	s.Execution = active
	s.agreement().AuthorizeWork = true
	d := &v1.Deliberation{
		Generation: s.Generation,
		Proposal:   "proposal",
		Request:    &v1.DesignReviewRequest{ReviewerProfile: "chosen"},
	}
	s.Deliberations = []*v1.Deliberation{d}
	s.Draft = &v1.AgreeRequest{OperationId: d.Proposal, Base: "draft-base", Repository: "/project"}
	// Design and Candidate IDs live in different namespaces.
	s.id = "new"
	current := s.enqueue(reviewer, "candidate", "new", subject(candidateKind, s.id))
	current.State = running
	before := proto.CloneOf(s.agreement())
	i := s.draftTask(s.Draft, d, discovery, journeysScope)
	i.State = running
	d.Assignments = []string{i.Id}
	if !s.authorized(i) || i.Profile != "chosen" || i.Base != "draft-base" || !s.pendingReview(d) {
		t.Fatal(i)
	}
	// A Design reviewer has no Candidate and cannot delay delivery of the existing agreement.
	if !s.authorized(current) {
		t.Fatal("Design Review displaced Candidate Review with the same ID")
	}
	if !s.accountedExecution(&v1.Fulfillment{}, i) {
		t.Fatal("draft blocked current agreement")
	}
	if err := s.execution(paused); err != nil || s.authorized(i) {
		t.Fatal("explicit pause", err)
	}
	if err := s.execution(active); err != nil || !s.authorized(i) {
		t.Fatal("resume", err)
	}
	s.Draft = &v1.AgreeRequest{OperationId: "edited"}
	if s.authorized(i) || s.pendingReview(d) {
		t.Fatal("edit retained stale authority")
	}
	c := &Controller{now: time.Now}
	m := &v1.ActRequest{OperationId: "late", Action: &v1.ActRequest_Finding{Finding: &v1.Evidence{Text: "too late"}}}
	if err := c.reviewAction(t.Context(), s, i, m, new(v1.ActResponse)); err == nil || len(d.Findings) != 0 {
		t.Fatal("late callback", err)
	}
	if err := c.reviewDraft(t.Context(), s, "", s.Draft, &v1.DesignSubmission{Review: d.Request}); err == nil {
		t.Fatal("edit restarted Discovery")
	}
	if !proto.Equal(before, s.agreement()) {
		t.Fatal("agreement changed")
	}
}

func TestDeliberationSealsPartialWork(t *testing.T) {
	s := &state{Design: &v1.Design{Draft: &v1.AgreeRequest{OperationId: "draft"}, Execution: paused}}
	d := &v1.Deliberation{Proposal: "draft", Request: &v1.DesignReviewRequest{}}
	s.Deliberations = []*v1.Deliberation{d}
	i := s.draftTask(s.Draft, d, discovery, "steelman")
	d.Assignments = []string{i.Id}
	i.State = running
	c := &Controller{now: time.Now}
	for _, text := range []string{"alternative", "rejected", "deferred"} {
		m := &v1.ActRequest{OperationId: text, Action: &v1.ActRequest_Finding{Finding: &v1.Evidence{Text: text}}}
		if err := c.reviewAction(t.Context(), s, i, m, new(v1.ActResponse)); err != nil {
			t.Fatal(err)
		}
	}
	a := &v1.AgreeRequest{OperationId: "revised"}
	in := &v1.DesignSynthesis{Summary: "A real choice", Resolutions: []*v1.DesignResolution{
		{Finding: "alternative", Result: "open"},
		{Finding: "rejected", Result: "reject", Explanation: "already supported"},
		{Finding: "deferred", Result: "defer", Explanation: "only for a later edition"},
	}}
	if s.synthesize(a, in) == nil {
		t.Fatal("sealed while still running")
	}
	i.State, i.Fault, i.ReviewTask.Sealed = ended, "malformed return", 1
	if s.retry(i.Id) == nil {
		t.Fatal("restarted failed Discovery")
	}
	for _, edit := range []func(*v1.DesignSynthesis){
		func(x *v1.DesignSynthesis) { x.Resolutions = x.Resolutions[:2] },
		func(x *v1.DesignSynthesis) { x.Resolutions[1].Explanation = "" },
		func(x *v1.DesignSynthesis) { x.Resolutions[2].Explanation = "" },
		func(x *v1.DesignSynthesis) { x.Resolutions[1].Finding = "alternative" },
		func(x *v1.DesignSynthesis) {
			x.Resolutions[0].Result = "adopt"
			x.Resolutions[0].Reuse = "missing blueprint"
		},
	} {
		x := proto.CloneOf(in)
		edit(x)
		if s.synthesize(a, x) == nil {
			t.Fatal("accepted incomplete synthesis", x)
		}
	}
	if err := s.synthesize(a, in); err != nil {
		t.Fatal(err)
	}
	s.Draft = a
	// A pre-upgrade Closure must still finish against the original selection.
	d.Synthesis.Closure = true
	closeTask := s.draftTask(a, d, closure, "revision")
	closeTask.ReviewTask.Claims = []string{"alternative"}
	d.Closure = closeTask.Id
	if !s.pendingReview(d) || !s.authorized(closeTask) {
		t.Fatal("lost historical Closure")
	}
	prompt := s.draftPrompt(closeTask)
	if !strings.Contains(prompt, "alternative") || strings.Contains(prompt, "Check rejected") ||
		strings.Contains(prompt, "Check deferred") {
		t.Fatal(prompt)
	}
	closeTask.State, closeTask.Status = ended, blocked
	if s.synthesize(a, in) == nil || s.retry(d.Closure) == nil || len(s.Invocations) != 2 {
		t.Fatal("adverse closure created more work")
	}
	s.Execution = withdrawn
	if s.authorized(closeTask) || s.responsible(closeTask) {
		t.Fatal("withdrawn")
	}
}

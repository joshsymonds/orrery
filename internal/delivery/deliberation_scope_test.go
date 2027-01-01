package delivery

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestDraftScopeCommission(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*v1.AgreeRequest, *v1.DesignSynthesis)
		want bool
	}{
		{"summary only", func(_ *v1.AgreeRequest, _ *v1.DesignSynthesis) {}, false},
		{"reuse only", func(_ *v1.AgreeRequest, in *v1.DesignSynthesis) {
			in.Resolutions[0].Reuse = "extend a fixture"
		}, false},
		{"explicit closure", func(_ *v1.AgreeRequest, in *v1.DesignSynthesis) { in.Closure = true }, true},
		{"intent", func(a *v1.AgreeRequest, _ *v1.DesignSynthesis) { a.Intent = "Manual deployment" }, true},
		{"constraint", func(a *v1.AgreeRequest, _ *v1.DesignSynthesis) { a.Constraints = "Approve every host" }, true},
		{"audience", func(a *v1.AgreeRequest, _ *v1.DesignSynthesis) { a.Audience = "All hosts" }, true},
		{"publication", func(a *v1.AgreeRequest, _ *v1.DesignSynthesis) { a.Publication = acceptanceOnly }, true},
		{"blueprint", func(a *v1.AgreeRequest, _ *v1.DesignSynthesis) { a.Blueprints[0].Expected = "Ask" }, true},
		{"example", func(_ *v1.AgreeRequest, in *v1.DesignSynthesis) {
			in.Resolutions[0].Acceptance = "Survives restart"
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &v1.Deliberation{
				Proposal: "original", Request: &v1.DesignReviewRequest{ReviewerProfile: "chosen"},
				Findings: []*v1.Finding{{Id: "restart"}},
			}
			s := &state{Design: &v1.Design{
				Draft: &v1.AgreeRequest{
					OperationId: d.Proposal, Base: "base", Intent: "Deploy unattended",
					Blueprints: []*v1.Blueprint{{Id: "deploy", Expected: "No prompts"}},
				},
				Execution: paused, Deliberations: []*v1.Deliberation{d},
			}}
			a := proto.CloneOf(s.Draft)
			a.OperationId = "revised"
			in := &v1.DesignSynthesis{Summary: "Revisited restart", Resolutions: []*v1.DesignResolution{
				{Finding: "restart", Result: "adopt", Explanation: "Handled", Blueprint: "deploy"},
			}}
			tc.edit(a, in)
			if err := s.synthesize(a, in); err != nil {
				t.Fatal(err)
			}
			s.Draft = a
			if d.Closure != "" || s.pendingReview(d) != tc.want || len(s.Invocations) != len(d.ScopeReviewers) {
				t.Fatal("unexpected Review", d, s.Invocations)
			}
			if tc.want {
				checkDraftPair(t, s)
			} else if len(s.Invocations) != 0 {
				t.Fatal(s.Invocations)
			}
		})
	}
}

func checkDraftPair(t *testing.T, s *state) {
	t.Helper()
	d := s.deliberation()
	want := map[string]bool{scopeRigidity: true, scopeConformance: true}
	for _, id := range d.ScopeReviewers {
		i := s.invocation(id)
		task := i.GetReviewTask()
		if !want[task.GetScope()] || task.Stage != scopeStage || task.Draft != d.Revision ||
			i.State != queued || i.Role != reviewer || i.Profile != d.Request.ReviewerProfile ||
			i.Base != s.Draft.Base || !s.authorized(i) {
			t.Fatal(i)
		}
		delete(want, task.Scope)
	}
	if len(want) != 0 {
		t.Fatal("missing reviewers", want)
	}
}

func TestDraftScopePause(t *testing.T) {
	s := sampleState()
	s.agreement().AuthorizeWork = true
	s.Draft = &v1.AgreeRequest{OperationId: "proposal", Base: "base"}
	d := &v1.Deliberation{
		Generation: s.Generation, Proposal: s.Draft.OperationId,
		Request: &v1.DesignReviewRequest{ReviewerProfile: "chosen"},
	}
	s.Deliberations = []*v1.Deliberation{d}
	a := proto.CloneOf(s.Draft)
	a.OperationId, a.Intent = "revision", "Deploy unattended"
	if err := s.synthesize(a, &v1.DesignSynthesis{Summary: "Unattended"}); err != nil {
		t.Fatal(err)
	}
	s.Draft = a
	checkDraftPair(t, s)
	first, second := s.invocation(d.ScopeReviewers[0]), s.invocation(d.ScopeReviewers[1])
	sealScopeReport(first)
	first.Status = blocked
	sealScopeReport(second)
	if err := s.execution(paused); err != nil || s.authorized(first) || s.retryDraftScope() == nil {
		t.Fatal("paused Design authorized scope Review", err)
	}
	if err := s.execution(active); err != nil {
		t.Fatal(err)
	}
	if err := s.retryDraftScope(); err != nil || s.authorized(first) || d.ScopeReviewers[1] != second.Id {
		t.Fatal("failed to replace only blocked Reviewer on resume", d, err)
	}
}

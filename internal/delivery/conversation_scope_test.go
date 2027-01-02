package delivery

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func scopeDraft(t *testing.T) (*yard, *v1.DesignSubmission) {
	t.Helper()
	return synthesizedDraft(t, "Review the deletion of the dead machinery and start.", false,
		&v1.DesignSynthesis{Summary: "Remove the old reader.", Closure: true})
}

func sealScopeReport(i *v1.Invocation, concerns ...*v1.ScopeConcern) {
	i.State, i.Status, i.Summary = ended, done, "private summary"
	i.ReviewTask.Sealed = 1
	i.ReviewTask.Expectations = "private expectations"
	i.ReviewTask.ScopeReport = &v1.ScopeReport{Concerns: concerns}
}

func TestDraftScopeResubmittedTerms(t *testing.T) {
	y, start := scopeDraft(t)
	r := y.publicationProposal()
	r.OperationId, r.ExpectedDraft = "terms", start.ExpectedDraft
	r.OwnerInstruction, r.Decision = start.OwnerInstruction, draftDecision
	r.Publication, r.Audience = publicationRequired, "every host"
	if _, err := y.recordDecision(r); err == nil {
		t.Fatal("resubmitting the reviewed behavior with different publication terms bypassed pending Review")
	} else if !strings.Contains(err.Error(), "await both scope reports") {
		t.Fatal(err)
	}
}

func TestDraftScopeJoin(t *testing.T) {
	y, start := scopeDraft(t)
	y.edit(start.DesignId, func(s *state) {
		ids := s.deliberation().ScopeReviewers
		sealScopeReport(s.invocation(ids[0]), &v1.ScopeConcern{
			Subjects: []string{"empty", "@design"}, Basis: "private concern", Counterexample: "private example",
		})
		second := s.invocation(ids[1])
		sealScopeReport(second)
		second.State, second.ReviewTask.Sealed = running, 0
	})
	y.Controller = y.restarted()
	s := y.state(start.DesignId)
	if _, err := s.deliberationView(nil, &v1.InspectRequest{Await: true}); !errors.Is(err, errAwait) {
		t.Errorf("partial pair finished await: %v", err)
	}
	view, err := s.deliberationView(nil, &v1.InspectRequest{})
	if err != nil || strings.Contains(view.Msg.String(), "private") {
		t.Fatal("leaked an independent report", view, err)
	}
	terms := proto.CloneOf(start)
	terms.Decision, terms.Publication = draftDecision, publicationRequired
	if _, failure := y.recordDecision(terms); failure == nil {
		t.Fatal("publication alone released the reviewed commitments")
	}
	for _, decision := range []v1.DesignDecision{agreeDecision, startDecision, draftDecision} {
		m := proto.CloneOf(start)
		m.Decision = decision
		if _, failure := y.recordDecision(m); failure == nil {
			t.Fatalf("%s bypassed pending scope Review", decision)
		}
		m.ScopeResolution = "Premature."
		if _, failure := y.recordDecision(m); failure == nil {
			t.Fatalf("%s resolved unfinished Review", decision)
		}
	}
	y.edit(start.DesignId, func(s *state) {
		sealScopeReport(s.invocation(s.deliberation().ScopeReviewers[1]))
	})
	s = y.state(start.DesignId)
	view, err = s.deliberationView(nil, &v1.InspectRequest{Await: true, Id: s.deliberation().Proposal})
	if err != nil || !strings.Contains(view.Msg.String(), "private concern") ||
		len(view.Msg.Design.Invocations) != len(s.deliberation().Assignments)+2 {
		t.Fatal("missing joined reports", view, err)
	}
	for _, resolution := range []string{"", "  "} {
		start.ScopeResolution = resolution
		if _, failure := y.recordDecision(start); failure == nil {
			t.Fatal("unresolved concerns authorized START")
		}
	}
	start.ScopeResolution = "Keep the empty example. No extra constraint."
	if got, failure := y.recordDecision(start); failure != nil || got.Execution != active {
		t.Fatal(got, failure)
	}
	if got := y.state(start.DesignId).Deliberations[0].ScopeResolution; got != start.ScopeResolution {
		t.Fatal("lost Director resolution", got)
	}
}

func TestDraftScopeResolution(t *testing.T) {
	for _, decision := range []v1.DesignDecision{draftDecision, agreeDecision} {
		t.Run(decision.String(), func(t *testing.T) {
			y, start := scopeDraft(t)
			y.edit(start.DesignId, func(s *state) {
				ids := s.deliberation().ScopeReviewers
				sealScopeReport(s.invocation(ids[0]))
				sealScopeReport(s.invocation(ids[1]), &v1.ScopeConcern{
					Subjects: []string{"empty"}, Basis: "Intent", Counterexample: "Missing empty case",
				})
			})
			before := y.state(start.DesignId)
			m := proto.CloneOf(start)
			m.Decision, m.OperationId = decision, "resolve"
			if _, err := y.recordDecision(m); err == nil {
				t.Fatal("accepted unresolved Review")
			}
			m.ScopeResolution = "Clarified the empty case."
			m.Intent, m.Repository, m.Base = before.Draft.Intent, before.Draft.Repository, before.Draft.Base
			m.Blueprints = []*v1.Blueprint{{Id: "empty", Expected: "Print an empty array"}}
			if _, err := y.recordDecision(m); err != nil {
				t.Fatal(err)
			}
			y.Controller = y.restarted()
			s := y.state(m.DesignId)
			d := s.Deliberations[0]
			if d.ScopeResolution != m.ScopeResolution || d.Revision != start.ExpectedDraft ||
				len(before.Invocations) != len(s.Invocations) || s.Execution != paused {
				t.Fatal("resolution changed Review or authority", d, s.Execution)
			}
			if decision == draftDecision {
				start.ExpectedDraft = m.OperationId
				if _, err := y.recordDecision(start); err != nil {
					t.Fatal(err)
				}
			}
			if got := y.state(m.DesignId).agreement().Blueprints[0]; !proto.Equal(got, m.Blueprints[0]) {
				t.Fatal(got)
			}
		})
	}
}

func TestDraftScopeRetry(t *testing.T) {
	y, start := scopeDraft(t)
	retry := proto.CloneOf(start)
	retry.Decision, retry.OperationId, retry.RetryScope = draftDecision, "retry", true
	if _, err := y.recordDecision(retry); err == nil {
		t.Fatal("retried pending scope Review")
	}
	y.edit(start.DesignId, func(s *state) {
		ids := s.deliberation().ScopeReviewers
		sealScopeReport(s.invocation(ids[0]))
		failed := s.invocation(ids[1])
		sealScopeReport(failed)
		failed.ReviewTask.ScopeReport = nil
	})
	y.Controller = y.restarted()
	before := y.state(start.DesignId)
	ids := before.deliberation().ScopeReviewers
	view, err := before.deliberationView(nil, &v1.InspectRequest{Await: true})
	if err != nil || strings.Contains(view.Msg.String(), "private") {
		t.Fatal("interruption leaked a sibling report or hung await", view, err)
	}
	if _, failure := y.recordDecision(start); failure == nil {
		t.Fatal("missing report allowed START")
	}
	got, err := y.recordDecision(retry)
	if err != nil {
		t.Fatal("retry missing report", err)
	}
	if replay, failure := y.recordDecision(retry); failure != nil || !proto.Equal(got, replay) {
		t.Fatal("retry replay", replay, failure)
	}
	y.Controller = y.restarted()
	s := y.state(start.DesignId)
	d := s.deliberation()
	if !proto.Equal(s.Draft, before.Draft) || d.Revision != start.ExpectedDraft ||
		len(d.ScopeReviewers) != 2 || d.ScopeReviewers[0] != ids[0] || len(s.Invocations) != len(before.Invocations)+1 {
		t.Fatal("changed frozen revision or repeated successful work", s.Draft, d)
	}
	for _, id := range ids {
		if !proto.Equal(s.invocation(id), before.invocation(id)) {
			t.Fatal("overwrote prior work", id)
		}
	}
	next := s.invocation(d.ScopeReviewers[1])
	if next.State != queued || !s.authorized(next) || s.authorized(s.invocation(ids[1])) ||
		next.ReviewTask.Draft != d.Revision || next.ReviewTask.Scope != scopeConformance ||
		next.ReviewTask.Expectations != "" || next.ReviewTask.Sealed != 0 || next.Base != s.Draft.Base {
		t.Fatal("wrong retry", next)
	}
	retry.OperationId = "again"
	if _, failure := y.recordDecision(retry); failure == nil {
		t.Fatal("duplicated pending retry")
	}
	y.edit(start.DesignId, func(s *state) { sealScopeReport(s.invocation(next.Id)) })
	if _, failure := y.recordDecision(retry); failure == nil {
		t.Fatal("retried complete reports")
	}
	if result, failure := y.recordDecision(start); failure != nil || result.Execution != active {
		t.Fatal("two explicit empty reports should allow START", result, failure)
	}
}

func TestDraftScopeReplacement(t *testing.T) {
	y, start := scopeDraft(t)
	y.edit(start.DesignId, func(s *state) {
		for _, id := range s.deliberation().ScopeReviewers {
			i := s.invocation(id)
			i.State, i.Fault, i.ReviewTask.Sealed = ended, "interrupted", 1
		}
	})
	retry := proto.CloneOf(start)
	retry.Decision, retry.RetryScope = draftDecision, true
	for _, change := range []func(*v1.DesignSubmission){
		func(m *v1.DesignSubmission) { m.Decision = agreeDecision },
		func(m *v1.DesignSubmission) { m.Intent = "Overwrite" },
		func(m *v1.DesignSubmission) { m.Audience = "Everyone" },
		func(m *v1.DesignSubmission) { m.ScopeResolution = "Skip" },
		func(m *v1.DesignSubmission) { m.Synthesis = &v1.DesignSynthesis{Summary: "Again"} },
		func(m *v1.DesignSubmission) { m.OwnerInstruction = "Fabricated." },
	} {
		m := proto.CloneOf(retry)
		change(m)
		if _, err := y.recordDecision(m); err == nil {
			t.Fatal("invalid retry", m)
		}
	}
	retry.OperationId = "retry-both"
	if _, err := y.recordDecision(retry); err != nil {
		t.Fatal(err)
	}
	before := y.state(start.DesignId)
	replacement := y.publicationProposal()
	replacement.Decision, replacement.OperationId, replacement.ExpectedDraft = draftDecision, "direct", start.ExpectedDraft
	replacement.OwnerInstruction = start.OwnerInstruction
	replacement.Intent, replacement.Publication, replacement.Audience = "Replacement", acceptanceOnly, ""
	if _, err := y.recordDecision(replacement); err != nil {
		t.Fatal(err)
	}
	s := y.state(start.DesignId)
	if !proto.Equal(s.deliberation(), before.deliberation()) || s.pendingReview(s.deliberation()) {
		t.Fatal("direct draft changed or retained pending Review")
	}
	for _, id := range before.deliberation().ScopeReviewers {
		if before.invocation(id).State != queued || s.authorized(s.invocation(id)) {
			t.Fatal("stale scope still authorized", id)
		}
	}
	retry.ExpectedDraft, retry.OperationId = replacement.OperationId, "late"
	if _, err := y.recordDecision(retry); err == nil {
		t.Fatal("retried superseded draft")
	}
	start.ExpectedDraft = replacement.OperationId
	start.ScopeResolution = "Late"
	if _, err := y.recordDecision(start); err == nil {
		t.Fatal("resolved superseded concerns")
	}
	start.ScopeResolution = ""
	if _, err := y.recordDecision(start); err != nil {
		t.Fatal("could not start replacement", err)
	}
}

package delivery

import (
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func draftScopes() []string { return []string{scopeRigidity, scopeConformance} }

func (s *state) currentDraftScope(d *v1.Deliberation) bool {
	return len(d.GetScopeReviewers()) != 0 && d.Revision == s.Draft.GetOperationId()
}

func (s *state) retryDraftScope() error {
	d := s.deliberation()
	if !s.currentDraftScope(d) || s.reviewHeld() || s.closed() {
		return stale("retry an interrupted scope Review on the current, unpaused draft")
	}
	retried := false
	for n, id := range d.ScopeReviewers {
		i := s.invocation(id)
		if i.GetState() != ended || !s.authorized(i) || completeTask(i) {
			continue
		}
		next := s.draftTask(s.Draft, d, scopeStage, i.ReviewTask.Scope)
		d.ScopeReviewers[n] = next.Id
		retried = true
	}
	if !retried {
		return stale("no interrupted scope Reviewer to retry. Inspect deliberation")
	}
	return nil
}

// A successful summary alone cannot stand in for either independent report.
func (s *state) joinedDraftScope(d *v1.Deliberation) bool {
	scopes := draftScopes()
	if len(d.ScopeReviewers) != len(scopes) {
		return false
	}
	for n, id := range d.ScopeReviewers {
		i := s.invocation(id)
		t := i.GetReviewTask()
		if t.GetStage() != scopeStage || t.Scope != scopes[n] || t.Draft != d.Revision ||
			i.Generation != d.Generation || !completeTask(i) {
			return false
		}
	}
	return true
}

func (s *state) resolveDraftScope(m *v1.DesignSubmission, a *v1.AgreeRequest) error {
	d := s.deliberation()
	if !s.currentDraftScope(d) {
		if m.ScopeResolution != "" {
			return stale("resolve scope concerns on the current reviewed draft")
		}
		return nil
	}
	// A distinct direct draft supersedes Review. Reusing the reviewed
	// content, even with new publication terms, still requires the reports.
	if m.Decision == draftDecision && m.Intent != "" && m.ScopeResolution == "" &&
		(a.Repository != s.Draft.Repository || a.Base != s.Draft.Base || !sameDraftContent(s.Draft, a)) {
		return nil
	}
	if !s.joinedDraftScope(d) {
		return stale("await both scope reports in deliberation or use retryScope for interrupted work")
	}
	concerns := slices.ContainsFunc(d.ScopeReviewers, func(id string) bool {
		return len(s.invocation(id).ReviewTask.ScopeReport.Concerns) != 0
	})
	resolution := strings.TrimSpace(m.ScopeResolution)
	if concerns && resolution == "" {
		return invalid("address the scope concerns together in scopeResolution")
	}
	d.ScopeResolution = capture.Summary(resolution)
	return nil
}

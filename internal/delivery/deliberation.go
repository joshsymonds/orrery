package delivery

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
)

const (
	deliberationPart = "deliberation"
	journeysScope    = "independent acceptance"
	reusePrefix      = "Test reuse suggestion (optional): "
)

// The allowance belongs to the pending amendment, not a particular edit.
func (s *state) deliberation() *v1.Deliberation {
	if n := len(s.Deliberations); n > 0 && s.Deliberations[n-1].Generation == s.Generation {
		return s.Deliberations[n-1]
	}
	return nil
}

func (s *state) currentDraftTask(i *v1.Invocation) bool {
	d := s.deliberation()
	return !s.closed() && d != nil && i.ReviewTask.Draft == s.Draft.GetOperationId() &&
		(d.Closure == i.Id || slices.Contains(d.Assignments, i.Id) || slices.Contains(d.ScopeReviewers, i.Id))
}

func (s *state) reviewHeld() bool {
	return s.Execution == paused && s.Generation > 0 && s.agreement().AuthorizeWork
}

func invalidReviewRequest(m *v1.DesignSubmission) bool {
	return (m.Review != nil || m.Synthesis != nil) &&
		(m.Decision != draftDecision || m.Review != nil && m.Synthesis != nil)
}

func (c *Controller) reviewDraft(
	ctx context.Context,
	s *state,
	actor string,
	a *v1.AgreeRequest,
	m *v1.DesignSubmission,
) error {
	if m.Review == nil && m.Synthesis == nil {
		return nil
	}
	if s.reviewHeld() {
		return stale("resume the paused Design before commissioning Review")
	}
	if m.Synthesis != nil {
		return s.synthesize(a, m.Synthesis)
	}
	if s.deliberation() != nil {
		return stale("Discovery already commissioned. Inspect deliberation or submit directly")
	}
	if !filepath.IsAbs(a.Repository) || s.Generation > 0 && a.Repository != s.agreement().Repository {
		return invalid("review the Design's repository by absolute path")
	}
	if err := c.verifyWords(ctx, s, actor, m.Review); err != nil {
		return err
	}
	if err := workspace.Pin(ctx, a.Repository, a.Base); err != nil {
		return invalid("review needs an exact base commit in the project")
	}
	if err := verifyFacts(ctx, a, m.Review); err != nil {
		return err
	}
	d := &v1.Deliberation{Generation: s.Generation, Proposal: a.OperationId, Request: m.Review}
	s.Deliberations = append(s.Deliberations, d)
	for _, scope := range []string{"steelman", "rigidity", "security", "performance", parsimonyScope, journeysScope} {
		i := s.draftTask(a, d, discovery, scope)
		d.Assignments = append(d.Assignments, i.Id)
	}
	return nil
}

// Only a selected quotation crosses the blind boundary. A tracked file
// may also contain design notes or solution tests.
func verifyFacts(ctx context.Context, a *v1.AgreeRequest, r *v1.DesignReviewRequest) error {
	for _, fact := range r.ProjectFacts {
		body, err := workspace.Lookup(ctx, a.Repository, a.Base, sourcePart, fact.Path)
		if err != nil || !boundedText(fact.Quote) || !strings.Contains(body, fact.Quote) {
			return invalid("quote a relevant project fact verbatim from a tracked path at the reviewed base")
		}
		fact.Quote = capture.Summary(fact.Quote)
	}
	return nil
}

func (c *Controller) verifyWords(ctx context.Context, s *state, actor string, r *v1.DesignReviewRequest) error {
	var messages []string
	if protocol.DeliverySession(actor) {
		for _, h := range s.History {
			if h.Actor == owner && h.Cause == ownerMessageCause {
				messages = append(messages, h.Detail)
			}
		}
	} else {
		// The verified prompt for this draft can be newer than the last applied decision.
		words, err := c.db.DesignOwnerWords(ctx, actor, s.ownerPrompt.Seq)
		if err != nil {
			return fmt.Errorf("verify owner words: %w", err)
		}
		messages = words
	}
	if len(r.OwnerWords) == 0 {
		return invalid("quote the original request and relevant decisions in review.ownerWords")
	}
	for n, quote := range r.OwnerWords {
		if strings.TrimSpace(quote) == "" ||
			!slices.ContainsFunc(messages, func(text string) bool { return strings.Contains(text, quote) }) {
			return denied(
				"quote only verbatim owner excerpts from this conversation, excluding proposal and review permission",
			)
		}
		r.OwnerWords[n], _ = capture.Prose(quote)
	}
	return nil
}

func (s *state) draftTask(a *v1.AgreeRequest, d *v1.Deliberation, stage, scope string) *v1.Invocation {
	hint := deliberationPart
	switch stage {
	case scopeStage:
		hint = scopeStage
	case closure:
		hint = "revision"
	}
	if scope == journeysScope {
		hint = "journeys"
	}
	i := s.queue(a, reviewer, stage, a.Base, subject(designKind, s.id))
	i.Profile = cmp.Or(d.Request.ReviewerProfile, i.Profile)
	i.Id = protocol.NewDeliverySession(hint)
	i.ReviewTask = &v1.ReviewTask{Stage: stage, Scope: scope, Draft: a.OperationId}
	return i
}

// Even cleanup after supersession uses the repository of the frozen proposal.
func (s *state) roleRepository(i *v1.Invocation) string {
	if draft := i.GetReviewTask().GetDraft(); draft != "" {
		if draft == s.Draft.GetOperationId() {
			return s.Draft.Repository
		}
		for _, h := range s.History {
			if h.OperationId == draft {
				return h.Proposal.GetRepository()
			}
		}
		return ""
	}
	return s.agreement().Repository
}

func (c *Controller) draftFinding(s *state, i *v1.Invocation, m *v1.ActRequest) error {
	t := i.ReviewTask
	e := proto.CloneOf(m.GetFinding())
	if t.Stage != discovery || e == nil {
		return denied("only Discovery may record Design Findings")
	}
	if !boundedText(e.Text) || e.Subject != nil || len(e.Blueprints)+len(e.Observations)+len(e.Artifacts) != 0 {
		return invalid("give a Design finding with text within 2048 bytes and optional limitations")
	}
	e.Subject = i.Subject
	e.Text = capture.Summary(e.Text)
	e.Limitations = capture.Summary(e.Limitations)
	d := s.deliberation()
	d.Findings = append(
		d.Findings,
		&v1.Finding{
			Id:         m.OperationId,
			Actor:      i.Id,
			Generation: i.Generation,
			Revision:   t.Draft,
			UnixMillis: c.now().UnixMilli(),
			Evidence:   e,
		},
	)
	t.Claims = append(t.Claims, m.OperationId)
	return nil
}

func (s *state) pendingReview(d *v1.Deliberation) bool {
	pending := func(id string) bool {
		i := s.invocation(id)
		return i != nil && (i.State == running || i.State == queued) && s.authorized(i)
	}
	return slices.ContainsFunc(d.Assignments, pending) || pending(d.Closure) ||
		slices.ContainsFunc(d.ScopeReviewers, pending)
}

func (s *state) deliberationView(
	i *v1.Invocation,
	r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	if i != nil && i.Role != director {
		return nil, denied("inspect deliberation as the Director or owner")
	}
	for _, d := range slices.Backward(s.Deliberations) {
		if r.Id != "" && r.Id != d.Proposal {
			continue
		}
		if r.Await && s.pendingReview(d) {
			return nil, errAwait
		}
		view := &v1.Design{
			Generation:    s.Generation,
			Execution:     s.Execution,
			Draft:         s.Draft,
			Deliberations: []*v1.Deliberation{d},
		}
		s.deliberationCalls(view, d)
		return connect.NewResponse(&v1.InspectResponse{Design: view, Version: s.version}), nil
	}
	return nil, invalid("select a deliberation by proposal ID or omit id for the latest")
}

func (s *state) deliberationCalls(view *v1.Design, d *v1.Deliberation) {
	joined := s.joinedDraftScope(d)
	for _, call := range s.Invocations {
		if slices.Contains(d.ScopeReviewers, call.Id) {
			// Report progress without revealing either answer before the join.
			if !joined {
				call = &v1.Invocation{Id: call.Id, Role: call.Role, State: call.State, Status: call.Status}
			}
			view.Invocations = append(view.Invocations, call)
			continue
		}
		if slices.Contains(d.Assignments, call.Id) || call.Id == d.Closure {
			view.Invocations = append(view.Invocations, call)
		}
	}
}

func (s *state) synthesize(a *v1.AgreeRequest, in *v1.DesignSynthesis) error {
	d := s.deliberation()
	if d == nil || s.Draft.GetOperationId() != d.Proposal || d.Synthesis != nil || s.pendingReview(d) {
		return stale("synthesize once after Discovery on the current proposal. Await deliberation")
	}
	if a.Repository != s.Draft.Repository || a.Base != s.Draft.Base {
		return invalid("revise at the reviewed base")
	}
	if strings.TrimSpace(in.Summary) == "" {
		return invalid("summarize material changes, examples and genuine decisions")
	}
	summary := proto.CloneOf(in)
	summary.Summary = capture.Summary(in.Summary)
	if strings.TrimSpace(in.Extras) != "" {
		summary.Extras = "Things you did not ask for\n" + capture.Summary(in.Extras)
	}
	if err := applyResolutions(a, d, summary); err != nil {
		return err
	}
	d.Synthesis, d.Revision = summary, a.OperationId
	if in.Closure || !sameCommitments(s.Draft, a) {
		for _, scope := range draftScopes() {
			i := s.draftTask(a, d, scopeStage, scope)
			d.ScopeReviewers = append(d.ScopeReviewers, i.Id)
		}
	}
	return nil
}

func sameCommitments(before, after *v1.AgreeRequest) bool {
	return before.Publication == after.Publication && before.Audience == after.Audience &&
		sameDraftContent(before, after)
}

func sameDraftContent(before, after *v1.AgreeRequest) bool {
	references := func(b *v1.Blueprint) []string {
		return slices.DeleteFunc(slices.Clone(b.References), func(ref string) bool {
			return strings.HasPrefix(ref, reusePrefix)
		})
	}
	return before.Intent == after.Intent && before.Constraints == after.Constraints &&
		slices.EqualFunc(before.Blueprints, after.Blueprints, func(a, b *v1.Blueprint) bool {
			return a.Id == b.Id && a.Expected == b.Expected && slices.Equal(references(a), references(b))
		})
}

func applyResolutions(a *v1.AgreeRequest, d *v1.Deliberation, summary *v1.DesignSynthesis) error {
	pending := map[string]bool{}
	for _, f := range d.Findings {
		pending[f.Id] = true
	}
	for _, r := range summary.Resolutions {
		if !pending[r.Finding] {
			return invalid("resolve each frozen Finding once")
		}
		delete(pending, r.Finding)
		if err := resolveDraft(a, r); err != nil {
			return err
		}
	}
	if len(pending) != 0 {
		return invalid("resolve every frozen Finding, using open for undecided items")
	}
	return nil
}

func resolveDraft(a *v1.AgreeRequest, r *v1.DesignResolution) error {
	r.Explanation = capture.Summary(r.Explanation)
	switch r.Result {
	case "adopt":
		return adoptExample(a, r)
	case "reject", "defer":
		if strings.TrimSpace(r.Explanation) == "" {
			return invalid("give the rejection reason or deferral boundary in explanation")
		}
	case "open":
	default:
		return invalid("choose adopt, reject, defer or open")
	}
	if r.Blueprint != "" || r.Acceptance != "" || r.Unacceptable != "" || r.Reuse != "" {
		return invalid("only adoption may change a Blueprint")
	}
	return nil
}

func adoptExample(a *v1.AgreeRequest, r *v1.DesignResolution) error {
	if r.Acceptance == "" && r.Unacceptable == "" && r.Reuse == "" {
		if strings.TrimSpace(r.Explanation) == "" {
			return invalid("describe the adopted revision or give a Blueprint example or reuse guidance")
		}
		return nil
	}
	for _, b := range a.Blueprints {
		if b.Id != r.Blueprint {
			continue
		}
		if r.Acceptance != "" {
			r.Acceptance = capture.Summary(r.Acceptance)
			b.Expected += "\nAcceptance: " + r.Acceptance
		}
		if r.Unacceptable != "" {
			r.Unacceptable = capture.Summary(r.Unacceptable)
			b.Expected += "\nUnacceptable: " + r.Unacceptable
		}
		if r.Reuse != "" {
			r.Reuse = capture.Summary(r.Reuse)
			b.References = append(b.References, reusePrefix+r.Reuse)
		}
		return nil
	}
	return invalid("name an existing revised Blueprint for adopted examples and test guidance")
}

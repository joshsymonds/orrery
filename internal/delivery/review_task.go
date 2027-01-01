package delivery

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	maxClaimBytes = 2048
)

func returnRole(i *v1.Invocation) string {
	t := i.ReviewTask
	if t == nil {
		return i.Role
	}

	if t.Draft == "" && (t.Stage == decision || t.Stage == closure) {
		return "Review decision"
	}
	return implementer // the existing closed done/blocked return
}

// Reserve the start before touching the step manager, including when a
// previous process stopped after dispatch but before recording the reply.
func (c *Controller) admit(ctx context.Context, s *state, i *v1.Invocation) (bool, error) {
	if !s.authorized(i) {
		return false, nil
	}
	t := i.ReviewTask
	if t.Draft == "" && t.Stage == closure && t.Started == 0 {
		if ok, err := c.prepareClosure(ctx, s, i); !ok || err != nil {
			return ok, err
		}
	}
	if t.Started == 0 {
		t.Started = c.now().UnixMilli()
		if err := c.save(ctx, s); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (c *Controller) reviewAction(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	t := i.ReviewTask
	if !s.authorized(i) || t.Sealed != 0 {
		return stale("Review ledger closed")
	}
	if t.Stage == scopeStage {
		return s.scopeAction(i, m)
	}
	if t.Draft != "" {
		return c.draftFinding(s, i, m)
	}
	return c.candidateAction(ctx, s, i, m, out)
}

func (c *Controller) candidateAction(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	t := i.ReviewTask
	switch a := m.Action.(type) {
	case *v1.ActRequest_Capture:
		if !experimentCapture(t, a.Capture) {
			return denied("only the experimental Engineer may capture a synchronous Candidate observation")
		}
		if s.usingWorkspace(i) {
			return stale("finish the outstanding experiment before another capture")
		}
		t.Captures++
		return c.observe(ctx, s, i, m, out)
	case *v1.ActRequest_Correct:
		return s.stageRoute(i, a.Correct)
	case *v1.ActRequest_Claim:
		return s.claim(i, m.OperationId, a.Claim, c.now())
	case *v1.ActRequest_Verdict:
		v := a.Verdict
		if v.Change != "" || len(v.Owned) > 0 {
			if err := s.validateRoute(s.candidate(i.Subject.Id), t, v); err != nil {
				return err
			}
		}
		if t.Stage == closure && !slices.Contains(t.Claims, v.Finding) {
			return s.reopenFinding(i, v)
		}
		return s.verdict(t, v)
	default:
		return denied("use only your assigned Review handoff")
	}
}

func experimentCapture(t *v1.ReviewTask, a *v1.Capture) bool {
	return t.Stage == experiment && !a.Async && !a.Share && a.Release == "" && a.Destination == "" && a.Revision == ""
}

func boundedText(text string) bool {
	return len(text) <= maxClaimBytes && strings.TrimSpace(text) != ""
}

func (s *state) claim(i *v1.Invocation, id string, a *v1.Claim, now time.Time) error {
	t := i.ReviewTask
	if t.Stage != discovery {
		return denied("only discovery may submit bounded claims")
	}
	if t.Scored && (!validRating(a.Rating) || len(a.Experiment) > maxClaimBytes) {
		return invalid(
			"rate impact, frequency, reach and persistence from 1 to 3 and keep any proposed experiment within 2048 bytes",
		)
	}
	a.Experiment = capture.Summary(a.Experiment)
	if !boundedText(a.Failure) || !boundedText(a.Anchor) || !boundedText(a.Reproduce) {
		return invalid("supply failure, anchor and reproduction, each within 2048 bytes")
	}
	a.Failure = capture.Summary(a.Failure)
	a.Anchor = capture.Summary(a.Anchor)
	a.Reproduce = capture.Summary(a.Reproduce)
	f := &v1.Finding{
		Id:         id,
		Actor:      i.Id,
		Generation: i.Generation,
		Revision:   i.Base,
		UnixMillis: now.UnixMilli(),
		Claim:      a,
		Evidence:   &v1.Evidence{Subject: i.Subject, Text: a.Failure},
	}
	s.Findings = append(s.Findings, f)
	r := s.reviewFor(i)
	r.Findings = append(r.Findings, id)
	t.Claims = append(t.Claims, id)
	return nil
}

func (s *state) verdict(t *v1.ReviewTask, v *v1.Verdict) error {
	allowed, err := verdictOptions(t, v)
	if err != nil {
		return err
	}
	if !slices.Contains(t.Claims, v.Finding) || !slices.Contains(allowed, v.Result) ||
		!boundedText(v.Evidence) {
		return invalid("give an assigned ID, a stage verdict and independent evidence within 2048 bytes")
	}
	if slices.ContainsFunc(t.Verdicts, func(other *v1.Verdict) bool { return other.Finding == v.Finding }) {
		return stale("verdict already recorded")
	}
	if v.SameAs != "" && (t.Stage != materiality || v.SameAs == v.Finding || !slices.Contains(t.Claims, v.SameAs)) {
		return invalid("group only assigned materiality findings under another assigned ID")
	}
	if obligationErr := validateObligation(t, v); obligationErr != nil {
		return obligationErr
	}
	if t.Stage == experiment && v.Result == observedResult {
		if !s.experimentReceipt(t, v.Evidence) {
			return invalid("cite your completed Candidate capture ID")
		}
	} else {
		v.Evidence = capture.Summary(v.Evidence)
	}
	t.Verdicts = append(t.Verdicts, v)
	return nil
}

const (
	sourcePart = "source"
	searchPart = "search"
	diffPart   = "diff"
)

func scopedReviewRead(i *v1.Invocation, part string) bool {
	return i.GetReviewTask() != nil ||
		i.GetRole() == reviewer && (part == sourcePart || part == searchPart || part == "files" || part == "patch")
}

// A positive projection, also for named reads. Never send an independent
// investigator through the general work, notes or history views.
func (c *Controller) reviewView(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	req *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	if !s.authorized(i) {
		return nil, denied("Review closed")
	}
	d := &v1.Design{Generation: s.Generation, Execution: s.Execution}
	out := &v1.InspectResponse{Version: s.version, Design: d}
	if t := i.GetReviewTask(); t.GetStage() == scopeStage {
		if err := scopeRead(t, req.Part); err != nil {
			return nil, err
		}
		if req.Part == comparisonPart {
			if err := s.scopeComparison(i, req, out); err != nil {
				return nil, err
			}
			return connect.NewResponse(out), nil
		}
	}
	if i.GetReviewTask().GetDraft() != "" {
		return s.draftRead(ctx, i, req, out)
	}
	return c.candidateRead(ctx, s, i, req, out)
}

func (c *Controller) candidateRead(
	ctx context.Context, s *state, i *v1.Invocation,
	req *v1.InspectRequest, out *v1.InspectResponse,
) (*connect.Response[v1.InspectResponse], error) {
	switch req.Part {
	case "findings", "work":
		if !adjudicator(i.ReviewTask.Stage) {
			return nil, denied("assigned Review scope only")
		}
		view, err := knowledge.View(s.Design, i, req.Part, req.Id)
		if err != nil {
			return nil, invalid(err.Error())
		}
		blindDiscovery(view)
		out.Design = view
	case agreementCause:
		out.Design.Agreements = []*v1.AgreeRequest{s.agreement()}
	case diffPart, filesPart, patchPart:
		if err := s.reviewDiff(ctx, i, req, out); err != nil {
			return nil, err
		}
	case sourcePart, searchPart:
		k := s.candidate(i.Subject.Id)
		body, err := workspace.Lookup(ctx, s.agreement().Repository, k.Revision, req.Part, req.Id)
		if err != nil {
			return nil, invalid("select a tracked Candidate path or literal search text")
		}
		out.Diff, _ = capture.Mask(body)
	case "observations":
		return c.reviewEvidence(ctx, s, i, out, req)
	default:
		return nil, denied("inspect agreement, frozen source, diff or assigned experimental evidence")
	}
	return connect.NewResponse(out), nil
}

func (s *state) reviewDiff(
	ctx context.Context,
	i *v1.Invocation,
	req *v1.InspectRequest,
	out *v1.InspectResponse,
) error {
	k := s.candidate(i.Subject.Id)
	repo := s.agreement().Repository
	base := k.Submission.Base
	if r := s.reviewFor(i); r != nil {
		var err error
		base, err = s.reviewBase(ctx, r)
		if err != nil {
			return invalid("frozen Review comparison unavailable")
		}
	}
	if req.Part == diffPart {
		if req.Id != i.Subject.Id {
			return denied("select your Candidate")
		}
		diff, err := workspace.Diff(ctx, repo, base, k.Revision)
		if err != nil {
			return invalid("diff unavailable")
		}
		out.Diff = diff
		return nil
	}
	page, next, err := workspace.DiffPage(ctx, repo, base, k.Revision, req.Part, req.Id, req.Cursor)
	if err != nil {
		return invalid("use files without id, patch with a listed path, and only the returned cursor")
	}
	out.Diff, out.Cursor = page, next
	return nil
}

func (c *Controller) startReview(ctx context.Context, s *state, i *v1.Invocation, start *enginehost.StepStart) error {
	prompt, err := s.reviewPrompt(ctx, i)
	if err != nil {
		return err
	}
	start.Prompt = prompt
	_, err = c.steps.Start(ctx, *start)
	return errors.Join(err)
}

func adjudicator(stage string) bool { return stage == materiality || stage == assessment }

// The Design bounds the evidence. Return short stored previews to browse,
// loading full output and its input manifest only for a named observation.
func (c *Controller) reviewEvidence(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	out *v1.InspectResponse,
	req *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	for _, o := range s.Observations {
		if req.Id != "" && req.Id != o.Id || !s.reviewObservation(i, o) {
			continue
		}
		out.Design.Observations = append(out.Design.Observations, o)
		if req.Id == "" && adjudicator(i.ReviewTask.Stage) {
			continue
		}
		if a := s.attempt(o.Attempt); a != nil && adjudicator(i.ReviewTask.Stage) {
			out.Design.Attempts = []*v1.CommandAttempt{a}
		}
		if err := c.restoreOutput(ctx, s, o); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(out), nil
}

func validRating(r *v1.ReviewRating) bool {
	return r != nil && min(r.Impact, r.Frequency, r.Reach, r.Persistence) >= 1 &&
		max(r.Impact, r.Frequency, r.Reach, r.Persistence) <= 3
}

func (s *state) stageRoute(i *v1.Invocation, route *v1.Correction) error {
	t := i.ReviewTask
	if t.Stage == closure && !slices.ContainsFunc(t.Verdicts, func(v *v1.Verdict) bool {
		return v.Finding == route.Finding && v.Result == remainingClaim
	}) {
		return denied("route only a remaining closure verdict")
	}
	if (t.Stage != decision && t.Stage != closure) || !slices.Contains(t.Claims, route.Finding) ||
		!slices.Contains(s.candidate(i.Subject.Id).Submission.Changes, route.Change) {
		return denied("route only a verified blocker to a constituent Change")
	}
	if slices.ContainsFunc(t.Routes, func(item *v1.Correction) bool { return item.Finding == route.Finding }) {
		return stale("blocker already routed")
	}
	t.Routes = append(t.Routes, route)
	return nil
}

func validateObligation(t *v1.ReviewTask, v *v1.Verdict) error {
	if t.Stage == arbitrationStage && (v.Change != "" || len(v.Owned) > 0) {
		return invalid("arbitration preserves original routes")
	}
	if adjudicator(t.Stage) && v.Result == correctClaim && v.SameAs == "" {
		if (t.RequireExpected || v.Expected != "") && !boundedText(v.Expected) {
			return invalid("give the observable behavior in expected within 2048 bytes")
		}
		v.Expected = capture.Summary(v.Expected)
	} else if v.Expected != "" {
		return invalid("give expected only for a canonical Materiality or Assessment correction")
	}
	return nil
}

func verdictOptions(t *v1.ReviewTask, v *v1.Verdict) ([]string, error) {
	results := map[string][]string{
		arbitrationStage: {correctClaim, dismissClaim, claimGap},
		materiality:      {blockingClaim, "advisory", "excluded", claimGap, investigateClaim, observeClaim},
		verification:     {confirmedClaim, "refuted", claimGap, observeClaim},
		assessment:       {blockingClaim, "advisory", "excluded", claimGap},
		experiment:       {observedResult, claimGap},
		closure:          {fixedClaim, remainingClaim, claimGap, observeClaim},
	}
	if t.Scored && adjudicator(t.Stage) {
		if !validRating(v.Rating) {
			return nil, invalid("rate impact, frequency, reach and persistence from 1 to 3 independently")
		}
		results[materiality] = []string{correctClaim, dismissClaim, claimGap, investigateClaim, observeClaim}
		results[assessment] = []string{correctClaim, dismissClaim, claimGap}
	} else if v.Rating != nil {
		return nil, invalid("only Materiality scores verdicts")
	}

	if coverageQuestion(v.SameAs) || coverageQuestion(v.Finding) && (t.Stage != materiality ||
		(v.Result != dismissClaim && v.Result != claimGap) || v.SameAs != "" || v.Change != "" || len(v.Owned) != 0) {
		return nil, invalid("assess each coverage question independently with dismiss or gap")
	}
	return results[t.Stage], nil
}

func blindDiscovery(view *v1.Design) {
	for _, f := range view.Findings {
		if f.Claim != nil {
			f.Claim.Rating = nil
		}
	}
	for _, call := range view.Invocations {
		if call.GetReviewTask().GetStage() == discovery {
			call.Summary = ""
		}
	}
}

func (s *state) reopenFinding(i *v1.Invocation, v *v1.Verdict) error {
	t := i.ReviewTask
	r := s.reviewFor(i)
	if !s.regression(r, v) {
		return invalid("only a regression on changed code can reopen a fixed Finding")
	}
	t.Claims = append(t.Claims, v.Finding)
	if err := s.verdict(t, v); err != nil {
		t.Claims = t.Claims[:len(t.Claims)-1]
		return err
	}
	r.Blockers = append(r.Blockers, v.Finding)
	delete(r.Carried, v.Finding)
	return nil
}

func (s *state) draftRead(
	ctx context.Context,
	i *v1.Invocation,
	req *v1.InspectRequest,
	out *v1.InspectResponse,
) (*connect.Response[v1.InspectResponse], error) {
	t := i.ReviewTask
	d := out.Design

	if req.Part == "request" {
		d.Deliberations = []*v1.Deliberation{
			{
				Request: &v1.DesignReviewRequest{
					OwnerWords:   s.deliberation().Request.OwnerWords,
					ProjectFacts: s.deliberation().Request.ProjectFacts,
				},
			},
		}
		return connect.NewResponse(out), nil
	}
	if t.Scope == journeysScope || (req.Part != sourcePart && req.Part != searchPart) {
		return nil, denied("stay within the Design Review assignment")
	}
	body, e := workspace.Lookup(ctx, s.Draft.Repository, i.Base, req.Part, req.Id)
	if e != nil {
		return nil, invalid("select a tracked path or literal at the reviewed base")
	}
	out.Diff, _ = capture.Mask(body)
	return connect.NewResponse(out), nil
}

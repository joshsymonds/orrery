package delivery

import (
	"context"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"errors"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	maxClaimBytes = 2048
)

func returnRole(i *v1.Invocation) string {
	t := i.ReviewTask
	if t == nil {
		return i.Role
	}

	if t.Stage == decision || t.Stage == closure {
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
	switch a := m.Action.(type) {
	case *v1.ActRequest_Capture:
		t.Captures++
		return c.observe(ctx, s, i, m, out)
	case *v1.ActRequest_Correct:
		route := a.Correct
		if t.Stage != decision || !slices.Contains(t.Claims, route.Finding) ||
			!slices.Contains(s.candidate(i.Subject.Id).Submission.Changes, route.Change) {
			return denied("route only a verified blocker to a constituent Change")
		}
		if slices.ContainsFunc(t.Routes, func(item *v1.Correction) bool { return item.Finding == route.Finding }) {
			return stale("blocker already routed")
		}
		t.Routes = append(t.Routes, route)
		return nil
	case *v1.ActRequest_Claim:
		return s.claim(i, m.OperationId, a.Claim, c.now())
	case *v1.ActRequest_Verdict:
		return s.verdict(t, a.Verdict)
	default:
		return denied("use only capture and the assigned Review handoff")
	}
}

func boundedText(text string) bool {
	return len(text) <= maxClaimBytes && strings.TrimSpace(text) != ""
}

func (s *state) claim(i *v1.Invocation, id string, a *v1.Claim, now time.Time) error {
	t := i.ReviewTask
	if t.Stage != discovery {
		return denied("only discovery may submit bounded claims")
	}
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
	results := map[string][]string{
		materiality:  {blockingClaim, "advisory", "excluded", claimGap},
		verification: {"confirmed", "refuted", claimGap},
		closure:      {"fixed", "remaining", claimGap},
	}
	if !slices.Contains(t.Claims, v.Finding) || !slices.Contains(results[t.Stage], v.Result) ||
		!boundedText(v.Evidence) {
		return invalid("give an assigned ID, a stage verdict and independent evidence within 2048 bytes")
	}
	if slices.ContainsFunc(t.Verdicts, func(other *v1.Verdict) bool { return other.Finding == v.Finding }) {
		return stale("verdict already recorded")
	}
	v.Evidence = capture.Summary(v.Evidence)
	t.Verdicts = append(t.Verdicts, v)
	return nil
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
	k := s.candidate(i.Subject.Id)
	d := &v1.Design{Generation: s.Generation, Execution: s.Execution}
	out := &v1.InspectResponse{Version: s.version, Design: d}
	switch req.Part {
	case "agreement":
		d.Agreements = []*v1.AgreeRequest{s.agreement()}
	case "diff":
		if req.Id != i.Subject.Id {
			return nil, denied("select your Candidate")
		}
		diff, err := workspace.Diff(ctx, s.agreement().Repository, k.Submission.Base, k.Revision)
		if err != nil {
			return nil, invalid("diff unavailable")
		}
		out.Diff = diff
	case "observations":
		for _, o := range s.Observations {
			if (req.Id == "" || req.Id == o.Id) && (o.Actor == i.Id || slices.Contains(k.Checks, o.Id)) {
				d.Observations = append(d.Observations, o)
			}
		}
		if err := c.restoreView(ctx, s, d, req.Part, i.Id); err != nil {
			return nil, err
		}
	default:
		return nil, denied("inspect agreement, Candidate diff, own captures or mandatory check observations")
	}
	return connect.NewResponse(out), nil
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

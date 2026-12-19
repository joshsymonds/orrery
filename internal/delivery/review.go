package delivery

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ClaimError identifies a recipient whose state prevents a group review.
type ClaimError struct {
	ID  string
	Err error
}

func (e *ClaimError) Error() string { return fmt.Sprintf("claim %q: %v", e.ID, e.Err) }
func (e *ClaimError) Unwrap() error { return e.Err }

// pending is a claim awaiting judgment at the revision it was read.
type pending struct {
	claim    Claim
	revision int64
}

// Review decides every pending claim in one group that shares an exact
// measurement. It reads each claim's current assessment, skips claims already
// decided and, when any remain, asks judge once with their shared observation.
// The whole return is validated before anything is written. Each decision is
// then committed pinned to the revision read, so no transaction spans the
// judge. A claim that changes while judging is refused by the ledger, its
// siblings keep their decisions, and a later call resumes with what remains.
// The controller supplies reviewer from the authorized assignment. A returned
// identity must match it for every claim.
func Review(
	ctx context.Context,
	l Ledger,
	reviewer string,
	claims []Claim,
	judge func(context.Context, Observation, []Claim) (map[string]Decision, error),
) error {
	if l == nil || judge == nil || blank(reviewer) || reviewer != strings.TrimSpace(reviewer) {
		return ErrInvalid
	}
	if err := checkGroup(claims); err != nil {
		return err
	}
	open, obs, err := load(ctx, l, claims)
	if err != nil {
		return err
	}
	if len(open) == 0 {
		return nil
	}

	asked := make([]Claim, len(open))
	for i, p := range open {
		if blank(p.claim.Author) || reviewer == strings.TrimSpace(p.claim.Author) {
			return &ClaimError{ID: p.claim.ID, Err: fmt.Errorf("%w: author cannot review candidate", ErrInvalid)}
		}
		asked[i] = p.claim
	}
	got, err := judge(ctx, obs, asked)
	if err != nil {
		return fmt.Errorf("judge claims observed by attempt %q: %w", obs.Attempt, err)
	}
	decisions, err := checkDecisions(reviewer, obs, open, got)
	if err != nil {
		return err
	}
	return commit(ctx, l, open, decisions)
}

// checkGroup refuses an empty group, an incomplete measurement identity, a
// claim from another measurement, a blank claim ID and a repeated claim.
func checkGroup(claims []Claim) error {
	if len(claims) == 0 {
		return fmt.Errorf("%w: no claims to review", ErrInvalid)
	}
	m := claims[0].Measurement
	if blank(m.Delivery) || blank(m.Candidate) || blank(m.Recipe) || blank(m.Inputs) || blank(m.Sample) {
		return fmt.Errorf("%w: measurement identity is incomplete: %+v", ErrInvalid, m)
	}
	seen := make(map[string]bool, len(claims))
	for _, c := range claims {
		switch {
		case c.Measurement != m:
			return fmt.Errorf("%w: claim %q belongs to another measurement", ErrInvalid, c.ID)
		case blank(c.ID):
			return fmt.Errorf("%w: claim has no ID", ErrInvalid)
		case seen[c.ID]:
			return fmt.Errorf("%w: claim %q appears twice", ErrInvalid, c.ID)
		}
		seen[c.ID] = true
	}
	return nil
}

// load reads the current assessment of every claim and returns those awaiting
// a decision with the one observation they share.
func load(ctx context.Context, l Ledger, claims []Claim) ([]pending, Observation, error) {
	open := make([]pending, 0, len(claims))
	var shared *Observation
	for _, c := range claims {
		a, err := l.Read(ctx, c.Delivery, c.ID, 0)
		if err != nil {
			return nil, Observation{}, &ClaimError{ID: c.ID, Err: err}
		}
		waiting, err := assess(c, a)
		if err != nil {
			return nil, Observation{}, &ClaimError{ID: c.ID, Err: err}
		}
		if !waiting {
			continue
		}
		if shared != nil && *shared != *a.Observation {
			return nil, Observation{}, fmt.Errorf(
				"%w: claims %q and %q cite different observations", ErrStale, open[0].claim.ID, c.ID)
		}
		shared = a.Observation
		open = append(open, pending{claim: c, revision: a.Revision})
	}
	if shared == nil {
		return nil, Observation{}, nil
	}
	return open, *shared, nil
}

// assess reports whether the current assessment a awaits a decision on the
// caller's claim c, and refuses one that cannot be reviewed as asked.
func assess(c Claim, a Assessment) (bool, error) {
	switch {
	case a.Revision < 1:
		return false, fmt.Errorf("%w: claim %q is not bound", ErrMissing, c.ID)
	case a.Claim != c:
		return false, fmt.Errorf("%w: claim %q changed at revision %d", ErrStale, c.ID, a.Revision)
	case a.Withdrawn:
		return false, fmt.Errorf("%w: claim %q was withdrawn: %s", ErrStale, c.ID, a.Reason)
	case a.Decision != nil:
		return false, nil
	case a.Observation == nil:
		return false, fmt.Errorf("%w: claim %q has no observation", ErrMissing, c.ID)
	case a.Observation.Measurement != c.Measurement:
		return false, fmt.Errorf("%w: observation for claim %q is of another measurement", ErrInvalid, c.ID)
	case blank(a.Observation.Attempt) || blank(a.Observation.Producer) || blank(a.Observation.Artifact):
		return false, fmt.Errorf("%w: observation for claim %q lacks capture or provenance", ErrInvalid, c.ID)
	}
	return true, nil
}

// checkDecisions requires exactly one valid decision per pending claim and
// returns a copy, so nothing the judge holds can change what is written.
func checkDecisions(
	reviewer string,
	obs Observation,
	open []pending,
	got map[string]Decision,
) (map[string]Decision, error) {
	checked := make(map[string]Decision, len(open))
	for _, p := range open {
		d, ok := got[p.claim.ID]
		if !ok {
			return nil, fmt.Errorf("%w: no decision for claim %q", ErrInvalid, p.claim.ID)
		}
		if d.Reviewer != reviewer {
			return nil, fmt.Errorf("%w: reviewer mismatch for claim %q", ErrInvalid, p.claim.ID)
		}
		if err := checkDecision(obs, d); err != nil {
			return nil, fmt.Errorf("decision for claim %q: %w", p.claim.ID, err)
		}
		checked[p.claim.ID] = d
	}
	for id := range got {
		if _, ok := checked[id]; !ok {
			return nil, fmt.Errorf("%w: decision for claim %q outside the review", ErrInvalid, id)
		}
	}
	return checked, nil
}

// checkDecision requires a decision to cite the observed attempt, give a known
// verdict and a reason.
func checkDecision(obs Observation, d Decision) error {
	switch {
	case d.Attempt != obs.Attempt:
		return fmt.Errorf("%w: cites attempt %q, observed %q", ErrInvalid, d.Attempt, obs.Attempt)
	case !known(d.Verdict):
		return fmt.Errorf("%w: unknown verdict %q", ErrInvalid, d.Verdict)
	case blank(d.Reason):
		return fmt.Errorf("%w: gives no reason", ErrInvalid)
	}
	return nil
}

// commit writes each decision at the revision it was judged against. A refused
// write leaves the others in place and every refusal is reported.
func commit(ctx context.Context, l Ledger, open []pending, decisions map[string]Decision) error {
	var errs []error
	for _, p := range open {
		if err := l.Decide(ctx, p.claim.Delivery, p.claim.ID, p.revision, decisions[p.claim.ID]); err != nil {
			errs = append(errs, &ClaimError{ID: p.claim.ID, Err: err})
		}
	}
	return errors.Join(errs...)
}

func known(v Verdict) bool {
	switch v {
	case Supported, Refuted, Missing, Contradictory:
		return true
	default:
		return false
	}
}

func blank(s string) bool {
	return strings.TrimSpace(s) == ""
}

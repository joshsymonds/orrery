package acceptance

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

func (l *Ledger) correction(id Ref) *Correction {
	for n := range l.Corrections {
		if l.Corrections[n].Subject == id {
			return &l.Corrections[n]
		}
	}
	return nil
}

// correct adds a failure to the subject's one Correction. The same failure is added once.
func (l *Ledger) correct(x examination, cause Cause, now time.Time) string {
	c := l.correction(x.subject.Ref)
	if c == nil {
		at := x.origins[len(x.origins)-1]
		owner := Owner{Design: at.pin.Design, Change: at.responsible()}
		if a := l.assembly(x.subject.Candidate); x.subject.Design == "" && a != nil {
			owner = a.Plan.Owner
		}
		l.Corrections = append(l.Corrections, Correction{
			ID:      "correction/" + strings.TrimPrefix(x.subject.Design+"/"+x.subject.Candidate, "/"),
			Subject: x.subject.Ref, Owner: owner, Revision: cause.Reproducer.Revision, Opened: now.UnixMilli(),
		})
		c = &l.Corrections[len(l.Corrections)-1]
	}
	same := func(other Cause) bool {
		return other.Kind == cause.Kind && other.Observation == cause.Observation && other.Execution == cause.Execution
	}
	if !slices.ContainsFunc(c.Causes, same) {
		c.Causes = append(c.Causes, cause)
	}
	return c.ID
}

// clear marks the causes a later pass on the same subject answered.
func (l *Ledger) clear(id Ref, i Item) {
	c := l.correction(id)
	if c == nil {
		return
	}
	for n := range c.Causes {
		if c.Causes[n].Kind == i.Kind && c.Causes[n].Obligation == i.Obligation.ID && c.Causes[n].Cleared == "" {
			c.Causes[n].Cleared = i.Proof.Observation
		}
	}
}

// responsible is the Change that submitted the Candidate.
func (o origin) responsible() string {
	if o.candidate.Assembler != "" {
		return o.candidate.Assembler
	}
	return o.candidate.Submission.Changes[0]
}

// cause describes a failed Item and how to see it fail again.
func (x examination) cause(i Item) Cause {
	c := Cause{
		Kind: i.Kind, Observation: i.Proof.Observation, Execution: i.Proof.Execution, Detail: i.Reason,
		Obligation: i.Obligation.ID,
		Reproducer: Reproducer{Repository: x.subject.Repository, Revision: x.subject.Revision},
	}
	if i.Kind != KindReview {
		c.Reproducer.Argv = []string{"sh", "-ec", i.Obligation.Command}
		if i.Obligation.Assertion != "" {
			c.Detail = i.Obligation.Assertion + ": " + i.Reason
		}
		return c
	}
	for _, r := range slices.Backward(x.in.Evidence.Reviews) {
		if r.Candidate == x.subject.Candidate {
			c.Findings = slices.Clone(r.Blockers)
			break
		}
	}
	for _, f := range x.in.Evidence.Findings {
		if slices.Contains(c.Findings, f.Id) && f.Claim != nil {
			c.Detail += fmt.Sprintf("\n%s: %s at %s. Reproduce with %s", f.Id, f.Claim.Failure, f.Claim.Anchor,
				f.Claim.Reproduce)
		}
	}
	c.Detail = capture.Summary(c.Detail)
	return c
}

// Advise records a result outside the acceptance obligations, such as hosted CI that finishes after a rollout. A
// failure goes to the subject's Correction with the revision it tested. Neither outcome changes acceptance, and after
// Delivered or withdrawal it is history only. It returns the ID of the Correction, or nothing when none is due.
func (l *Ledger) Advise(ctx context.Context, in Inputs, id Ref, observation string, now time.Time) (string, error) {
	x, _, err := l.examine(ctx, in, id)
	if err != nil {
		return "", err
	}
	records := in.recorded(id)
	o := records.observation(observation)
	if o == nil || o.ExitCode == nil {
		return "", fmt.Errorf("%w: no recorded outcome %q", ErrInput, observation)
	}
	if o.Revision != x.subject.Revision || o.Evidence.GetSubject().GetId() != id.Candidate {
		return "", fmt.Errorf("%w: %s tested %s, not %s", ErrInput, observation, o.Revision, x.subject.Revision)
	}
	if a := records.attempt(o.Attempt); a.GetOrigin() == "mandatory" || l.work(o.Attempt) != nil ||
		slices.ContainsFunc(
			x.origins,
			func(at origin) bool { return slices.Contains(at.candidate.Checks, observation) },
		) {
		return "", fmt.Errorf("%w: %s is a required check, which decides acceptance itself", ErrInput, observation)
	}
	advisory := Advisory{
		Subject:     id,
		Observation: observation,
		Revision:    o.Revision,
		Passed:      *o.ExitCode == 0,
		UnixMillis:  now.UnixMilli(),
	}
	if !slices.ContainsFunc(
		l.Advisories,
		func(a Advisory) bool { return a.Subject == id && a.Observation == observation },
	) {
		l.Advisories = append(l.Advisories, advisory)
	}
	if advisory.Passed || x.closed() != "" {
		return "", nil
	}
	return l.correct(x, Cause{
		Kind:        KindHosted,
		Observation: observation,
		Detail: capture.Summary(
			fmt.Sprintf("exit status %d after acceptance. %s", *o.ExitCode, o.Evidence.GetText()),
		),
		Reproducer: Reproducer{Repository: x.subject.Repository, Revision: o.Revision, Argv: slices.Clone(o.Argv)},
	}, now), nil
}

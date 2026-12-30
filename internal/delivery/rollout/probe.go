package rollout

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/publication"
)

// absent is the identity of a resource that is not there.
const absent = publication.Absent

// verify examines the health of a confirmed transition once. The deadline is recorded before the first look.
func (r *pass) verify(ctx context.Context, p *Progress) error {
	if len(p.Transition.Probes)+len(p.Verifications) == 0 {
		return nil
	}
	if n := len(p.Verifications); n == 0 || p.Verifications[n-1].Outcome != Pending {
		p.Verifications = append(p.Verifications, p.verification(r.now()))
		if failure := r.save(ctx); failure != nil {
			return failure
		}
	}
	result := &p.Verifications[len(p.Verifications)-1]
	seen, until := result.Verdict, result.Deadline
	switch {
	case seen == Healthy && !r.now().Before(until):
		// It was healthy in time, and only the host of the command could not be told. One more look confirms that.
		until = r.now().Add(p.Transition.limit())
	case seen != "" && seen != Healthy:
		return r.conclude(ctx, p, seen, result.Detail)
	case !r.now().Before(until):
		return r.conclude(ctx, p, Unknown, join("the deadline passed before health was established", result.Detail))
	}
	if r.now().Before(result.Next) {
		return r.wait(ctx, p, Wait{Reason: result.Detail, Until: result.Next})
	}
	contradicted, err := r.examine(ctx, p, result, until)
	if err != nil {
		return err
	}
	return r.judge(ctx, p, seen, contradicted)
}

// judge concludes the latest verification from what was just examined, or has it wait for another look. seen is what
// an earlier look found.
func (r *pass) judge(ctx context.Context, p *Progress, seen Outcome, contradicted string) error {
	result := &p.Verifications[len(p.Verifications)-1]
	next := r.now().Add(p.Transition.pause())
	switch {
	case contradicted != "":
		return r.conclude(ctx, p, Failed, contradicted)
	case result.Outcome == Healthy && seen != Healthy && r.now().After(result.Deadline):
		return r.conclude(ctx, p, Unknown, "health was established only after the deadline")
	case result.Outcome != Healthy && p.Transition.RetrySeconds > 0 && next.Before(result.Deadline):
		result.Outcome, result.Next = Pending, next
		return r.wait(ctx, p, Wait{Reason: result.Detail, Until: next})
	}
	return r.conclude(ctx, p, result.Outcome, result.Detail)
}

// examine applies the probes and then reads the resources again, so that health is that of the desired state. An
// identity that has changed is a contradiction, which no later look can cure.
func (r *pass) examine(ctx context.Context, p *Progress, result *Result, until time.Time) (string, error) {
	if err := r.probe(ctx, &p.Transition, result, until); err != nil {
		return "", err
	}
	result.Tries++
	if failure := r.readBy(ctx, p, until); failure != nil {
		return "", failure
	}
	for _, c := range p.Transition.Changes {
		switch seen := p.reading(c.Resource); {
		case seen.Identity == "":
			result.Outcome = Worse(result.Outcome, Unknown)
			result.Detail = join(result.Detail, c.Key()+" could not be read again: "+seen.Detail)
		case seen.Identity != c.Desired:
			return fmt.Sprintf("%s now holds %q, not %q", c.Key(), seen.Identity, c.Desired), nil
		}
	}
	return "", nil
}

// probe runs every probe once, all of them until one moment, and sums them up in result.
func (r *pass) probe(ctx context.Context, t *Transition, result *Result, until time.Time) error {
	result.Checks, result.Outcome, result.Detail = nil, Healthy, ""
	if failure := r.outside(ctx, func() {
		for _, probe := range t.Probes {
			_, ran, err := r.observe(ctx, probe.Call, until)
			outcome, why := Judge(probe.Expect, ran, err)
			result.Checks = append(result.Checks, CheckResult{
				Name: probe.Name, Outcome: outcome, ExitCode: ran.ExitCode, Output: brief(ran.Text), At: r.now(),
			})
			if Worse(result.Outcome, outcome) != result.Outcome {
				result.Outcome, result.Detail = outcome, "probe "+probe.Name+" "+why
			}
		}
	}); failure != nil {
		return failure
	}
	if ctx.Err() != nil {
		return fmt.Errorf("rollout: %w", context.Cause(ctx))
	}
	return nil
}

// conclude ends a verification. The controller has judged, so the host of the command no longer has to.
func (r *pass) conclude(ctx context.Context, p *Progress, outcome Outcome, detail string) error {
	result := &p.Verifications[len(p.Verifications)-1]
	if a := p.latest(); p.Transition.Recovery != nil && a != nil {
		// Nothing is concluded while the host can still act, so a wait keeps the verification open.
		result.Outcome, result.Detail, result.Verdict = Pending, detail, outcome
		away, err := r.relieve(ctx, p, a)
		if err != nil || p.Wait != nil {
			return err
		}
		if a.restorationPending() {
			return r.stop(ctx, p, Unknown, a.Recovered.Detail, false)
		}
		if away && len(p.at(desired)) != len(p.Transition.Changes) {
			outcome, detail = Failed, "while the controller was away: "+a.Recovered.Detail+"; "+p.found()
		}
		p.Releasing = true
	}
	result.Outcome, result.Detail, result.Verdict, result.EndedAt = outcome, detail, "", r.now()
	r.judged = append(r.judged, p.Transition.ID)
	r.event(p, HealthEvent, strconv.Itoa(len(p.Verifications)), Event{Outcome: outcome, Detail: detail})
	if outcome != Healthy {
		return r.stop(ctx, p, outcome, detail, false)
	}
	return r.record(ctx)
}

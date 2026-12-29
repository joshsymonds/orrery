package fleet

import (
	"context"
	"fmt"
	"time"
)

// originalRequest preserves enqueue identity when a subscriber took over the cost at launch.
func (r *Reservation) originalRequest() Request {
	q := r.Request
	if r.OriginalBudget != "" {
		q.Budget = r.OriginalBudget
	}
	return q
}

func (e *entry) originalRequest() Request {
	q := e.Request
	if e.OriginalBudget != "" {
		q.Budget = e.OriginalBudget
	}
	return q
}

func (r *holding) originalRequest() Request {
	q := r.Reservation.originalRequest()
	if r.Entry.OriginalBudget != "" {
		q.Budget = r.Entry.OriginalBudget
	}
	return q
}

// BlockedPayer returns the account the planner used for a blocked request,
// or an empty string if it is no longer blocked or has no account.
func (l *Ledger) BlockedPayer(ctx context.Context, id string) (string, error) {
	l.mu.Lock()
	rec, err := l.load(ctx)
	l.mu.Unlock()
	if err != nil {
		return "", err
	}
	s, err := rec.state()
	if err != nil {
		return "", err
	}
	if e := s.Queue[id]; e != nil && e.LastAction == ActionBlocked {
		return e.Request.Budget, nil
	}
	return "", nil
}

// LaunchFor rechecks admission and transfers the commitment to the bearer's
// budget in the same transaction. An empty budgetID keeps the admitted budget.
// A replay returns the grant as issued even if the subscribers have changed.
func (l *Ledger) LaunchFor(ctx context.Context, t Ticket, boot, budgetID string) (Grant, error) {
	type result struct {
		grant   Grant
		refused *IneligibleError
	}
	out, err := update(ctx, l, func(s *state, now time.Time) (result, error) {
		r, err := s.find(t)
		if err != nil {
			return result{}, err
		}
		if r.Phase != Reserved {
			if r.Boot != boot {
				return result{}, fmt.Errorf("%w: launched on another boot", ErrFenced)
			}
			return result{grant: Grant{Reservation: r.Reservation}}, nil
		}
		m := s.Hosts[r.Host]
		replan := s.transferBudget(r, budgetID)
		reasons := s.refusals(l.policy, m, r.Request, r.Held, now)
		if r.delaysHead(now) {
			reasons = append(
				reasons,
				Reason{Code: ReasonHeld, Host: r.Host, Detail: "late dispatch would delay protected work"},
			)
		}
		if boot != r.Boot {
			reasons = append(reasons, Reason{Code: ReasonRebooted, Host: r.Host, Detail: "worker is on another boot"})
		}
		if !now.Before(r.LaunchBy) {
			reasons = append(
				reasons,
				Reason{Code: ReasonLaunchBy, Host: r.Host, Detail: "admission was not used in time"},
			)
		}
		if len(reasons) == 0 && replan {
			reasons = append(
				reasons,
				Reason{Code: ReasonHeld, Host: r.Host, Detail: "payer changed with work waiting on its budget"},
			)
		}
		if len(reasons) > 0 {
			s.void(r, reasons...)
			return result{refused: &IneligibleError{Ticket: t, Reasons: reasons}}, nil
		}
		r.OriginalBudget, r.Entry.OriginalBudget = r.Entry.OriginalBudget, ""
		r.Phase, r.LaunchedAt = Launched, now
		return result{grant: Grant{Reservation: r.Reservation, First: true}}, nil
	})
	if err != nil {
		return Grant{}, err
	}
	if out.refused != nil {
		return Grant{}, out.refused
	}
	return out.grant, nil
}

// Keep the new budget even on refusal. Otherwise the planner can keep
// admitting the same unaffordable run against the producer's allowance.
// Return whether the planner must reconsider queued work under the new payer.
func (s *state) transferBudget(r *holding, id string) bool {
	if id == "" || id == r.Request.Budget || r.Request.Budget == "" {
		return false
	}
	original := r.originalRequest().Budget
	r.Entry.OriginalBudget = original
	if original == id {
		r.Entry.OriginalBudget = ""
	}
	r.Request.Budget = id
	s.Epoch++

	// A paid transfer can consume a protected waiter's allowance even on another host.
	if r.CeilingMicros == 0 {
		return false
	}
	for _, e := range s.Queue {
		if e.Request.Budget == id {
			return true
		}
	}
	return false
}

package gateway

import (
	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// limitPlacement moves place for a forward request with no header pin whose resolved account is limited now. A standing
// answer to that limit comes first: the request runs on the answer's choice, or stays on its resolved account when the
// answer waits, and failover never moves a waiting request. With no answer, failover chooses the account, as failoverFor
// does. place is returned as given when neither applies.
func (g *Gateway) limitPlacement(snap *store.RoutesSnapshot, place placement) placement {
	from := place.route.Account
	if from == "" {
		return place
	}
	now := g.clock.Now().Unix()
	readings := g.loadReadings()
	answer, limit, answered := accountroute.Answered(readings, store.LimitAnswerRoutes(snap.LimitAnswers), from, now)
	switch {
	case answered && answer.Choice == accountroute.WaitChoice:
	case answered:
		place.account = answer.Choice
		place.reason = accountroute.AnswerReason(limit.Claim, limit.Until)
	default:
		if failover, ok := g.failoverFor(snap, readings, from, now); ok {
			place.account = failover.Account
			place.reason = accountroute.FailoverReason(failover.Claim, failover.Until)
		}
	}

	return place
}

// failoverFor keeps an eligible choice for the same limit, even when the ranking changes. A different claim or
// reset starts a new choice. Judge it from the same readings as the standing answer.
func (g *Gateway) failoverFor(
	snap *store.RoutesSnapshot, readings []ledger.Reading, from string, now int64,
) (accountroute.Failover, bool) {
	accounts := store.FailoverAccounts(snap.Accounts)

	g.failoversMu.Lock()
	defer g.failoversMu.Unlock()

	limit, limited := accountroute.Limited(readings, from, now)
	if !limited {
		delete(g.failovers, from)

		return accountroute.Failover{}, false
	}
	if held, ok := g.failovers[from]; ok && held.Claim == limit.Claim && held.Until == limit.Until &&
		accountroute.Eligible(accounts, readings, from, held.Account, now) {
		return held, true
	}

	delete(g.failovers, from)
	target, ok := accountroute.Choose(accounts, readings, from, now)
	if !ok {
		return accountroute.Failover{}, false
	}
	g.failovers[from] = target

	return target, true
}

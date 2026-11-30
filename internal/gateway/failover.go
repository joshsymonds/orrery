package gateway

import (
	"github.com/joshsymonds/orrery/internal/accountroute"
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
	answer, limit, answered := accountroute.Answered(
		g.loadReadings(), store.LimitAnswerRoutes(snap.LimitAnswers), from, now)
	switch {
	case answered && answer.Choice == accountroute.WaitChoice:
	case answered:
		place.account = answer.Choice
		place.reason = accountroute.AnswerReason(limit.Claim, limit.Until)
	default:
		if failover, ok := g.failoverFor(snap, from, now); ok {
			place.account = failover.Account
			place.reason = accountroute.FailoverReason(failover.Claim, failover.Until)
		}
	}

	return place
}

// failoverFor returns the subscription account a request whose directory resolved to from runs on instead, and whether
// it runs on one at now. from is limited when a claim limits it now, by the readings of the last re-read. The choice is
// kept while from stays limited and the chosen account does not. Once the chosen account is limited, or no account is
// eligible, the choice is made again by headroom, and once from is no longer limited it is dropped, so the request goes
// back to from. The caller's own login is never passed here, since it never fails over.
func (g *Gateway) failoverFor(snap *store.RoutesSnapshot, from string, now int64) (accountroute.Failover, bool) {
	readings := g.loadReadings()
	accounts := store.FailoverAccounts(snap.Accounts)

	g.failoversMu.Lock()
	defer g.failoversMu.Unlock()

	limit, limited := accountroute.Limited(readings, from, now)
	if !limited {
		delete(g.failovers, from)

		return accountroute.Failover{}, false
	}
	if held, ok := g.failovers[from]; ok && accountroute.Eligible(accounts, readings, from, held, now) {
		return accountroute.Failover{Account: held, Claim: limit.Claim, Until: limit.Until}, true
	}

	delete(g.failovers, from)
	target, ok := accountroute.Choose(accounts, readings, from, now)
	if !ok {
		return accountroute.Failover{}, false
	}
	g.failovers[from] = target.Account

	return target, true
}

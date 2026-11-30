package gateway

import (
	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/store"
)

// failoverFor returns the subscription account a request whose directory resolved to from runs on instead, and whether
// it runs on one. from is limited when a claim limits it now, by the readings of the last re-read. The choice is kept
// while from stays limited and the chosen account does not. Once the chosen account is limited, or no account is
// eligible, the choice is made again by headroom, and once from is no longer limited it is dropped, so the request goes
// back to from. The caller's own login, which is the empty string, never fails over.
func (g *Gateway) failoverFor(snap *store.RoutesSnapshot, from string) (accountroute.Failover, bool) {
	if from == "" {
		return accountroute.Failover{}, false
	}
	readings := g.loadReadings()
	accounts := store.FailoverAccounts(snap.Accounts)
	now := g.clock.Now().Unix()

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

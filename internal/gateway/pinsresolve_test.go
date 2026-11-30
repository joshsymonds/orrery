package gateway_test

import (
	"net/http"
	"testing"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/store"
)

// The accounts, tokens and directories the Pins.Resolve gateway test names. They are invented. The alpha pin holds
// /home/ada/Work, the beta pin holds /home/ada/Work/globex, and gamma is the default account.
const (
	pinsResolveGWAlpha      = "example-alpha-account"
	pinsResolveGWBeta       = "example-beta-account"
	pinsResolveGWGamma      = "example-gamma-account"
	pinsResolveGWAlphaToken = "example-alpha-grant"
	pinsResolveGWBetaToken  = "example-beta-grant"
	pinsResolveGWGammaToken = "example-gamma-grant"

	pinsResolveGWWork    = "/home/ada/Work"
	pinsResolveGWGlobex  = "/home/ada/Work/globex"
	pinsResolveGWAPI     = "/home/ada/Work/globex/api"
	pinsResolveGWAcme    = "/home/ada/Work/acme"
	pinsResolveGWWorkshp = "/home/ada/Workshop"
	pinsResolveGWNotes   = "/home/ada/Personal/notes"
)

// TestPinsResolveGatewayAccountIsAccountRouteResolve checks that the account the gateway sends each directory's request
// with is the account accountroute.Resolve chooses over the same pins and default. Serve's Pins.Resolve answers each
// directory with that same function, so the gateway and Pins.Resolve agree on every directory. Its subtests share one
// fake upstream and read its last request, so the test is not parallel.
func TestPinsResolveGatewayAccountIsAccountRouteResolve(t *testing.T) {
	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	snap := store.RoutesSnapshot{
		Routes:  dirAcctRegistry(fake.url()),
		Default: pinsResolveGWGamma,
		AccountTokens: map[string]string{
			pinsResolveGWAlpha: pinsResolveGWAlphaToken,
			pinsResolveGWBeta:  pinsResolveGWBetaToken,
			pinsResolveGWGamma: pinsResolveGWGammaToken,
		},
		Pins: []accountroute.Pin{
			{Dir: pinsResolveGWWork, Account: pinsResolveGWAlpha, Created: 1},
			{Dir: pinsResolveGWGlobex, Account: pinsResolveGWBeta, Created: 2},
		},
		Accounts: map[string]store.AccountRouting{
			pinsResolveGWAlpha: {Kind: store.KindSubscription},
			pinsResolveGWBeta:  {Kind: store.KindSubscription},
			pinsResolveGWGamma: {Kind: store.KindSubscription},
		},
	}
	routes := &dirAcctStore{snapshot: snap}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	for _, dir := range []string{pinsResolveGWAPI, pinsResolveGWAcme, pinsResolveGWWorkshp, pinsResolveGWNotes} {
		t.Run(dir, func(t *testing.T) {
			chosen := accountroute.Resolve(snap.Pins, snap.Default, dir).Account
			dirAcctPost(t, gw, systemBody(dir), nil)
			wantBearer(t, lastRequest(t, fake), snap.AccountTokens[chosen])
		})
	}
}

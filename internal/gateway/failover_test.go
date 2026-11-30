package gateway_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// The accounts, tokens, directories and sessions the failover tests serve are invented. work-1, work-2 and work-3 are
// subscription accounts of the group g-work, and billed-1 is a billed account of that group too. other is a
// subscription account of the group g-other, and solo is a subscription account in no group. work-1 holds the directory
// failoverDirWork1 by a pin, and solo holds failoverDirSolo. The session of each directory is named by its session id.
const (
	failoverNow        = 1_700_000_000
	failoverDirWork1   = "/example/work-1"
	failoverDirSolo    = "/example/solo"
	failoverSessionW1  = "example-session-work-1"
	failoverSessionSol = "example-session-solo"
	failoverPinHeader  = "X-Orrery-Account"
)

// failoverTokens returns each invented account mapped to the token the gateway holds for it.
func failoverTokens() map[string]string {
	return map[string]string{
		"work-1": "example-token-work-1",
		"work-2": "example-token-work-2",
		"work-3": "example-token-work-3",
		"other":  "example-token-other",
		"solo":   "example-token-solo",
	}
}

// failoverSnapshot is the route registry the failover tests serve: proxyRegistry, with the accounts above and their
// tokens, the pins and the session directories. The default is the caller's own login.
func failoverSnapshot() store.RoutesSnapshot {
	return store.RoutesSnapshot{
		Routes:        proxyRegistry(),
		AccountTokens: failoverTokens(),
		Accounts: map[string]store.AccountRouting{
			"work-1":   {Kind: store.KindSubscription, Group: "g-work"},
			"work-2":   {Kind: store.KindSubscription, Group: "g-work"},
			"work-3":   {Kind: store.KindSubscription, Group: "g-work"},
			"billed-1": {Kind: store.KindBilled, Seat: "bravo", Group: "g-work"},
			"other":    {Kind: store.KindSubscription, Group: "g-other"},
			"solo":     {Kind: store.KindSubscription},
		},
		Pins: []accountroute.Pin{
			{Dir: failoverDirWork1, Account: "work-1", Created: 1},
			{Dir: failoverDirSolo, Account: "solo", Created: 2},
		},
		Directories: map[string]string{
			failoverSessionW1:  failoverDirWork1,
			failoverSessionSol: failoverDirSolo,
		},
	}
}

// failoverReadings is a ReadingsReader whose answer the test sets between reloads.
type failoverReadings struct {
	mu   sync.Mutex
	rows []ledger.Reading
}

// set makes the next read answer with rows.
func (f *failoverReadings) set(rows ...ledger.Reading) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.rows = rows
}

// Readings answers with the rows that were set last.
func (f *failoverReadings) Readings(context.Context) ([]ledger.Reading, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.rows), nil
}

// failoverClock is the synthetic clock of the failover tests. Now reads at, which the test moves, and its waits are the
// re-reads Run begins, which the test fires one at a time.
type failoverClock struct {
	*reloadClock
	at time.Time
}

// Now answers the instant the test set.
func (c *failoverClock) Now() time.Time {
	return c.at
}

// failoverRead returns the reading of claim that account holds, with status, utilization and reset.
func failoverRead(account, claim, status string, utilization *float64, reset *int64) ledger.Reading {
	return ledger.Reading{Account: account, Claim: claim, Status: status, Utilization: utilization, Reset: reset}
}

// failoverLimit returns a reading that limits account on claim, rejected until failoverNow plus seconds.
func failoverLimit(account, claim string, seconds int64) ledger.Reading {
	return failoverRead(account, claim, "rejected", new(1.0), new(failoverNow+seconds))
}

// failoverHeadroom returns a reading of claim that account holds with status allowed, the utilization given and a reset
// ahead.
func failoverHeadroom(account, claim string, utilization float64) ledger.Reading {
	return failoverRead(account, claim, "allowed", new(utilization), new(int64(failoverNow+3600)))
}

// failoverFixture is one failover test's gateway: the readings it reads at each re-read, the clock it runs on, the
// re-reads it is moved through, the fake Anthropic it forwards to and the ledger it records to.
type failoverFixture struct {
	t        *testing.T
	gw       *gateway.Gateway
	readings *failoverReadings
	clock    *failoverClock
	run      *reloadRun
	upstream *fakeAnthropic
	ledger   *recordingLedger
}

// newFailoverFixture returns a fixture whose first readings are rows. Its gateway has loaded failoverSnapshot, and its
// re-reads are the ones the fixture fires.
func newFailoverFixture(t *testing.T, rows ...ledger.Reading) *failoverFixture {
	t.Helper()

	upstream := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	readings := &failoverReadings{}
	readings.set(rows...)
	clock := &failoverClock{reloadClock: newReloadClock(), at: time.Unix(failoverNow, 0)}
	recorder := &recordingLedger{}
	gw, err := gateway.New(gateway.Config{
		Routes:            fakeRoutes{snapshot: failoverSnapshot()},
		Ledger:            recorder,
		Readings:          readings,
		Clock:             clock,
		Interval:          reloadInterval,
		AnthropicUpstream: upstream.url(),
		Logger:            discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}

	return &failoverFixture{
		t:        t,
		gw:       gw,
		readings: readings,
		clock:    clock,
		run:      startReload(t, gw, clock.reloadClock),
		upstream: upstream,
		ledger:   recorder,
	}
}

// reload sets the readings the next re-read reads to rows, and runs that re-read.
func (f *failoverFixture) reload(rows ...ledger.Reading) {
	f.t.Helper()

	f.readings.set(rows...)
	f.run.fire()
}

// serve sends one Messages request for the session, from loopback with the account pin header set to pin when pin is
// not empty, and returns the Authorization the upstream received for it. The caller's own credential is sent when the
// request names no session that holds a directory and no pin, so it reaches the upstream unchanged.
func (f *failoverFixture) serve(session, pin string) string {
	f.t.Helper()

	before := len(f.upstream.requests())
	req := newProxyRequest(f.t, http.MethodPost, "/v1/messages", plainBody)
	req.Header.Set("Authorization", callerAuthorization)
	req.Header.Set(patchbayKeyHeader, exampleCallerKey)
	if session != "" {
		req.Header.Set(dirAcctSessionHeader, session)
	}
	if pin != "" {
		req.Header.Set(failoverPinHeader, pin)
		req.RemoteAddr = loopbackPeer
	}
	rec := httptest.NewRecorder()
	f.gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("status = %d; want 200 from the fake Anthropic", rec.Code)
	}

	seen := f.upstream.requests()
	if len(seen) != before+1 {
		f.t.Fatalf("the fake Anthropic received %d requests; want %d", len(seen), before+1)
	}

	return seen[before].header.Get("Authorization")
}

// lastStart returns the Start the ledger was given last.
func (f *failoverFixture) lastStart() ledger.Start {
	f.t.Helper()

	starts := f.ledger.startsSeen()
	if len(starts) == 0 {
		f.t.Fatal("the ledger was given no Start")
	}

	return starts[len(starts)-1]
}

// bearer returns the Authorization a forward request carries for the account's token.
func bearer(account string) string {
	return "Bearer " + failoverTokens()[account]
}

// requireRow fails the test unless the last Start records the account the request ran on, the account its directory
// resolved to, and the reason it has.
func (f *failoverFixture) requireRow(account, resolved, reason string) {
	f.t.Helper()

	start := f.lastStart()
	if start.Account != account || start.ResolvedAccount != resolved || start.Reason != reason {
		f.t.Errorf("ledger row account %q, resolved %q, reason %q; want account %q, resolved %q, reason %q",
			start.Account, start.ResolvedAccount, start.Reason, account, resolved, reason)
	}
}

func TestGatewayFailoverMovesToMostHeadroomInGroup(t *testing.T) {
	t.Parallel()

	for _, claim := range []string{"5h", "7d", "7d_oi"} {
		t.Run(claim, func(t *testing.T) {
			t.Parallel()

			f := newFailoverFixture(t,
				failoverLimit("work-1", claim, 600),
				failoverHeadroom("work-2", claim, 0.6),
				failoverHeadroom("work-3", claim, 0.2),
				failoverHeadroom("other", claim, 0),
				failoverHeadroom("billed-1", claim, 0),
			)

			if got := f.serve(failoverSessionW1, ""); got != bearer("work-3") {
				t.Fatalf("upstream Authorization = %q; want the token of work-3, the group's most headroom", got)
			}
			start := f.lastStart()
			if start.Directory != failoverDirWork1 {
				t.Errorf("ledger directory = %q; want %q", start.Directory, failoverDirWork1)
			}
			f.requireRow("work-3", "work-1", fmt.Sprintf("failover %s until %d", claim, failoverNow+600))
		})
	}
}

func TestGatewayFailoverKeepsChoiceUntilItLimits(t *testing.T) {
	t.Parallel()

	const reset = failoverNow + 600
	limitWork1 := failoverLimit("work-1", "5h", 600)
	f := newFailoverFixture(t,
		limitWork1,
		failoverHeadroom("work-2", "5h", 0.6),
		failoverHeadroom("work-3", "5h", 0.2),
	)

	if got := f.serve(failoverSessionW1, ""); got != bearer("work-3") {
		t.Fatalf("first request: upstream Authorization = %q; want work-3, the most headroom", got)
	}
	f.requireRow("work-3", "work-1", fmt.Sprintf("failover 5h until %d", reset))

	// work-1 stays limited, and work-2 now has the most headroom, but work-3 has not limited: the choice is kept.
	f.reload(limitWork1, failoverHeadroom("work-2", "5h", 0), failoverHeadroom("work-3", "5h", 0.9))
	if got := f.serve(failoverSessionW1, ""); got != bearer("work-3") {
		t.Fatalf("kept request: upstream Authorization = %q; want work-3 kept while work-3 is not limited", got)
	}
	f.requireRow("work-3", "work-1", fmt.Sprintf("failover 5h until %d", reset))

	// work-3 is limited in turn, so the request chooses again, and the only account with headroom left is work-2.
	f.reload(limitWork1, failoverHeadroom("work-2", "5h", 0), failoverLimit("work-3", "5h", 900))
	if got := f.serve(failoverSessionW1, ""); got != bearer("work-2") {
		t.Fatalf("chosen again: upstream Authorization = %q; want work-2 once work-3 is limited", got)
	}
	f.requireRow("work-2", "work-1", fmt.Sprintf("failover 5h until %d", reset))

	// The reset of work-1's limit passes, so the limit lifts and the request goes back to work-1 with no reason.
	f.clock.at = time.Unix(reset, 0)
	if got := f.serve(failoverSessionW1, ""); got != bearer("work-1") {
		t.Fatalf("lifted: upstream Authorization = %q; want work-1 once its limit lifts", got)
	}
	f.requireRow("work-1", "work-1", "")
}

func TestGatewayFailoverNoTargetInGroupStaysOnItself(t *testing.T) {
	t.Parallel()

	// work-2 and work-3 are limited on 7d, so the group has no account with headroom. billed-1 and other have headroom,
	// but a billed account and another group's account are never taken.
	f := newFailoverFixture(t,
		failoverLimit("work-1", "5h", 600),
		failoverLimit("work-2", "7d", 600),
		failoverLimit("work-3", "7d", 600),
		failoverHeadroom("billed-1", "5h", 0),
		failoverHeadroom("other", "5h", 0),
	)

	if got := f.serve(failoverSessionW1, ""); got != bearer("work-1") {
		t.Fatalf("upstream Authorization = %q; want work-1, which has no target", got)
	}
	f.requireRow("work-1", "work-1", "")
}

func TestGatewayFailoverUngroupedAccountStaysOnItself(t *testing.T) {
	t.Parallel()

	// solo is limited and in no group. work-2 is in another group with full headroom, and is never taken.
	f := newFailoverFixture(t,
		failoverLimit("solo", "5h", 600),
		failoverHeadroom("work-2", "5h", 0),
	)

	if got := f.serve(failoverSessionSol, ""); got != bearer("solo") {
		t.Fatalf("upstream Authorization = %q; want solo, which is ungrouped", got)
	}
	f.requireRow("solo", "solo", "")
}

func TestGatewayFailoverHeaderPinAndCallerLoginNeverFailOver(t *testing.T) {
	t.Parallel()

	f := newFailoverFixture(t,
		failoverLimit("work-1", "5h", 600),
		failoverHeadroom("work-2", "5h", 0),
	)

	if got := f.serve(failoverSessionW1, "work-1"); got != bearer("work-1") {
		t.Fatalf("header pin: upstream Authorization = %q; want work-1 though it is limited", got)
	}
	f.requireRow("work-1", "work-1", "")

	if got := f.serve("", ""); got != callerAuthorization {
		t.Fatalf("caller's own login: upstream Authorization = %q; want the caller's own credential", got)
	}
	if start := f.lastStart(); start.Reason != "" || start.ResolvedAccount != "" {
		t.Errorf("caller's own login: ledger reason %q, resolved %q; want none", start.Reason, start.ResolvedAccount)
	}
}

func TestGatewayFailoverLimitNeedsResetAhead(t *testing.T) {
	t.Parallel()

	// work-1's reading is rejected, but its reset is not ahead of now, so work-1 is not limited and keeps its requests.
	past := failoverRead("work-1", "5h", "rejected", new(1.0), new(int64(failoverNow)))
	f := newFailoverFixture(t, past, failoverHeadroom("work-2", "5h", 0))

	if got := f.serve(failoverSessionW1, ""); got != bearer("work-1") {
		t.Fatalf("upstream Authorization = %q; want work-1, whose reset has not come ahead", got)
	}
	f.requireRow("work-1", "work-1", "")
}

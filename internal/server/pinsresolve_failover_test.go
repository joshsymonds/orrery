package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/accountroute"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The accounts, directories and instant the failover Resolve tests use are invented. work-1, work-2 and work-3 are
// subscription accounts of one group, and other is an ungrouped subscription account. work-1 is pinned to
// failoverWork1. The tests judge at failoverNow, in unix seconds.
const (
	failoverNow    = 1_700_000_000
	failoverHost   = "example-host"
	failoverWork1  = "/example/work-1"
	failoverOther  = "/example/other"
	failoverGroup  = "g-work"
	failoverSeat   = "example-seat"
	failoverModel  = "example-model"
	failoverPinned = "work-1"
)

// failoverClock is the synthetic clock of the Resolve tests. Now is the instant it holds, and no wait it begins ever
// fires, since a Resolve waits on no clock.
type failoverClock struct {
	now time.Time
}

// Now answers the instant the clock holds.
func (c failoverClock) Now() time.Time {
	return c.now
}

// After returns a channel that never receives.
func (failoverClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// failoverSetup is one failover Resolve test's serve: the store the accounts and pins are written to, the ledger the
// requests and readings are written to, and the Pins client of the server over both.
type failoverSetup struct {
	t      *testing.T
	ctx    context.Context
	store  *store.Store
	ledger *ledger.Ledger
	pins   orreryv1connect.PinsClient
}

// newFailoverSetup returns a failoverSetup over a store with the accounts and pin above, a ledger beside it, and a
// Pins service that judges at failoverNow.
func newFailoverSetup(t *testing.T) failoverSetup {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})

	for _, id := range []string{"work-1", "work-2", "work-3", "other"} {
		if _, err := st.AddAccount(ctx, store.NewAccount{
			ID: id, Name: id, Provider: "anthropic", Token: "example-token-" + id, Created: 1,
		}); err != nil {
			t.Fatalf("AddAccount %s: %v", id, err)
		}
	}
	group := store.NewAccountGroup{ID: failoverGroup, Name: "Work", Colour: "green"}
	if _, err := st.AddAccountGroup(ctx, group); err != nil {
		t.Fatalf("AddAccountGroup: %v", err)
	}
	for _, id := range []string{"work-1", "work-2", "work-3"} {
		if _, err := st.SetAccountGroup(ctx, id, failoverGroup); err != nil {
			t.Fatalf("SetAccountGroup %s: %v", id, err)
		}
	}
	pin := accountroute.Pin{Dir: failoverWork1, Account: failoverPinned, Created: 1}
	if _, err := st.PutPin(ctx, pin, ""); err != nil {
		t.Fatalf("PutPin: %v", err)
	}

	led, err := ledger.Open(ctx, ledger.Path(path))
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := led.Close(); err != nil {
			t.Errorf("Close ledger: %v", err)
		}
	})

	clock := failoverClock{now: time.Unix(failoverNow, 0)}
	mux := http.NewServeMux()
	pinsPath, pinsService := newPinsHandler(
		store.NewReader(path), failoverHost, nil, 0, rpcretry.Clock(clock), ledger.NewReader(ledger.Path(path)),
	)
	mux.Handle(pinsPath, pinsService)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return failoverSetup{
		t:      t,
		ctx:    ctx,
		store:  st,
		ledger: led,
		pins:   orreryv1connect.NewPinsClient(srv.Client(), srv.URL),
	}
}

// writeRequest records a request of account that ran at started, under resolved, with reason, and finishes it with
// claims. The request's reading of each claim it carries is the reading its account holds at started.
func (s failoverSetup) writeRequest(account, resolved, reason string, started int64, claims ...ledger.Claim) {
	s.t.Helper()
	id, err := s.ledger.Start(s.ctx, ledger.Start{
		Account: account, Seat: failoverSeat, Context: "main", RequestedModel: failoverModel,
		Directory: failoverWork1, ResolvedAccount: resolved, Reason: reason, StartedAt: started,
	})
	if err != nil {
		s.t.Fatalf("ledger Start: %v", err)
	}
	if err := s.ledger.Finish(s.ctx, id, ledger.Finish{
		CompletedAt: started, ResolvedModel: failoverModel, Claims: claims,
	}); err != nil {
		s.t.Fatalf("ledger Finish: %v", err)
	}
}

// failoverFiveHourReading returns the 5h claim a request of an account reports, with status and utilization, and a
// reset ten minutes after failoverNow.
func failoverFiveHourReading(status string, utilization float64) ledger.Claim {
	return ledger.Claim{Name: "5h", Status: status, Utilization: new(utilization), Reset: new(int64(failoverNow + 600))}
}

// resolveEntry asks the Pins service to resolve dir and returns the one entry it answers.
func (s failoverSetup) resolveEntry(dir string) *orreryv1.PinsResolveEntry {
	s.t.Helper()
	resolved, err := s.pins.Resolve(s.ctx, connect.NewRequest(&orreryv1.PinsResolveRequest{Dir: dir}))
	if err != nil {
		s.t.Fatalf("Resolve %s: %v", dir, err)
	}
	entries := resolved.Msg.GetEntries()
	if len(entries) != 1 {
		s.t.Fatalf("Resolve %s answered %d entries; want 1", dir, len(entries))
	}

	return entries[0]
}

// requireFallback fails the test unless entry reports the fallback account, claim and reset given, or none when
// account is empty.
func requireFallback(t *testing.T, entry *orreryv1.PinsResolveEntry, account, claim string, until int64) {
	t.Helper()
	got := [3]any{entry.GetFallbackAccount(), entry.GetFallbackClaim(), entry.GetFallbackUntil()}
	want := [3]any{account, claim, until}
	if got != want {
		t.Errorf("Resolve(%s) fallback = account %q, claim %q, until %d; want account %q, claim %q, until %d",
			entry.GetDir(), got[0], got[1], got[2], want[0], want[1], want[2])
	}
}

func TestGatewayFailoverPinsResolveReportsLiveChoice(t *testing.T) {
	t.Parallel()

	s := newFailoverSetup(t)
	s.writeRequest("work-1", "work-1", "", failoverNow-100,
		failoverFiveHourReading("rejected", 1))
	s.writeRequest("work-2", "work-2", "", failoverNow-100,
		failoverFiveHourReading("allowed", 0.6))
	s.writeRequest("work-3", "work-3", "", failoverNow-100,
		failoverFiveHourReading("allowed", 0.2))

	entry := s.resolveEntry(failoverWork1)
	if entry.GetAccount() != "work-1" || entry.GetPin() != failoverWork1 {
		t.Fatalf("Resolve(%s) = account %q, pin %q; want work-1 held by its pin", failoverWork1,
			entry.GetAccount(), entry.GetPin())
	}
	requireFallback(t, entry, "work-3", "5h", failoverNow+600)
}

func TestGatewayFailoverPinsResolveReportsNewestLedgerFailover(t *testing.T) {
	t.Parallel()

	s := newFailoverSetup(t)
	s.writeRequest("work-1", "work-1", "", failoverNow-300,
		failoverFiveHourReading("rejected", 1))
	s.writeRequest("work-2", "work-2", "", failoverNow-300,
		failoverFiveHourReading("allowed", 0.6))
	s.writeRequest("work-3", "work-3", "", failoverNow-300,
		failoverFiveHourReading("allowed", 0.2))
	// The older failover row is still ahead, and the newer one's reset has passed, so the older row is the fallback
	// though the live choice is work-3.
	s.writeRequest("work-2", "work-1", fmt.Sprintf("failover 5h until %d", failoverNow+600), failoverNow-200,
		failoverFiveHourReading("allowed", 0.6))
	s.writeRequest("work-3", "work-1", fmt.Sprintf("failover 7d until %d", failoverNow-1), failoverNow-100,
		failoverFiveHourReading("allowed", 0.2))

	entry := s.resolveEntry(failoverWork1)
	requireFallback(t, entry, "work-2", "5h", failoverNow+600)
}

func TestGatewayFailoverPinsResolveNoFallbackWhenLimitLifts(t *testing.T) {
	t.Parallel()

	s := newFailoverSetup(t)
	s.writeRequest("work-1", "work-1", "", failoverNow-100,
		failoverFiveHourReading("allowed", 0.1))
	s.writeRequest("work-3", "work-3", "", failoverNow-100,
		failoverFiveHourReading("allowed", 0.2))

	requireFallback(t, s.resolveEntry(failoverWork1), "", "", 0)
	requireFallback(t, s.resolveEntry(failoverOther), "", "", 0)
}

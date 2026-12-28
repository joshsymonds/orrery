package fleet_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestOwnerReservationOrdersWorkerProbe(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	ctx := t.Context()
	y.join(hostA())
	y.enqueue(job("first", size(1, 1, 0)), job("other", size(1, 1, 0)))
	round := y.round()
	first, other := admitted(t, round, "first"), admitted(t, round, "other")
	for _, r := range []fleet.Reservation{first, other} {
		_, err := y.Launch(ctx, r.Ticket, r.Boot)
		y.must(err)
		y.must(y.CheckStart(ctx, r.Ticket))
	}
	change := y.policyChange("a", "reserve", epoch().Add(time.Hour))
	y.must(y.BeginProbe(ctx, first.Ticket))
	// The probe may already be in flight, including after losing the reply.
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	wantErr(t, "unresolved start", y.ApplyPolicy(ctx, change), fleet.ErrBusy)
	_, err := y.Started(ctx, first.Ticket)
	y.must(err)
	y.must(y.ApplyPolicy(ctx, change))
	if err = y.BeginProbe(ctx, other.Ticket); err == nil {
		t.Fatal("stale permission survived owner reservation")
	}
	snap := y.snapshot()
	if snap.Totals.Launches != 1 || len(snap.Live) != 2 || snap.Live[0].Phase != fleet.Running {
		t.Fatal(snap)
	}
}

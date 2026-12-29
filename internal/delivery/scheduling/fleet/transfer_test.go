package fleet_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestTransferOrdersPolicyEdits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	y.join(hostA())
	y.enqueue(job("send", size(1, 1, 0)))
	r := admitted(t, y.round(), "send")
	send := func() error { return y.BeginTransfer(ctx, r.Ticket, "a", "orrery") }
	wantErr(t, "before grant", send(), fleet.ErrFenced)
	_, err := y.Launch(ctx, r.Ticket, r.Boot)
	y.must(err)
	y.must(send())
	owner := fleet.New(y.storage, y.policy, y.clock.now)
	y.must(owner.ApplyPolicy(ctx, y.changeProject("a", "prefer", "other")))
	y.must(owner.ApplyPolicy(ctx, y.changeProject("a", "exclude", "other")))
	exclude := y.changeProject("a", "exclude", "orrery")
	wantErr(t, "during send", owner.ApplyPolicy(ctx, exclude), fleet.ErrTransferring)
	wantErr(t, "only", owner.ApplyPolicy(ctx, y.changeProject("a", "only", "third")), fleet.ErrBusy)
	reserve := y.policyChange("a", "reserve", epoch().Add(time.Hour))
	wantErr(t, "reserve", owner.ApplyPolicy(ctx, reserve), fleet.ErrBusy)
	if snap := y.snapshot(); len(snap.Hosts[0].Owner.Probes) != 0 || snap.Totals.Launches != 0 {
		t.Fatal("transfer counted as a possible start", snap)
	}
	y.must(y.EndTransfer(ctx, r.Ticket))
	y.must(owner.ApplyPolicy(ctx, exclude))
	wantErr(t, "next send", send(), fleet.ErrFenced)
}

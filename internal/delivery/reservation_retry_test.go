package delivery

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestLostReservationWithdrawal(t *testing.T) {
	f := newCaptureFixture(t)
	var lost, reprobed atomic.Bool
	var withdrawn atomic.Value
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == probeCommand && withdrawn.Load() == q.Execution {
			reprobed.Store(true)
		}
		answer, err := idleNode(ctx, root, scope, q)
		if err == nil && q.Operation == cancelCommand && lost.CompareAndSwap(false, true) {
			if !exists(filepath.Join(root, "delivery", "commands", q.Execution), "cancel") || answer.Acknowledged != 0 {
				t.Error("expected durable cancellation before acceptance")
			}
			withdrawn.Store(q.Execution)
			return nil, errors.New("lost withdrawal reply")
		}
		return answer, err
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	dir, o, fl, target, _ := f.authorityFlight(t)
	a := o.workerAttempt(fl)
	j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
	if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if r, err := f.beforeProbe(ctx, dir, a, target, fl); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if err := f.reserveBuilder(ctx); err != nil {
		t.Fatal(err)
	}
	if r, err := f.sendScheduled(ctx, dir, a, target, fl); err == nil || r != nil || !lost.Load() {
		t.Fatal(r, err, lost.Load())
	}
	snap, err := f.ledger.Active(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.ledger.ApplyPolicy(ctx, fleet.PolicyChange{Host: "builder", Revision: snap.Hosts[0].Owner.Revision, Message: "release", Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if err = f.drive(ctx, fl.Reservation, nil); err != nil {
		t.Fatal(err)
	}
	f.planning(t)
	s := f.advanceUntil(t, nil, func(s *state) bool {
		got := s.attempt("run")
		return got.Ended != 0 && got.Placement.Cleaned
	})
	got := s.attempt("run")
	if got.Status.Phase != passed || got.Execution == a.Execution || got.Placement.Launches != 1 || reprobed.Load() {
		t.Fatal("reprobed", reprobed.Load(), got)
	}
}

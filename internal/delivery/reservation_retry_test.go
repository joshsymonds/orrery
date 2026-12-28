package delivery

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestLostReservationWithdrawal(t *testing.T) {
	f := newCaptureFixture(t)
	var reprobed atomic.Bool
	var withdrawn atomic.Pointer[string]
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if id := withdrawn.Load(); q.Operation == probeCommand && id != nil && *id == q.Execution {
			reprobed.Store(true)
		}
		answer, err := idleNode(ctx, root, scope, q)
		if err == nil && q.Operation == cancelCommand && withdrawn.CompareAndSwap(nil, &q.Execution) {
			if !exists(filepath.Join(root, "delivery", "commands", q.Execution), "cancel") || answer.Acknowledged != 0 {
				t.Error("expected durable cancellation before acceptance")
			}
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
	if r, err := f.sendScheduled(ctx, dir, a, target, fl); err == nil || r != nil || withdrawn.Load() == nil {
		t.Fatal("expected lost withdrawal reply", r, err)
	}
	snap, err := f.ledger.Active(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release := fleet.PolicyChange{
		Host: "builder", Revision: snap.Hosts[0].Owner.Revision, Message: "release", Action: "cancel",
	}
	if err = f.ledger.ApplyPolicy(ctx, release); err != nil {
		t.Fatal(err)
	}
	if err = f.drive(ctx, fl.Reservation, nil); err != nil {
		t.Fatal(err)
	}
	original, err := readReceipt(dir)
	if err != nil || original.Replace != replaceNever || original.Acknowledged != 0 ||
		original.Fence != fl.Reservation.Ticket.Fence || !strings.Contains(original.Limit, string(fleet.ReasonReserved)) {
		t.Fatal(original, err)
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

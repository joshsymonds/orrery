package delivery

import (
	"context"
	"errors"
	"math"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

type lostInterruptReply struct{ fleet.Storage }

func (s lostInterruptReply) Save(ctx context.Context, version int64, data []byte) error {
	if err := s.Storage.Save(ctx, version, data); err != nil {
		return errors.Join(err)
	}
	return errors.New("lost reply")
}

func TestRosterMutationInterruptReplay(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	h := fleet.Host{ID: "node", Platform: "linux", Capacity: resources(1, 1, 0, nil)}
	if err := f.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	observe := func(c *Controller, boot string) {
		t.Helper()
		if _, err := c.ledger.Observe(ctx, fleet.Observation{Host: h.ID, Boot: boot, At: c.now()}); err != nil {
			t.Fatal(err)
		}
	}
	observe(f.Controller, "old")
	f.ledger = fleet.New(lostInterruptReply{ledgerStorage{f.db}}, fleet.DefaultPolicy(), f.now)
	req := &v1.FleetRequest{OperationId: "loss", Action: &v1.FleetRequest_Interrupt{Interrupt: h.ID}}
	if err := f.changeFleet(ctx, req); err == nil {
		t.Fatal("expected lost reply")
	}
	c := f.restarted()
	st, err := c.hostStatus(ctx, h.ID)
	if err != nil || st == nil || st.Boot != "" {
		t.Fatalf("interrupt did not retire original boot: %+v, %v", st, err)
	}
	observe(c, "new")
	conflict := &v1.FleetRequest{OperationId: req.OperationId, Action: &v1.FleetRequest_Interrupt{Interrupt: "other"}}
	if err := c.changeFleet(ctx, conflict); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("conflicting replay: %v", err)
	}
	if err := c.changeFleet(ctx, req); err != nil {
		t.Fatal(err)
	}
	st, err = c.hostStatus(ctx, h.ID)
	if err != nil || st == nil || st.Boot != "new" {
		t.Fatalf("replacement after replay %+v, %v", st, err)
	}
}

func TestRosterMutationCapacity(t *testing.T) {
	t.Parallel()
	c := new(Controller)
	for _, n := range []int64{-1, math.MinInt64} {
		for _, h := range []*v1.FleetHost{{StorageMib: n}, {ProtectedCpus: n}, {ProtectedMemoryMib: n}, {ProtectedStorageMib: n}} {
			h.Name, h.Cpus, h.MemoryMib = "node", 1, 1
			if err := c.checkHost(h); err == nil {
				t.Errorf("accepted %v", h)
			}
		}
	}
}

func TestRosterMutationReportedSeen(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "node", Cpus: 1, MemoryMib: 1, Seen: 123},
	)
	view, err := f.fleetView(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := view.Hosts[0].Seen; got != 0 {
		t.Fatalf("unobserved host reports seen %d", got)
	}
}

package delivery

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestSetupStorageRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := fleetChange{Enroll: &enrolled{}}
	p.Enroll.Target.Platform = "linux/amd64"
	h := p.host(&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	h.Projects = []string{"p"}
	l := fleet.New(new(fleet.Memory), fleet.DefaultPolicy(), time.Now)
	if err := l.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	observe := func(available int64, work map[string]int64) {
		t.Helper()
		snap, err := l.Active(ctx)
		if err != nil {
			t.Fatal(err)
		}
		s := hostSample{AvailableStorage: available, WorkStorage: work}
		o := fleet.Observation{Host: h.ID, Boot: "boot", At: time.Now(), Usage: map[int64]fleet.Resources{}}
		s.observeStorage(snap, &o)
		if _, err = l.Observe(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	schedule := func(n int) []fleet.Reservation {
		t.Helper()
		round, err := l.Schedule(ctx)
		if err != nil || len(round.Admitted) != n {
			t.Fatalf("want %d admissions, got %+v, %v", n, round, err)
		}
		return round.Admitted
	}
	q := fleet.Request{
		ID: "pack", Project: "p", Platform: h.Platform, Limit: time.Minute,
		Need: resources(1, 512, 0, nil), SetupStorage: 2 * mebibyte,
	}
	if err := l.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	observe(0, nil)
	schedule(0)
	observe(mebibyte, nil)
	schedule(0)
	observe(8*mebibyte, nil)
	r := schedule(1)[0]
	if _, err := l.Launch(ctx, r.Ticket, r.Boot); err != nil {
		t.Fatal(err)
	}
	observe(0, map[string]int64{q.ID: 3 * mebibyte})
	receipt := fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: time.Now(), Outcome: fleet.OutcomeSucceeded}
	if _, err := l.Finish(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Release(ctx, r.Ticket); err != nil {
		t.Fatal(err)
	}
	q.ID = "next"
	if err := l.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	schedule(0)
	observe(8*mebibyte, nil)
	schedule(1)
	q.ID, q.Need.Storage = "explicit", mebibyte
	if err := l.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	schedule(0)
}

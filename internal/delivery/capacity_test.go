package delivery

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestObservedStorage(t *testing.T) {
	f := newCaptureFixture(t)
	pack := make([]byte, 7*mebibyte)
	if _, err := rand.Read(pack); err != nil {
		t.Fatal(err)
	}
	var staged atomic.Bool
	node := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		work := filepath.Join(root, "delivery", "commands", "busy", "work")
		if staged.Load() {
			if err := os.MkdirAll(work, 0o700); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(work, packFile), pack, 0o600); err != nil {
				return nil, err
			}
		} else if err := os.RemoveAll(work); err != nil {
			return nil, err
		}
		a, err := NodeCommand(ctx, root, scope, q)
		if err == nil && a.Sample != nil {
			// External CPU and memory load must not decide admission.
			a.Sample.BusyNanos, a.Sample.Rate, a.Sample.Memory = 0, 0, 0
		}
		return a, err
	}
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: node},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192, StorageMib: 8},
	)
	ctx := t.Context()
	if err := f.observeHost(ctx, "builder"); err != nil {
		t.Fatal(err)
	}
	snap, err := f.ledger.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h := snap.Hosts[0].Host
	h.Projects = []string{"p"}
	if err = f.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	q := fleet.Request{
		ID:       "busy",
		Project:  "p",
		Platform: h.Platform,
		Limit:    time.Minute,
		Need:     resources(1, 512, 1, nil),
	}
	if err = f.ledger.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	round, err := f.ledger.Schedule(ctx)
	if err != nil || len(round.Admitted) != 1 {
		t.Fatal(round, err)
	}
	r := round.Admitted[0]
	if _, err = f.ledger.Launch(ctx, r.Ticket, r.Boot); err != nil {
		t.Fatal(err)
	}
	for _, present := range []bool{true, false} {
		staged.Store(present)
		if err = f.observeHost(ctx, h.ID); err != nil {
			t.Fatal(err)
		}
		snap, err = f.ledger.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		st := snap.Hosts[0]
		if snap.Live[0].Peak.Storage < 7*mebibyte || st.Free.Storage > mebibyte || st.Unmanaged.Storage != 0 {
			t.Fatalf(
				"pack present %t: peak %d, free %d, unmanaged %d",
				present,
				snap.Live[0].Peak.Storage,
				st.Free.Storage,
				st.Unmanaged.Storage,
			)
		}
	}
	q.ID, q.Need.Storage = "next", 4*mebibyte
	if err = f.ledger.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	if round, err = f.ledger.Schedule(ctx); err != nil || len(round.Admitted) > 0 {
		t.Fatal(round, err)
	}
}

func TestObservedStorageHeadroom(t *testing.T) {
	t.Parallel()
	h := fleet.Host{ID: "h", Capacity: resources(1, 512, 8, nil)}
	snap := fleet.Snapshot{
		Hosts: []fleet.HostStatus{{Host: h}},
		Live:  []fleet.Reservation{{Host: h.ID, Ticket: fleet.Ticket{Request: "run", Fence: 1}}},
	}
	for available, want := range map[int64]int64{10: 1, 2: 3} {
		s := hostSample{
			AvailableStorage: available * mebibyte,
			WorkStorage:      map[string]int64{"run": 3 * mebibyte, "other": mebibyte},
		}
		o := fleet.Observation{Host: h.ID, Usage: map[int64]fleet.Resources{1: {MilliCPU: 500}}}
		s.observeStorage(snap, &o)
		if o.Unmanaged.Storage != want*mebibyte || o.Usage[1].Storage != 3*mebibyte || o.Usage[1].MilliCPU != 500 {
			t.Errorf("available %d MiB: %+v", available, o)
		}
	}
}

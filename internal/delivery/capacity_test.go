package delivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/fstest"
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
		a, err := idleNode(ctx, root, scope, q)
		if err != nil || a.Sample == nil {
			return a, err
		}
		var sample hostSample
		if err := sample.measureStorage(a.Root); err != nil {
			return nil, err
		}
		a.Sample.AvailableStorageBytes, a.Sample.WorkStorageBytes = sample.AvailableStorage, sample.WorkStorage
		return a, nil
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
	for available, want := range map[int64]int64{10: 1, 2: 3, 1: 4, 0: 8} {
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

func TestObservedStorageUnreadableCheckout(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	ctx := t.Context()
	q := &wire.CommandWork{Operation: sampleCommand, Execution: "sample"}
	want, err := idleNode(ctx, state, "", q)
	if err != nil {
		t.Fatal(err)
	}
	commands := filepath.Join(want.Root, "commands")
	locked := filepath.Join(commands, "broken", "work", "checkout", "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("worker can read mode-000 directories")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	other := filepath.Join(commands, "other", "tmp")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "data"), []byte("allocated"), 0o600); err != nil {
		t.Fatal(err)
	}
	answer, err := NodeCommand(ctx, state, "", q)
	if err != nil {
		t.Fatal(err)
	}
	s := answer.Sample
	if s.GetRoot() != want.Sample.Root || s.Boot != want.Sample.Boot || s.Platform != want.Sample.Platform {
		t.Fatalf("lost target identity: %v", s)
	}
	if s.AvailableStorageBytes != 0 || s.WorkStorageBytes["other"] <= 0 {
		t.Fatalf("incomplete storage sample: %v", s)
	}
	if _, err := NodeCommand(
		ctx,
		state,
		"",
		&wire.CommandWork{Operation: cleanCommand, Execution: "broken"},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(locked); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout remains after cleanup: %v", err)
	}
	after, err := NodeCommand(ctx, state, "", q)
	if err != nil {
		t.Fatal(err)
	}
	if after.Sample.AvailableStorageBytes <= 0 || after.Sample.WorkStorageBytes["other"] <= 0 {
		t.Fatalf("storage after cleanup: %v", after.Sample)
	}
}

func TestGlanceExcludesReapedWorker(t *testing.T) {
	t.Parallel()
	first := fullSample{
		hostSample: hostSample{Placed: using(time.Second), Busy: time.Second},
		processes:  map[int]hostProcess{1: {own: ticks(5)}},
	}
	second, err := sampleHost(fstest.MapFS{
		"proc/stat":    {Data: []byte("cpu 120 0 0 0 0\n")},
		"proc/meminfo": {Data: []byte("MemTotal: 1024 kB\n")},
		// The parent spent ten more ticks itself and waited for a worker that spent 110.
		"proc/1/stat": {Data: []byte("1 (parent) S 0 0 0 0 0 0 0 0 0 0 10 5 100 10 0 0 0 0 0 0 0\n")},
	}, "/worker")
	if err != nil {
		t.Fatal(err)
	}
	if got := glanceSample(first, second, glance); got.Rate != 500 || got.Heaviest != "parent" {
		t.Errorf("parent alone should contribute 500 milliCPU, got %+v", got)
	}
}

func TestStorageProbeIsNotInterference(t *testing.T) {
	t.Parallel()
	var first hostSample
	if err := json.Unmarshal(
		[]byte(`{"boot":"one","storageCpu":1500000000,"placed":{"1":{"cpu":1000000000}}}`),
		&first,
	); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []time.Duration{0, 2 * time.Second} {
		w := newHostWatch()
		at := time.Unix(1, 0)
		w.add("a", first, at, []int64{1})
		now := hostSample{
			Boot:   "one",
			Busy:   2500*time.Millisecond + extra,
			Placed: map[int64]placedUse{1: {CPU: 2 * time.Second}},
		}
		if got := w.add("a", now, at.Add(4*time.Second), []int64{1}); (got > 250) != (extra > 0) {
			t.Errorf("external CPU %s, reported %d milliCPU", extra, got)
		}
	}
}

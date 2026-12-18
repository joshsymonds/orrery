package store

import (
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR3_NodeSampleRetention(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "retention.db")
	seedMigrated(t, path)
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	// db is the single writer connection used by SaveHostHealth, not the read pool.
	var foreignKeys int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM pg_constraint WHERE contype='f'").
		Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 0 {
		t.Fatalf("writer foreign_keys = %d, need off to test explicit pruning", foreignKeys)
	}
	t.Logf("writer foreign_keys = %d (off)", foreignKeys)

	first := time.Unix(1_700_000_000, 0)
	boundary := first.Add(EventRetention)
	saveNode := func(host, id string, received time.Time) *fleetv1.FleetSample {
		t.Helper()
		observed := received.Add(-time.Minute)
		sample := &fleetv1.FleetSample{
			Machine:  &fleetv1.FleetMachine{MachineId: host, Incarnation: "boot-1"},
			SampleId: id, Source: "node", Observed: timestamppb.New(observed),
		}
		data, err := proto.Marshal(&fleetv1.Health{
			Time: sample.Observed, StatsUnread: "not configured", Readings: &fleetv1.HostReadings{Sample: sample},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveHostHealth(ctx, host, observed, received, data); err != nil {
			t.Fatal(err)
		}
		sample.Received = timestamppb.New(received)
		return sample
	}
	checkRows := func(stage, wantIDs string, wantHealth int) {
		t.Helper()
		var ids string
		const query = `SELECT string_agg(sample_id, ',' ORDER BY sample_id) FROM signal_samples`
		if err := s.read.QueryRowContext(ctx, query).Scan(&ids); err != nil {
			t.Fatal(err)
		}
		var n int
		const countHealth = `SELECT count(*) FROM host_health WHERE host = $1`
		if err := s.read.QueryRowContext(ctx, countHealth, "alpha").Scan(&n); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: physical sample IDs = [%s], alpha health rows = %d", stage, ids, n)
		if ids != wantIDs || n != wantHealth {
			t.Fatalf("want IDs [%s] and %d alpha health rows", wantIDs, wantHealth)
		}
	}

	saveNode("alpha", "node-old", first)
	checkRows("initial", "node-old", 1)
	standalone := &fleetv1.FleetSample{
		Machine:  &fleetv1.FleetMachine{MachineId: "beta", Incarnation: "boot-1"},
		SampleId: "standalone-old", Source: "ssh", Observed: timestamppb.New(first), Received: timestamppb.New(first),
	}
	if err := s.SaveSample(ctx, standalone, nil); err != nil {
		t.Fatal(err)
	}
	fresh := saveNode("beta", "node-fresh", boundary)
	checkRows("exact cutoff", "node-fresh,node-old,standalone-old", 1)

	// A legacy message without a sample must still prune other hosts' indexes.
	past := boundary.Add(time.Second)
	if err := s.SaveHostHealth(ctx, "beta", past, past, []byte("legacy")); err != nil {
		t.Fatal(err)
	}
	checkRows("one second after expiry", "node-fresh,standalone-old", 0)
	got, err := s.SampleWindow(ctx, fresh.Machine, first, past)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !proto.Equal(got[0], standalone) || !proto.Equal(got[1], fresh) {
		t.Fatalf("surviving samples = %v, want %v and %v", got, standalone, fresh)
	}
}

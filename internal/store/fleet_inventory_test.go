package store_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

func TestFleetR1_SnapshotSchema(t *testing.T) {
	t.Parallel()
	const (
		noHosts  = `DROP TABLE fleet_hosts;`
		noHealth = noHosts + `DROP TABLE host_health;`
		noTables = noHealth + `DROP TABLE host_reports;`
	)
	// Only a provisioned PostgreSQL database can provide inventory.
	read := func(t *testing.T, change string) (store.FleetInventory, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "snapshot.db")
		storetest.Seed(t, path)
		if change != "" {
			if _, err := rawStore(t, path).ExecContext(t.Context(), change); err != nil {
				t.Fatal(err)
			}
		}
		return store.NewReader(path).FleetInventory(t.Context())
	}
	t.Run("empty current inventory is available", func(t *testing.T) {
		t.Parallel()
		snapshot, err := read(t, "")
		if err != nil || len(snapshot.Hosts)+len(snapshot.Reports)+len(snapshot.Health) != 0 {
			t.Fatalf("expected empty current snapshot: %+v, %v", snapshot, err)
		}
	})
	for name, change := range map[string]string{
		"current missing hosts":     noHosts,
		"current missing reports":   `DROP TABLE host_reports`,
		"current missing health":    `DROP TABLE host_health`,
		"current missing all three": noTables,
		"missing schema metadata":   "DROP TABLE orrery_internal.controller_schema",
		"incompatible version":      "UPDATE orrery_internal.controller_schema SET version=999",
		"missing heartbeat column":  "ALTER TABLE host_reports DROP COLUMN heartbeat",
	} {
		t.Run("error/"+name, func(t *testing.T) {
			t.Parallel()
			if _, err := read(t, change); err == nil || errors.Is(err, store.ErrUnavailable) {
				t.Fatalf("expected a snapshot fault, got %v", err)
			}
		})
	}
}

func TestFleetR1_ProviderSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "controller.db")
	reader := fleetinventory.Reader{Store: store.NewReader(path), Getenv: func(string) string { return dir }}
	if _, err := reader.Store.FleetInventory(ctx); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("missing store: %v", err)
	}
	missing, err := reader.ReadInventory(ctx, fleet.Facts{})
	if err != nil || !missing.StoreUnavailable || len(missing.Facts.Providers) != 0 {
		t.Fatalf("missing-store observation: %+v, %v", missing, err)
	}
	if _, err = os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing store created: %v", err)
	}
	t.Logf("missing-store: unavailable=%t, no file created, no provider list inferred", missing.StoreUnavailable)

	listed := time.Unix(1700000000, 0)
	seedFleetInventory(t, path, listed)
	before, err := reader.Store.FleetInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := listed.Add(time.Hour)
	facts := fleet.Facts{AsOf: now}
	snapshot, err := reader.ReadInventory(ctx, facts)
	if err != nil || snapshot.StoreUnavailable || len(snapshot.Recorded) != 1 || len(snapshot.Facts.Providers) != 1 {
		t.Fatalf("read snapshot: %+v, %v", snapshot, err)
	}
	host := snapshot.Recorded[0]
	if host.Transport != 6 || !host.Heard.Equal(listed) || !host.Received.Equal(now) ||
		host.Features.GetReaderVersions()[0] != 1 || *host.Hardware.CPUCores != 4 || *host.Hardware.RAMBytes != 8192 ||
		*host.Free.RAMBytes != 256 || host.Hardware.VRAMBytes != nil || len(snapshot.Hosts) != 0 {
		t.Fatalf("historical data lost or trusted: %+v", host)
	}
	provider := snapshot.Facts.Providers[0]
	if !provider.Uncertain || len(provider.Instances) != 2 || !provider.Instances[1].Pending {
		t.Fatalf("lost pending or counted gone instance: %+v", provider)
	}
	live := provider.Instances[0]
	if !live.Listed.Equal(listed) || live.Billable != nil || live.HourlyUSD != nil || live.ActualUSD != nil ||
		live.Machine != nil || !live.Uncertain {
		t.Fatalf("names-only list invented billing or identity: %+v", live)
	}
	t.Logf(
		"read-only persisted host CPU=%g RAM=%d; list occupancy=%d including pending, listed age=%s, billable unknown, unknown price=%t",
		*host.Hardware.CPUCores,
		*host.Hardware.RAMBytes,
		len(provider.Instances),
		now.Sub(live.Listed),
		live.HourlyUSD == nil,
	)

	identity := &fleetv1.FleetMachine{MachineId: "private", Incarnation: "boot"}
	facts.Providers = []fleet.Provider{{Class: "cloud", ListFailed: true, Instances: []fleet.Instance{{
		ID: live.ID, Machine: identity, Billable: new(7 * time.Minute), ActualUSD: new(0.25),
	}}}}
	enriched, err := reader.ReadInventory(ctx, facts)
	if err != nil {
		t.Fatal(err)
	}
	merged := enriched.Facts.Providers[0]
	instance := merged.Instances[0]
	if !merged.ListFailed || len(merged.Instances) != 2 || !merged.Instances[1].Pending ||
		!proto.Equal(
			instance.Machine,
			identity,
		) || *instance.Billable != 7*time.Minute || *instance.ActualUSD != 0.25 ||
		instance.HourlyUSD != nil || !instance.Listed.Equal(listed) || !facts.Providers[0].Instances[0].Listed.IsZero() {
		t.Fatalf("adapter facts changed or pending lost: %+v", merged)
	}
	after, err := reader.Store.FleetInventory(ctx)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("changed controller store: %v", err)
	}
	t.Logf("adapter billable elapsed=%s actual USD=%.2f unknown price=%t list failure=%t; database unchanged",
		*instance.Billable, *instance.ActualUSD, instance.HourlyUSD == nil, merged.ListFailed)
}

func seedFleetInventory(t *testing.T, path string, listed time.Time) {
	t.Helper()
	ctx := t.Context()
	storetest.Seed(t, path)
	writer, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := writer.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	for _, row := range []store.FleetHost{
		{Name: "a", Class: "cloud", State: store.FleetHostLive, Listed: listed},
		{Name: "b", Class: "cloud", State: store.FleetHostLaunching},
		{Name: "c", Class: "cloud", State: store.FleetHostGone},
	} {
		if err = writer.PutFleetHost(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	beat, err := proto.Marshal(
		&fleetv1.Heartbeat{Protocol: 6, FleetFeatures: &fleetv1.FleetFeatures{ReaderVersions: []uint32{1}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.SaveHostReport(ctx, "sample", listed, beat); err != nil {
		t.Fatal(err)
	}
	for _, cores := range []int64{2, 4} {
		data, marshalErr := proto.Marshal(&fleetv1.Health{Readings: &fleetv1.HostReadings{
			Cpus: cores, MemTotal: 8192, MemAvailable: 256, VramTotal: 4096, Gpus: 2,
		}})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = writer.SaveHostHealth(ctx, "sample", listed, listed.Add(time.Hour), data); err != nil {
			t.Fatal(err)
		}
	}
}

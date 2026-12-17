package holder

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestAccountingKeepsGaps(t *testing.T) {
	var w executionWindow
	w.add(
		&fleetv1.FleetPulse{
			Scope: &fleetv1.FleetSample{Missing: map[string]string{"memory_bytes": "lost"}, Reset_: []string{"gpu"}},
		},
	)
	w.add(&fleetv1.FleetPulse{Scope: &fleetv1.FleetSample{}})
	if w.readings.Scope.Missing["memory_bytes"] != "lost" {
		t.Fatal("later observation erased the memory gap")
	}
	w.complete(&fleetv1.FleetReadings{Scope: &fleetv1.FleetSample{}})
	if w.readings.Scope.Missing["memory_bytes"] != "lost" || !slices.Contains(w.readings.Scope.Reset_, "gpu") {
		t.Fatal("final observation erased earlier gaps or resets")
	}
}

func TestAccountingScopeCounters(t *testing.T) {
	limit, events := fakeMemoryCap(t, "/orrery-hold-sample.scope", "0", "max")
	dir := filepath.Dir(events)
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("io.stat", "8:0 wbytes=7 rbytes=2\n")
	before := limit.blockSnapshot()
	write("memory.peak", "3000\n")
	write("io.stat", "8:0 rbytes=2 wbytes=10 rios=1\n8:1 rbytes=6 wbytes=1\n")
	r := &fleetv1.FleetReadings{}
	before.finish(limit, r)
	if len(r.ScopeBlockIo) != 2 || r.ScopeBlockIo[0].ReadBytes != 0 || r.ScopeBlockIo[0].WriteBytes != 3 ||
		r.ScopeBlockIo[1].ReadBytes != 6 ||
		r.GetScopeMemoryPeakBytes() != 3000 {
		t.Fatal(r)
	}
	for _, data := range []string{"8:0 rbytes=1 wbytes=7", "8:0 rbytes=oops wbytes=7", "8:0 rbytes=3", "8:0 rbytes=3 wbytes=7\n8:0 rbytes=4 wbytes=9", ""} {
		write("io.stat", data)
		r = &fleetv1.FleetReadings{}
		before.finish(limit, r)
		if len(r.ScopeBlockIo) != 0 || r.GetScope().GetMissing()["scope_block_io"] == "" {
			t.Fatalf("unsafe %q: %v", data, r)
		}
	}
	var w executionWindow
	w.add(
		&fleetv1.FleetPulse{
			Scope:    &fleetv1.FleetSample{Source: "process-tree"},
			Progress: &fleetv1.FleetProgress{MemoryBytes: proto.Int64(23)},
		},
	)
	if w.readings.GetSampledTreePssBytes() != 23 || w.readings.WaitMaxRssBytes != nil {
		t.Fatal(w.readings)
	}
}

package fleetagent_test

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/hoststatus"
)

// healthTime is the fake clock's time. It stamps each health message, and it is the time the status command's cache
// reads.
func healthTime() time.Time {
	return time.Date(2026, time.December, 2, 9, 30, 0, 0, time.UTC)
}

// healthCPUs is the number of CPUs the test host reads its load over, and healthUID is the user whose gate slice the
// test host reads.
const (
	healthCPUs = 4
	healthUID  = 1000
)

// fiveStatsOutput is what the host status command prints: five stats, the network stat with no percent.
const fiveStatsOutput = `[
{"label":"net","value":"1.2 MB/s","level":"ok"},
{"label":"cpu","value":"42%","percent":42,"level":"ok"},
{"label":"ram","value":"61.25%","percent":61.25,"level":"warn"},
{"label":"disk io","value":"8 MB/s","percent":8,"level":"ok"},
{"label":"disk","value":"71%","percent":71,"level":"crit"}
]`

// fakeNow is the fake clock's time as the host reads it.
func fakeNow() time.Time {
	return healthTime()
}

// writeStatusScript writes an executable host status command that prints output and exits with status, and returns its
// path.
func writeStatusScript(t *testing.T, output string, status int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host-status")
	body := fmt.Sprintf("#!/bin/sh\ncat <<'EOF'\n%s\nEOF\nexit %d\n", output, status)
	exectest.WriteFile(t, path, []byte(body), 0o700)
	return path
}

// hostFS returns the test host's proc files and gate slice: a one-minute load of 1.50 over its CPUs, memory of 16000 kB
// total and 4000 kB available, a memory pressure of 2.50 avg10, and a gate slice of two scopes.
func hostFS() fstest.MapFS {
	slice := hostload.GateSliceDir(healthUID)
	return fstest.MapFS{
		"proc/loadavg":                        {Data: []byte("1.50 1.20 1.00 2/345 6789\n")},
		"proc/meminfo":                        {Data: []byte("MemTotal:       16000 kB\nMemAvailable:    4000 kB\n")},
		"proc/pressure/memory":                {Data: []byte("some avg10=2.50 avg60=1.00 avg300=0.50 total=12345\n")},
		slice + "/cpu.stat":                   {Data: []byte("usage_usec 5000\nuser_usec 3000\nsystem_usec 2000\n")},
		slice + "/memory.current":             {Data: []byte("1048576\n")},
		slice + "/run-1.scope/memory.current": {Data: []byte("2097152\n")},
		slice + "/run-2.scope/memory.current": {Data: []byte("3145728\n")},
	}
}

// testReadings returns the Readings func of the test host, which reads its load and its state from fsys as the node does.
func testReadings(fsys fs.FS) func(context.Context) (fleetagent.Readings, error) {
	return func(context.Context) (fleetagent.Readings, error) {
		load, err := hostload.Read(fsys, healthCPUs)
		if err != nil {
			return fleetagent.Readings{}, err
		}
		state, err := hostload.ReadState(fsys, hostload.GateSliceDir(healthUID), healthCPUs)
		if err != nil {
			return fleetagent.Readings{}, err
		}
		return fleetagent.Readings{Load: load, State: state}, nil
	}
}

// wantStats returns the five stats fiveStatsOutput prints.
func wantStats() []*orreryv1.HostStat {
	return []*orreryv1.HostStat{
		{Label: "net", Value: "1.2 MB/s", Level: "ok"},
		{Label: "cpu", Value: "42%", Percent: proto.Float64(42), Level: "ok"},
		{Label: "ram", Value: "61.25%", Percent: proto.Float64(61.25), Level: "warn"},
		{Label: "disk io", Value: "8 MB/s", Percent: proto.Float64(8), Level: "ok"},
		{Label: "disk", Value: "71%", Percent: proto.Float64(71), Level: "crit"},
	}
}

// wantReadings returns the readings hostFS gives: 37.5 percent load, 75 percent memory, the pressure, 16384000 and
// 4096000 bytes of memory, 4 CPUs, the gate slice's usage, and the memory of each scope.
func wantReadings() *fleetv1.HostReadings {
	return &fleetv1.HostReadings{
		LoadPercent:       37.5,
		MemoryPercent:     75,
		PressureSomeAvg10: 2.5,
		PressureRead:      true,
		MemTotal:          16384000,
		MemAvailable:      4096000,
		Cpus:              healthCPUs,
		GateSliceCpuUsec:  5000,
		GateSliceMemory:   1048576,
		Scopes:            map[string]uint64{"run-1.scope": 2097152, "run-2.scope": 3145728},
	}
}

// startHealthHost runs Report for the test host with the health seams of seams, which are its Now, HostStatus and
// Readings. It returns the fleet and clock Report runs on, and the func that ends Report and waits for it to return.
func startHealthHost(t *testing.T, seams fleetagent.Config) (*fakeFleet, *fakeClock, func()) {
	t.Helper()
	panes := newFakePanes([]*orreryv1.Pane{listedPaneA()})
	fleet := newFakeFleet()
	clock := newFakeClock()
	cfg := testConfig(panes, fleet, clock)
	cfg.Now = seams.Now
	cfg.HostStatus = seams.HostStatus
	cfg.Readings = seams.Readings
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Report(ctx, cfg) }()
	<-panes.delivered
	stop := func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Report: %v", err)
		}
	}
	return fleet, clock, stop
}

// tick fires Report's next tick, and returns the health message the tick sends after its heartbeat. It fails the test
// when the tick does not send a heartbeat and then a health message.
func tick(t *testing.T, clock *fakeClock, fleet *fakeFleet) *fleetv1.Health {
	t.Helper()
	next := <-clock.waits
	if next.d != fleetctl.HeartbeatInterval {
		t.Fatalf("tick waits %v, want %v", next.d, fleetctl.HeartbeatInterval)
	}
	next.ch <- time.Time{}
	if (<-fleet.reports).GetHeartbeat() == nil {
		t.Fatal("tick sends no heartbeat before its health message")
	}
	health := (<-fleet.reports).GetHealth()
	if health == nil {
		t.Fatal("tick sends no health message")
	}
	return health
}

// checkNoStats fails the test unless got carries no stats, a reason for them, and the test host's readings.
func checkNoStats(t *testing.T, got *fleetv1.Health) {
	t.Helper()
	if len(got.GetStats()) != 0 {
		t.Errorf("stats = %v, want none", got.GetStats())
	}
	if got.GetStatsUnread() == "" {
		t.Error("stats_unread is empty, want the reason there are no stats")
	}
	if !proto.Equal(got.GetReadings(), wantReadings()) {
		t.Errorf("readings = %v, want %v", got.GetReadings(), wantReadings())
	}
	if got.GetReadingsUnread() != "" {
		t.Errorf("readings_unread = %q, want none", got.GetReadingsUnread())
	}
}

// TestHealthInboxAgentSendsHealthEachTick checks that each tick sends a health message after its heartbeat, carrying the
// fake clock's time, the stats the status command prints, the readings the fake files give, and the build and protocol.
func TestHealthInboxAgentSendsHealthEachTick(t *testing.T) {
	status := hoststatus.New(writeStatusScript(t, fiveStatsOutput, 0), fakeNow, hoststatus.CommandLimit)
	fleet, clock, stop := startHealthHost(t, fleetagent.Config{
		Now:        fakeNow,
		HostStatus: status.Stats,
		Readings:   testReadings(hostFS()),
	})
	defer stop()
	want := &fleetv1.Health{
		Time:     timestamppb.New(healthTime()),
		Stats:    wantStats(),
		Readings: wantReadings(),
		Build:    testBuild,
		Protocol: fleetctl.ProtocolVersion,
	}
	for beat := 1; beat <= 2; beat++ {
		got := tick(t, clock, fleet)
		if !proto.Equal(got, want) {
			t.Errorf("tick %d health = %v, want %v", beat, got, want)
		}
	}
}

// TestHealthInboxAgentStatusFailureKeepsReadings checks that a status command that fails, or whose output hoststatus
// refuses, leaves the health message with no stats, a reason for them, and the readings.
func TestHealthInboxAgentStatusFailureKeepsReadings(t *testing.T) {
	cases := []struct {
		name   string
		output string
		status int
	}{
		{name: "failing_command", output: "", status: 1},
		{name: "refused_output", output: "not json", status: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status := hoststatus.New(writeStatusScript(t, tc.output, tc.status), fakeNow, hoststatus.CommandLimit)
			fleet, clock, stop := startHealthHost(t, fleetagent.Config{
				Now:        fakeNow,
				HostStatus: status.Stats,
				Readings:   testReadings(hostFS()),
			})
			defer stop()
			checkNoStats(t, tick(t, clock, fleet))
		})
	}
}

// TestHealthInboxAgentNoStatusCommand checks that a host with no status command sends a health message with no stats, a
// reason for them, and the readings.
func TestHealthInboxAgentNoStatusCommand(t *testing.T) {
	fleet, clock, stop := startHealthHost(t, fleetagent.Config{
		Now:      fakeNow,
		Readings: testReadings(hostFS()),
	})
	defer stop()
	checkNoStats(t, tick(t, clock, fleet))
}

// TestHealthInboxAgentReadingsFailureKeepsStats checks that readings that fail leave the health message with no readings,
// the error's text as the reason, and the stats.
func TestHealthInboxAgentReadingsFailureKeepsStats(t *testing.T) {
	readings := testReadings(fstest.MapFS{})
	_, err := readings(t.Context())
	if err == nil {
		t.Fatal("readings of an empty file system read")
	}
	status := hoststatus.New(writeStatusScript(t, fiveStatsOutput, 0), fakeNow, hoststatus.CommandLimit)
	fleet, clock, stop := startHealthHost(t, fleetagent.Config{
		Now:        fakeNow,
		HostStatus: status.Stats,
		Readings:   readings,
	})
	defer stop()
	want := &fleetv1.Health{
		Time:           timestamppb.New(healthTime()),
		Stats:          wantStats(),
		ReadingsUnread: err.Error(),
		Build:          testBuild,
		Protocol:       fleetctl.ProtocolVersion,
	}
	if got := tick(t, clock, fleet); !proto.Equal(got, want) {
		t.Errorf("health = %v, want %v", got, want)
	}
}

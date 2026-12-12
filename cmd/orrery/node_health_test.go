package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostload"
)

// nodeHealthStatsOutput is what the fake host status command prints: two stats, the second with no percent.
const nodeHealthStatsOutput = `[
{"label":"cpu","value":"42%","percent":42,"level":"ok"},
{"label":"net","value":"1.2 MB/s","level":"ok"}
]`

// nodeHealthStatusScript writes an executable host status command that prints nodeHealthStatsOutput, and returns its
// path.
func nodeHealthStatusScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host-status")
	body := fmt.Sprintf("#!/bin/sh\ncat <<'EOF'\n%s\nEOF\n", nodeHealthStatsOutput)
	exectest.WriteFile(t, path, []byte(body), 0o700)
	return path
}

// nodeHealthFS returns a root with the fake proc and sys files of a host of cpus CPUs: a one-minute load of cpus/2, which
// is half the CPUs, memory of 16000 kB total and 4000 kB available, a memory pressure of 2.50 avg10, and a gate slice of
// the running user with one scope.
func nodeHealthFS(cpus int) fstest.MapFS {
	slice := hostload.GateSliceDir(os.Getuid())
	loadavg := fmt.Sprintf("%g 1.20 1.00 2/345 6789\n", float64(cpus)/2)
	return fstest.MapFS{
		"proc/loadavg":                        {Data: []byte(loadavg)},
		"proc/meminfo":                        {Data: []byte("MemTotal:       16000 kB\nMemAvailable:    4000 kB\n")},
		"proc/pressure/memory":                {Data: []byte("some avg10=2.50 avg60=1.00 avg300=0.50 total=12345\n")},
		slice + "/cpu.stat":                   {Data: []byte("usage_usec 5000\nuser_usec 3000\nsystem_usec 2000\n")},
		slice + "/memory.current":             {Data: []byte("1048576\n")},
		slice + "/run-1.scope/memory.current": {Data: []byte("2097152\n")},
	}
}

// TestHealthInboxNodeHostStatusFlag checks that --host-status-cmd takes an absolute path, that a relative path is a usage
// error naming the flag, and that a node given no flag has no status command.
func TestHealthInboxNodeHostStatusFlag(t *testing.T) {
	t.Parallel()
	base := []string{
		"--controller", nodeAgentController, "--relay", nodeAgentRelay,
		"--secret-file", "/run/secrets/fleet",
	}
	cfg, err := parseNode(append(slices.Clone(base), "--host-status-cmd", "/usr/bin/tmux-status"))
	if err != nil {
		t.Fatalf("absolute --host-status-cmd: %v", err)
	}
	if cfg.hostStatusCmd != "/usr/bin/tmux-status" {
		t.Errorf("hostStatusCmd = %q, want /usr/bin/tmux-status", cfg.hostStatusCmd)
	}

	_, err = parseNode(append(slices.Clone(base), "--host-status-cmd", "tmux-status"))
	usage, ok := errors.AsType[usageError](err)
	if !ok {
		t.Fatalf("relative --host-status-cmd: err = %v, want a usage error", err)
	}
	if !strings.Contains(usage.Error(), "--host-status-cmd") {
		t.Errorf("usage error = %q, want it to name --host-status-cmd", usage.Error())
	}

	cfg, err = parseNode(base)
	if err != nil {
		t.Fatalf("no --host-status-cmd: %v", err)
	}
	if cfg.hostStatusCmd != "" {
		t.Errorf("hostStatusCmd = %q with no flag, want it unset", cfg.hostStatusCmd)
	}
}

// TestHealthInboxNodeSendsHealth checks that a node whose status command and host files are fake sends, at its first tick,
// a health message after its heartbeat. The message carries the stats the command prints, the readings the files give,
// the time of the node's clock, and the build and protocol the node runs.
func TestHealthInboxNodeSendsHealth(t *testing.T) {
	t.Parallel()
	relayAddr, keeper := startNodeReportController(t)
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4)}
	at := time.Date(2026, time.December, 2, 9, 30, 0, 0, time.UTC)
	cpus := runtime.NumCPU()
	startNodeReportsWith(t, relayAddr, clock,
		[]string{"--host-status-cmd", nodeHealthStatusScript(t)},
		nodeSeams{
			rootFS: nodeHealthFS(cpus),
			now:    func() time.Time { return at },
			gpus: func(context.Context) (hostload.GPUs, error) {
				return hostload.GPUs{Count: 2, Busy: 37.5, VRAMTotal: 8589934592, VRAMUsed: 2147483648}, nil
			},
		})

	next := <-clock.timers
	next.fire <- time.Time{}
	var health *fleetv1.Health
	for health == nil {
		got := <-keeper.reports
		if got.host != "b" {
			t.Fatalf("report arrived as host %q, want b", got.host)
		}
		health = got.req.GetHealth()
	}

	want := &fleetv1.Health{
		Time: timestamppb.New(at),
		Stats: []*orreryv1.HostStat{
			{Label: "cpu", Value: "42%", Percent: proto.Float64(42), Level: "ok"},
			{Label: "net", Value: "1.2 MB/s", Level: "ok"},
		},
		Readings: &fleetv1.HostReadings{
			LoadPercent:       50,
			MemoryPercent:     75,
			PressureSomeAvg10: 2.5,
			PressureRead:      true,
			MemTotal:          16384000,
			MemAvailable:      4096000,
			Cpus:              int64(cpus),
			Gpus:              2,
			GpuBusy:           37.5,
			VramTotal:         8589934592,
			VramUsed:          2147483648,
			GateSliceCpuUsec:  5000,
			GateSliceMemory:   1048576,
			Scopes:            map[string]uint64{"run-1.scope": 2097152},
		},
		Build:    nodeTakeBuild,
		Protocol: fleetctl.ProtocolVersion,
	}
	if !proto.Equal(health, want) {
		t.Errorf("health = %v, want %v", health, want)
	}
}

// TestHealthInboxNodeSendsGPUs checks that the GPUs the node's GPU seam reads reach the readings of its health message: the
// count, the busy GPUs and the video memory total and used.
func TestHealthInboxNodeSendsGPUs(t *testing.T) {
	t.Parallel()
	relayAddr, keeper := startNodeReportController(t)
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4)}
	at := time.Date(2026, time.December, 2, 9, 30, 0, 0, time.UTC)
	cpus := runtime.NumCPU()
	startNodeReportsWith(t, relayAddr, clock,
		[]string{"--host-status-cmd", nodeHealthStatusScript(t)},
		nodeSeams{
			rootFS: nodeHealthFS(cpus),
			now:    func() time.Time { return at },
			gpus: func(context.Context) (hostload.GPUs, error) {
				return hostload.GPUs{Count: 2, Busy: 0.5, VRAMTotal: 1 << 34, VRAMUsed: 1 << 30}, nil
			},
		})

	next := <-clock.timers
	next.fire <- time.Time{}
	var health *fleetv1.Health
	for health == nil {
		got := <-keeper.reports
		if got.host != "b" {
			t.Fatalf("report arrived as host %q, want b", got.host)
		}
		health = got.req.GetHealth()
	}

	want := &fleetv1.Health{
		Time: timestamppb.New(at),
		Stats: []*orreryv1.HostStat{
			{Label: "cpu", Value: "42%", Percent: proto.Float64(42), Level: "ok"},
			{Label: "net", Value: "1.2 MB/s", Level: "ok"},
		},
		Readings: &fleetv1.HostReadings{
			LoadPercent:       50,
			MemoryPercent:     75,
			PressureSomeAvg10: 2.5,
			PressureRead:      true,
			MemTotal:          16384000,
			MemAvailable:      4096000,
			Cpus:              int64(cpus),
			GateSliceCpuUsec:  5000,
			GateSliceMemory:   1048576,
			Scopes:            map[string]uint64{"run-1.scope": 2097152},
			Gpus:              2,
			GpuBusy:           0.5,
			VramTotal:         1 << 34,
			VramUsed:          1 << 30,
		},
		Build:    nodeTakeBuild,
		Protocol: fleetctl.ProtocolVersion,
	}
	if !proto.Equal(health, want) {
		t.Errorf("health = %v, want %v", health, want)
	}
}

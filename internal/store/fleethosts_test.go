package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// fleetHostsOf returns the fleet's hosts, failing the test when they cannot be read.
func fleetHostsOf(t *testing.T, s *Store) []FleetHost {
	t.Helper()
	hosts, err := s.FleetHosts(context.Background())
	if err != nil {
		t.Fatalf("FleetHosts: %v", err)
	}
	return hosts
}

// TestFleetHostsLifecycle checks that a host put as launching is listed with no size and no listed time, that it is
// moved to live with the time it was listed and then to gone, keeping that time, and that moving a host the fleet does
// not hold fails with ErrFleetHostNotFound.
func TestFleetHostsLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	listed := time.UnixMilli(1700000003000)

	host := FleetHost{Name: "i-0abc", Class: "gate", State: FleetHostLaunching}
	if err := s.PutFleetHost(ctx, host); err != nil {
		t.Fatalf("PutFleetHost of a launching host: %v", err)
	}
	if got := fleetHostsOf(t, s); !reflect.DeepEqual(got, []FleetHost{host}) {
		t.Fatalf("FleetHosts after PutFleetHost = %+v, want %+v", got, []FleetHost{host})
	}

	if err := s.SetFleetHostState(ctx, "i-0abc", FleetHostLive, listed); err != nil {
		t.Fatalf("SetFleetHostState to live: %v", err)
	}
	host.State, host.Listed = FleetHostLive, listed
	if got := fleetHostsOf(t, s); !reflect.DeepEqual(got, []FleetHost{host}) {
		t.Fatalf("FleetHosts after moving to live = %+v, want %+v", got, []FleetHost{host})
	}

	if err := s.SetFleetHostState(ctx, "i-0abc", FleetHostGone, listed); err != nil {
		t.Fatalf("SetFleetHostState to gone: %v", err)
	}
	host.State = FleetHostGone
	if got := fleetHostsOf(t, s); !reflect.DeepEqual(got, []FleetHost{host}) {
		t.Fatalf("FleetHosts after moving to gone = %+v, want %+v", got, []FleetHost{host})
	}

	err := s.SetFleetHostState(ctx, "i-9999", FleetHostLive, listed)
	if !errors.Is(err, ErrFleetHostNotFound) {
		t.Fatalf("SetFleetHostState of a host the fleet does not hold = %v, want ErrFleetHostNotFound", err)
	}
}

// TestFleetHostsSizedByRunReport checks that a run which names a fleet host and reports its size sets the host's CPUs,
// memory, GPUs and video memory from the report, leaving the other hosts as they were; and that a run which reports no
// size leaves the host's size as the last report set it.
func TestFleetHostsSizedByRunReport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	listed := time.UnixMilli(1700000003000)
	for _, host := range []FleetHost{
		{Name: "i-0abc", Class: "gate", State: FleetHostLive, Listed: listed},
		{Name: "i-0def", Class: "gate", State: FleetHostLive, Listed: listed},
	} {
		if err := s.PutFleetHost(ctx, host); err != nil {
			t.Fatalf("PutFleetHost of %s: %v", host.Name, err)
		}
	}

	// fullProcessRun names the instance i-0abc as the run's machine instance.
	sized := fullProcessRun(ProcessRunStepGate)
	sized.MachineCPUs, sized.MachineMemBytes = 8, 16<<30
	sized.MachineGPUs, sized.MachineVRAMBytes = 1, 24<<30
	if _, err := s.RecordProcessRun(ctx, sized); err != nil {
		t.Fatalf("RecordProcessRun of a run reporting its size: %v", err)
	}
	sizedHost := FleetHost{
		Name: "i-0abc", Class: "gate", State: FleetHostLive, Listed: listed,
		CPUs: 8, MemBytes: 16 << 30, GPUs: 1, VRAMBytes: 24 << 30,
	}
	want := []FleetHost{sizedHost, {Name: "i-0def", Class: "gate", State: FleetHostLive, Listed: listed}}
	if got := fleetHostsOf(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("FleetHosts after the run's report = %+v, want %+v", got, want)
	}

	unsized := fullProcessRun(ProcessRunCapture)
	unsized.MachineCPUs, unsized.MachineMemBytes = 0, 0
	unsized.MachineGPUs, unsized.MachineVRAMBytes = 2, 48<<30
	if _, err := s.RecordProcessRun(ctx, unsized); err != nil {
		t.Fatalf("RecordProcessRun of a run reporting no size: %v", err)
	}
	if got := fleetHostsOf(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("FleetHosts after a run reporting no size = %+v, want %+v", got, want)
	}
}

// TestResourceProcessRunRecordedAndRead checks that a run recorded with its runner, GPU and peak video memory reads
// them back, and that a run recorded with none reads back an empty runner and no GPU or peak video memory.
func TestResourceProcessRunRecordedAndRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)

	run := fullProcessRun(ProcessRunCapture)
	run.Runner, run.GPU, run.PeakVRAMBytes = "ssh", ptrTo(0.75), ptrTo(int64(3<<30))
	id, err := s.RecordProcessRun(ctx, run)
	if err != nil {
		t.Fatalf("RecordProcessRun with a runner, GPU and peak VRAM: %v", err)
	}
	got, _, err := s.ProcessRun(ctx, id)
	if err != nil {
		t.Fatalf("ProcessRun: %v", err)
	}
	if got.Runner != "ssh" || got.GPU == nil || *got.GPU != 0.75 ||
		got.PeakVRAMBytes == nil || *got.PeakVRAMBytes != 3<<30 {
		t.Fatalf("ProcessRun read back runner %q, GPU %v, peak VRAM %v; want ssh, 0.75, 3221225472",
			got.Runner, got.GPU, got.PeakVRAMBytes)
	}

	bareID, err := s.RecordProcessRun(ctx, fullProcessRun(ProcessRunCapture))
	if err != nil {
		t.Fatalf("RecordProcessRun without a runner, GPU or peak VRAM: %v", err)
	}
	bare, _, err := s.ProcessRun(ctx, bareID)
	if err != nil {
		t.Fatalf("ProcessRun of the run without them: %v", err)
	}
	if bare.Runner != "" || bare.GPU != nil || bare.PeakVRAMBytes != nil {
		t.Fatalf("ProcessRun of a run with none read back runner %q, GPU %v, peak VRAM %v; want none",
			bare.Runner, bare.GPU, bare.PeakVRAMBytes)
	}
}

package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestFleetMachineWrittenAndReplaced checks that a run which reports its machine's size writes the machine under the name
// before its first /, dated at the run's end, that a machine with no end is dated at the write, and that a later report
// replaces the machine's size. The machines are listed by name.
func TestFleetMachineWrittenAndReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)

	first := fullProcessRun(ProcessRunStepGate)
	first.Machine, first.MachineCPUs, first.MachineMemBytes = "vermissian/i-0abc", 8, 16<<30
	first.Ended = time.UnixMilli(1700000005456)
	if _, err := s.RecordProcessRun(ctx, first); err != nil {
		t.Fatalf("RecordProcessRun of the first report: %v", err)
	}
	machines, err := s.FleetMachines(ctx)
	if err != nil {
		t.Fatalf("FleetMachines: %v", err)
	}
	want := []FleetMachine{{Machine: "vermissian", CPUs: 8, MemBytes: 16 << 30, Updated: time.UnixMilli(1700000005456)}}
	if !reflect.DeepEqual(machines, want) {
		t.Fatalf("FleetMachines after the first report = %+v, want %+v", machines, want)
	}

	unended := fullProcessRun(ProcessRunCapture)
	unended.Machine, unended.MachineCPUs, unended.MachineMemBytes = "bramble/i-1", 4, 8<<30
	unended.Ended = time.Time{}
	if _, err = s.RecordProcessRun(ctx, unended); err != nil {
		t.Fatalf("RecordProcessRun of a run with no end: %v", err)
	}
	machines, err = s.FleetMachines(ctx)
	if err != nil {
		t.Fatalf("FleetMachines: %v", err)
	}
	if len(machines) != 2 || machines[0].Machine != "bramble" || machines[1].Machine != "vermissian" {
		t.Fatalf("FleetMachines after the run with no end = %+v, want bramble then vermissian", machines)
	}
	if machines[0].Updated.IsZero() {
		t.Fatal("bramble's Updated is zero, want the time of the write for a run with no end")
	}

	second := fullProcessRun(ProcessRunStepGate)
	second.Machine, second.MachineCPUs, second.MachineMemBytes = "vermissian/i-0def", 16, 32<<30
	second.Ended = time.UnixMilli(1700000009000)
	if _, err = s.RecordProcessRun(ctx, second); err != nil {
		t.Fatalf("RecordProcessRun of the second report: %v", err)
	}
	machines, err = s.FleetMachines(ctx)
	if err != nil {
		t.Fatalf("FleetMachines: %v", err)
	}
	if len(machines) != 2 || machines[1].Machine != "vermissian" {
		t.Fatalf("FleetMachines after the second report = %+v, want vermissian listed once", machines)
	}
	replaced := FleetMachine{
		Machine: "vermissian", CPUs: 16, MemBytes: 32 << 30, Updated: time.UnixMilli(1700000009000),
	}
	if !reflect.DeepEqual(machines[1], replaced) {
		t.Fatalf("vermissian after the second report = %+v, want %+v", machines[1], replaced)
	}
}

// TestFleetMachineNotWrittenWithoutASize checks that a run which reports no CPUs or no memory for its machine writes no
// fleet machine, so the fleet holds only machines whose size was measured.
func TestFleetMachineNotWrittenWithoutASize(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	for _, size := range []struct {
		name     string
		cpus     int
		memBytes int64
	}{
		{name: "no CPUs", cpus: 0, memBytes: 16 << 30},
		{name: "no memory", cpus: 8, memBytes: 0},
		{name: "neither", cpus: 0, memBytes: 0},
	} {
		t.Run(size.name, func(t *testing.T) {
			t.Parallel()
			run := fullProcessRun(ProcessRunNodeCheck)
			run.MachineCPUs, run.MachineMemBytes = size.cpus, size.memBytes
			if _, err := s.RecordProcessRun(ctx, run); err != nil {
				t.Fatalf("RecordProcessRun: %v", err)
			}
			machines, err := s.FleetMachines(ctx)
			if err != nil {
				t.Fatalf("FleetMachines: %v", err)
			}
			if len(machines) != 0 {
				t.Fatalf("FleetMachines = %+v, want none for a run with %s", machines, size.name)
			}
		})
	}
}

// TestFleetWaitKeptAndRemoved checks that a request's wait keeps the arrival it was first recorded with, that the waits
// are listed earliest arrival first, and that a removed wait is gone, removing a wait that is already gone is no error.
func TestFleetWaitKeptAndRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	firstArrival := time.UnixMilli(1700000000001)
	later := time.UnixMilli(1700000000999)
	secondArrival := time.UnixMilli(1700000000500)

	kept, err := s.AddFleetWait(ctx, "req-1", firstArrival)
	if err != nil {
		t.Fatalf("AddFleetWait of req-1: %v", err)
	}
	if !kept.Equal(firstArrival) {
		t.Fatalf("AddFleetWait of req-1 kept %v, want %v", kept, firstArrival)
	}
	kept, err = s.AddFleetWait(ctx, "req-1", later)
	if err != nil {
		t.Fatalf("AddFleetWait of req-1 again: %v", err)
	}
	if !kept.Equal(firstArrival) {
		t.Fatalf("AddFleetWait of req-1 again kept %v, want the first arrival %v", kept, firstArrival)
	}
	if _, err = s.AddFleetWait(ctx, "req-2", secondArrival); err != nil {
		t.Fatalf("AddFleetWait of req-2: %v", err)
	}

	waits, err := s.FleetWaits(ctx)
	if err != nil {
		t.Fatalf("FleetWaits: %v", err)
	}
	want := []FleetWait{{Request: "req-1", Arrival: firstArrival}, {Request: "req-2", Arrival: secondArrival}}
	if !reflect.DeepEqual(waits, want) {
		t.Fatalf("FleetWaits = %+v, want %+v", waits, want)
	}

	if err = s.RemoveFleetWait(ctx, "req-1"); err != nil {
		t.Fatalf("RemoveFleetWait of req-1: %v", err)
	}
	if waits, err = s.FleetWaits(ctx); err != nil {
		t.Fatalf("FleetWaits after a removal: %v", err)
	}
	if !reflect.DeepEqual(waits, want[1:]) {
		t.Fatalf("FleetWaits after removing req-1 = %+v, want only req-2", waits)
	}
	if err = s.RemoveFleetWait(ctx, "req-1"); err != nil {
		t.Fatalf("RemoveFleetWait of a request that waits for nothing: %v", err)
	}
	if err = s.RemoveFleetWait(ctx, "req-2"); err != nil {
		t.Fatalf("RemoveFleetWait of req-2: %v", err)
	}
	if waits, err = s.FleetWaits(ctx); err != nil {
		t.Fatalf("FleetWaits after removing all: %v", err)
	}
	if len(waits) != 0 {
		t.Fatalf("FleetWaits after removing all = %+v, want none", waits)
	}
}

// TestRunQueuedReadBack checks that a run's queue times and its work are read back as recorded, and that a run which
// recorded none reads back zero for each.
func TestRunQueuedReadBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	queued, granted := time.UnixMilli(1700000001000), time.UnixMilli(1700000002500)

	run := fullProcessRun(ProcessRunCapture)
	run.QueuedAt, run.GrantedAt, run.WorkUsec = queued, granted, 4_000_000
	id, err := s.RecordProcessRun(ctx, run)
	if err != nil {
		t.Fatalf("RecordProcessRun with queue times: %v", err)
	}
	got, _, err := s.ProcessRun(ctx, id)
	if err != nil {
		t.Fatalf("ProcessRun: %v", err)
	}
	if !got.QueuedAt.Equal(queued) || !got.GrantedAt.Equal(granted) || got.WorkUsec != 4_000_000 {
		t.Fatalf("ProcessRun read back queued %v, granted %v, work %d; want %v, %v, 4000000",
			got.QueuedAt, got.GrantedAt, got.WorkUsec, queued, granted)
	}

	bare := fullProcessRun(ProcessRunCapture)
	bareID, err := s.RecordProcessRun(ctx, bare)
	if err != nil {
		t.Fatalf("RecordProcessRun without queue times: %v", err)
	}
	listed, err := s.ProcessRuns(ctx, "orrery")
	if err != nil {
		t.Fatalf("ProcessRuns: %v", err)
	}
	for _, r := range listed {
		if r.ID != bareID {
			continue
		}
		if !r.QueuedAt.IsZero() || !r.GrantedAt.IsZero() || r.WorkUsec != 0 {
			t.Fatalf("ProcessRuns read back queued %v, granted %v, work %d for a run with none; want zero",
				r.QueuedAt, r.GrantedAt, r.WorkUsec)
		}
		return
	}
	t.Fatalf("ProcessRuns does not list run %d", bareID)
}

// TestProcessRunRecordedHook checks that OnProcessRunRecorded calls its hook once for each run a write records, with the
// run as recorded and its ID set; that a run whose write fails calls nothing; and that a nil hook clears it.
func TestProcessRunRecordedHook(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	var recorded []ProcessRun
	s.OnProcessRunRecorded(func(run ProcessRun) { recorded = append(recorded, run) })

	run := fullProcessRun(ProcessRunStepGate)
	id, err := s.RecordProcessRun(ctx, run)
	if err != nil {
		t.Fatalf("RecordProcessRun: %v", err)
	}
	want := run
	want.ID, want.CommandKey = id, "go test ./..."
	if len(recorded) != 1 || !reflect.DeepEqual(recorded[0], want) {
		t.Fatalf("hook calls after one run = %+v, want one call with %+v", recorded, want)
	}

	refused := fullProcessRun(ProcessRunStepGate)
	refused.Kind = "not a kind"
	if _, err = s.RecordProcessRun(ctx, refused); err == nil {
		t.Fatal("RecordProcessRun of a run with an unknown kind succeeded, want its write to fail")
	}
	if len(recorded) != 1 {
		t.Fatalf("hook calls after a failed write = %d, want still 1", len(recorded))
	}

	s.OnProcessRunRecorded(nil)
	if _, err = s.RecordProcessRun(ctx, run); err != nil {
		t.Fatalf("RecordProcessRun after clearing the hook: %v", err)
	}
	if len(recorded) != 1 {
		t.Fatalf("hook calls after clearing it = %d, want still 1", len(recorded))
	}
}

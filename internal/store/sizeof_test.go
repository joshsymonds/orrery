package store

import (
	"context"
	"testing"
	"time"
)

// ledgerTime returns the second offset seconds after the base the tests of runs end their runs at.
func ledgerTime(offset int64) time.Time {
	return time.Unix(1700000000+offset, 0)
}

// ledgerRecord stores one run of argv in project, of kind, that measured cpu microseconds of CPU time and peak bytes of
// memory, held no time of its own, was killed or not, and ended at offset seconds after the base.
func ledgerRecord(
	t *testing.T, s *Store, project, kind string, argv []string, cpu, peak int64, killed bool, offset int64,
) {
	t.Helper()
	cost := GateCost{CPUUsec: cpu, PeakBytes: peak}
	if _, err := s.RecordProcessRun(context.Background(), ProcessRun{
		Kind: kind, Repository: project, Argv: argv, Cost: &cost, Killed: &killed, Ended: ledgerTime(offset),
		HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	}); err != nil {
		t.Fatalf("RecordProcessRun %s %s %v: %v", project, kind, argv, err)
	}
}

// recordSizedRun stores run and fails the test when it is not stored.
func recordSizedRun(t *testing.T, s *Store, run ProcessRun) {
	t.Helper()
	if _, err := s.RecordProcessRun(context.Background(), run); err != nil {
		t.Fatalf("RecordProcessRun %s %s %v: %v", run.Repository, run.Kind, run.Argv, err)
	}
}

// requireCommandSize fails unless CommandSize of project, epic, task and argv returns want.
func requireCommandSize(t *testing.T, s *Store, project, epic, task string, argv []string, want CommandSize) {
	t.Helper()
	got, err := s.CommandSize(context.Background(), project, epic, task, argv)
	if err != nil {
		t.Fatalf("CommandSize %s %s %s %v: %v", project, epic, task, argv, err)
	}
	if got != want {
		t.Errorf("CommandSize %s %s %s %v = %+v, want %+v", project, epic, task, argv, got, want)
	}
}

// TestSizeOfLatestRun: the latest measurement of a command sizes it over an older one, whatever order they were recorded
// in, and a run that ended at the same second as the latest one, recorded after it, sizes it too.
func TestSizeOfLatestRun(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	ledgerRecord(t, s, "orrery", "node check", argv, 5_000_000, 500, false, 200)
	ledgerRecord(t, s, "orrery", "node check", argv, 1_000_000, 100, false, 100)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{CPUUsec: 5_000_000, PeakBytes: 500, Measured: true})

	ledgerRecord(t, s, "orrery", "node check", argv, 6_000_000, 600, false, 200)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{CPUUsec: 6_000_000, PeakBytes: 600, Measured: true})
}

// TestSizeOfKilledRunsLeftOut: a run killed at its memory cap and one killed at its time limit are left out, so the size
// is the latest run that was not killed, here an older one, and a command whose only runs were killed is unmeasured.
func TestSizeOfKilledRunsLeftOut(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "test", "./..."}
	ledgerRecord(t, s, "orrery", "capture", argv, 2_000_000, 20, false, 100)
	ledgerRecord(t, s, "orrery", "capture", argv, 9_000_000, 900, true, 200)
	ledgerRecord(t, s, "orrery", "capture", argv, 8_000_000, 800, true, 300)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{CPUUsec: 2_000_000, PeakBytes: 20, Measured: true})

	killedOnly := []string{"go", "build"}
	ledgerRecord(t, s, "solo", "capture", killedOnly, 7_000_000, 700, true, 400)
	requireCommandSize(t, s, "solo", "", "", killedOnly, CommandSize{})
}

// TestSizeOfOtherProjectNotCounted: a run in another project is not counted, so a project with no runs of its own has no
// size, and its own run's size is its own.
func TestSizeOfOtherProjectNotCounted(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	ledgerRecord(t, s, "orrery", "node check", argv, 1_000_000, 10, false, 100)
	ledgerRecord(t, s, "elsewhere", "node check", argv, 9_000_000, 90, false, 300)

	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{CPUUsec: 1_000_000, PeakBytes: 10, Measured: true})
	requireCommandSize(t, s, "elsewhere", "", "", argv, CommandSize{CPUUsec: 9_000_000, PeakBytes: 90, Measured: true})
	requireCommandSize(t, s, "third", "", "", argv, CommandSize{})
	requireCommandSize(t, s, "third", "", "", []string{"make", "vet"}, CommandSize{})
}

// TestSizeOfNoRunsUnmeasured: a store with no runs at all reads every command as unmeasured, with no error.
func TestSizeOfNoRunsUnmeasured(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	requireCommandSize(t, s, "orrery", "", "", []string{"make", "check"}, CommandSize{})
	requireCommandSize(t, s, "orrery", "", "", nil, CommandSize{})
}

// TestSizeOfArgvNeverRunUnmeasured: a command never run is unmeasured, though its project has measured runs of other
// commands of every kind, so no other command's size stands in for it.
func TestSizeOfArgvNeverRunUnmeasured(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ledgerRecord(t, s, "orrery", "node check", []string{"make", "lint"}, 3_000_000, 30, false, 100)
	ledgerRecord(t, s, "orrery", "node check", []string{"make", "test"}, 4_000_000, 40, false, 200)
	ledgerRecord(t, s, "orrery", "capture", []string{"make", "check"}, 7_000_000, 70, false, 300)
	requireCommandSize(t, s, "orrery", "", "", []string{"make", "vet"}, CommandSize{})
	requireCommandSize(t, s, "orrery", "", "", []string{"make", "lint"},
		CommandSize{CPUUsec: 3_000_000, PeakBytes: 30, Measured: true})
}

// TestSizeOfTwoTasksOneArgv: two tasks that run one argv are each sized from their own run, even though the later run is
// the other task's.
func TestSizeOfTwoTasksOneArgv(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "test", "./..."}
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Epic: "e1", Task: "t1", Argv: argv, Host: "vermissian",
		RunUsec: 3_000_000, Cost: &GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, Killed: ptrTo(false),
		Ended: ledgerTime(100), HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	})
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Epic: "e1", Task: "t2", Argv: argv, Host: "vermissian",
		RunUsec: 8_000_000, Cost: &GateCost{CPUUsec: 9_000_000, PeakBytes: 900}, Killed: ptrTo(false),
		Ended: ledgerTime(200), HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	})
	requireCommandSize(t, s, "orrery", "e1", "t1", argv, CommandSize{
		CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 3_000_000, Measured: true, Machine: "vermissian",
	})
	requireCommandSize(t, s, "orrery", "e1", "t2", argv, CommandSize{
		CPUUsec: 9_000_000, PeakBytes: 900, RunUsec: 8_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestSizeOfFallsBackToProject: a task with no measured run of a command is sized from the command's latest measured run
// in the project, with that run's machine. A task whose only run of the command was killed has no measurement of its
// own, so it reads the project's too. A task with a measured run of its own keeps its own size, though the project's run
// is later.
func TestSizeOfFallsBackToProject(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunStepGate, Repository: "orrery", Epic: "e1", Task: "t2", Argv: argv, Host: "vermissian",
		RunUsec: 2_000_000, Cost: &GateCost{CPUUsec: 1_000_000, PeakBytes: 100}, Killed: ptrTo(false),
		Ended: ledgerTime(50), HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	})
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunStepGate, Repository: "orrery", Epic: "e1", Task: "t3", Argv: argv, Host: "vermissian",
		RunUsec: 9_000_000, Cost: &GateCost{CPUUsec: 9_000_000, PeakBytes: 900}, Killed: ptrTo(true),
		Ended: ledgerTime(60), HeldUsec: ptrTo(int64(0)),
	})
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: argv, Host: "vermissian", Machine: "orrery-gate/64",
		WorkUsec: 3_000_000, RunUsec: 6_000_000, Cost: &GateCost{CPUUsec: 4_000_000, PeakBytes: 400},
		Killed: ptrTo(false), Ended: ledgerTime(100), MachineLoadStart: ptrTo(50.0), MachineLoadEnd: ptrTo(50.0),
		HeldUsec: ptrTo(int64(0)),
	})
	project := CommandSize{
		CPUUsec:   4_000_000,
		PeakBytes: 400,
		RunUsec:   6_000_000,
		WorkUsec:  3_000_000,
		Measured:  true,
		Machine:   "orrery-gate",
	}
	// t3's newest run of any outcome is its killed run on vermissian, so the size it gets from the project names that.
	t3 := project
	t3.Machine = "vermissian"
	requireCommandSize(t, s, "orrery", "", "", argv, project)
	requireCommandSize(t, s, "orrery", "e1", "t1", argv, project)
	requireCommandSize(t, s, "orrery", "e1", "t3", argv, t3)
	requireCommandSize(t, s, "orrery", "e1", "t2", argv, CommandSize{
		CPUUsec: 1_000_000, PeakBytes: 100, RunUsec: 2_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestSizeOfBoxRunBeforeReleaseGivesNoSize: a run on a machine other than its host, with a cost and no work_usec, is no
// measurement, so it gives no size, and its machine is the machine's name.
func TestSizeOfBoxRunBeforeReleaseGivesNoSize(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: argv, Host: "vermissian", Machine: "orrery-gate/64",
		RunUsec: 6_000_000, Cost: &GateCost{CPUUsec: 4_000_000, PeakBytes: 400}, Killed: ptrTo(false),
		Ended: ledgerTime(100), HeldUsec: ptrTo(int64(0)),
	})
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{Machine: "orrery-gate"})
}

// TestSizeOfBoxRunWithWorkUsec: a run on a machine other than its host that reported work_usec is a measurement, sized
// with its work, and its machine is the machine's name.
func TestSizeOfBoxRunWithWorkUsec(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: argv, Host: "vermissian", Machine: "orrery-gate/64",
		WorkUsec: 3_000_000, RunUsec: 6_000_000, Cost: &GateCost{CPUUsec: 4_000_000, PeakBytes: 400},
		Killed: ptrTo(false), Ended: ledgerTime(100), MachineLoadStart: ptrTo(50.0), MachineLoadEnd: ptrTo(50.0),
		HeldUsec: ptrTo(int64(0)),
	})
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec:   4_000_000,
		PeakBytes: 400,
		RunUsec:   6_000_000,
		WorkUsec:  3_000_000,
		Measured:  true,
		Machine:   "orrery-gate",
	})
}

// TestSizeOfLocalRun: a run with no machine of its own is sized, and its machine is its host.
func TestSizeOfLocalRun(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunStepGate, Repository: "orrery", Argv: argv, Host: "vermissian",
		RunUsec: 6_000_000, Cost: &GateCost{CPUUsec: 4_000_000, PeakBytes: 400}, Killed: ptrTo(false),
		Ended: ledgerTime(100), HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	})
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 4_000_000, PeakBytes: 400, RunUsec: 6_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestSizeOfMachineSkipsRoutedRuns: a run that routes placed on another machine does not name the machine the command is
// judged on, since a request with no routes never goes there; the newest run the command placed itself does.
func TestSizeOfMachineSkipsRoutedRuns(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunStepGate, Repository: "orrery", Argv: argv, Host: "vermissian",
		RunUsec: 6_000_000, Cost: &GateCost{CPUUsec: 4_000_000, PeakBytes: 400}, Killed: ptrTo(false),
		Ended: ledgerTime(100), HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	})
	recordSizedRun(t, s, ProcessRun{
		Kind: ProcessRunStepGate, Repository: "orrery", Argv: argv, Host: "vermissian", Machine: "gnomon/16",
		Runner: "box", RunUsec: 6_000_000, Cost: &GateCost{CPUUsec: 4_000_000, PeakBytes: 400}, Killed: ptrTo(false),
		Ended: ledgerTime(200), MachineLoadStart: ptrTo(50.0), MachineLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	})
	size, err := s.CommandSize(t.Context(), "orrery", "", "", argv)
	if err != nil {
		t.Fatalf("CommandSize: %v", err)
	}
	if size.Machine != "vermissian" {
		t.Fatalf("CommandSize machine = %q, want vermissian: the routed run on gnomon names no machine", size.Machine)
	}
}

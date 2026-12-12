package store

import "testing"

// uncrowdedCaptureRun returns a capture run of argv in the orrery project that ran on vermissian and was not killed.
// It measured cpu microseconds of CPU time and peak bytes of memory, ran for run microseconds and held none of that
// time, ended offset seconds after the base, and recorded host loads of 50 at its start and at its end, so it is
// uncrowded.
func uncrowdedCaptureRun(argv []string, offset, cpu, peak, run int64) ProcessRun {
	return ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: argv, Host: "vermissian", RunUsec: run,
		Cost: &GateCost{CPUUsec: cpu, PeakBytes: peak}, Killed: ptrTo(false), Ended: ledgerTime(offset),
		HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0), HeldUsec: ptrTo(int64(0)),
	}
}

// TestCommandSizeLargestOfNewestTenUncrowded: a command is sized from its newest 10 uncrowded runs, with the peak of
// the largest of them and the CPU, run and work of the run with the most cores. The eleventh-newest run has the
// largest peak and the most cores of all, and it is ignored; the largest peak and the most cores come from different
// runs.
func TestCommandSizeLargestOfNewestTenUncrowded(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "test", "./..."}
	const run = 10_000_000
	for offset := int64(1); offset <= 12; offset++ {
		cpu, peak := int64(10_000_000), int64(100)
		switch offset {
		case 2:
			cpu, peak = 90_000_000, 9_000
		case 7:
			cpu = 50_000_000
		case 9:
			peak = 700
		}
		recordSizedRun(t, s, uncrowdedCaptureRun(argv, offset, cpu, peak, run))
	}
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 50_000_000, PeakBytes: 700, RunUsec: run, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeNewestCrowdedRunSizes: a run whose loads are over 100 sizes its command as an uncrowded run does, so
// when the newest runs of a command were crowded, they size it, and the larger crowded runs are the size, not the older
// runs.
func TestCommandSizeNewestCrowdedRunSizes(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	recordSizedRun(t, s, uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000))
	recordSizedRun(t, s, uncrowdedCaptureRun(argv, 2, 3_000_000, 30, 4_000_000))
	crowdedStart := uncrowdedCaptureRun(argv, 3, 90_000_000, 9_000, 4_000_000)
	crowdedStart.HostLoadStart = ptrTo(101.0)
	recordSizedRun(t, s, crowdedStart)
	crowdedEnd := uncrowdedCaptureRun(argv, 4, 90_000_000, 9_000, 4_000_000)
	crowdedEnd.HostLoadEnd = ptrTo(120.0)
	recordSizedRun(t, s, crowdedEnd)
	crowdedMachine := uncrowdedCaptureRun(argv, 5, 90_000_000, 9_000, 4_000_000)
	crowdedMachine.MachineLoadStart, crowdedMachine.MachineLoadEnd = ptrTo(150.0), ptrTo(40.0)
	recordSizedRun(t, s, crowdedMachine)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 90_000_000, PeakBytes: 9_000, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeCrowdedStartOrEndSizes: a run whose load at its start is over 100, and one whose load at its end is
// over 100, size the command as the uncrowded run does, so the largest of them is the size.
func TestCommandSizeCrowdedStartOrEndSizes(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "vet"}
	atLimit := uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000)
	atLimit.HostLoadStart, atLimit.HostLoadEnd = ptrTo(100.0), ptrTo(100.0)
	recordSizedRun(t, s, atLimit)
	crowdedStart := uncrowdedCaptureRun(argv, 2, 90_000_000, 9_000, 4_000_000)
	crowdedStart.HostLoadStart, crowdedStart.HostLoadEnd = ptrTo(101.0), ptrTo(10.0)
	recordSizedRun(t, s, crowdedStart)
	crowdedEnd := uncrowdedCaptureRun(argv, 3, 90_000_000, 9_000, 4_000_000)
	crowdedEnd.HostLoadStart, crowdedEnd.HostLoadEnd = ptrTo(10.0), ptrTo(101.0)
	recordSizedRun(t, s, crowdedEnd)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 90_000_000, PeakBytes: 9_000, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeLoadsNotReadWhenRecorded: the loads a run recorded are not read, so a run whose machine loads are over
// 100 sizes the command even when its host loads are low, and a run whose host loads are over 100 sizes it even when
// its machine loads are low, and the largest of them is the size.
func TestCommandSizeLoadsNotReadWhenRecorded(t *testing.T) {
	t.Parallel()
	t.Run("recorded machine loads are not read", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "check"}
		hostOnly := uncrowdedCaptureRun(argv, 1, 1_000_000, 10, 2_000_000)
		recordSizedRun(t, s, hostOnly)
		hostCrowdedMachineFree := uncrowdedCaptureRun(argv, 2, 2_000_000, 20, 2_000_000)
		hostCrowdedMachineFree.HostLoadStart, hostCrowdedMachineFree.HostLoadEnd = ptrTo(200.0), ptrTo(200.0)
		hostCrowdedMachineFree.MachineLoadStart, hostCrowdedMachineFree.MachineLoadEnd = ptrTo(30.0), ptrTo(30.0)
		recordSizedRun(t, s, hostCrowdedMachineFree)
		machineCrowded := uncrowdedCaptureRun(argv, 3, 9_000_000, 90, 2_000_000)
		machineCrowded.HostLoadStart, machineCrowded.HostLoadEnd = ptrTo(10.0), ptrTo(10.0)
		machineCrowded.MachineLoadStart, machineCrowded.MachineLoadEnd = ptrTo(150.0), ptrTo(10.0)
		recordSizedRun(t, s, machineCrowded)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 9_000_000, PeakBytes: 90, RunUsec: 2_000_000, Measured: true, Machine: "vermissian",
		})
	})
	t.Run("recorded host loads are not read", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "lint"}
		uncrowdedHost := uncrowdedCaptureRun(argv, 1, 3_000_000, 30, 4_000_000)
		uncrowdedHost.HostLoadStart, uncrowdedHost.HostLoadEnd = ptrTo(20.0), ptrTo(20.0)
		recordSizedRun(t, s, uncrowdedHost)
		crowdedHost := uncrowdedCaptureRun(argv, 2, 9_000_000, 90, 4_000_000)
		crowdedHost.HostLoadStart, crowdedHost.HostLoadEnd = ptrTo(150.0), ptrTo(20.0)
		recordSizedRun(t, s, crowdedHost)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 9_000_000, PeakBytes: 90, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
		})
	})
}

// TestCommandSizeMissingLoadSizes: a run missing a load of the pair it reads sizes its command as a run with both loads
// does. A run with only its host loads, one missing a host load, one with no loads at all, and one whose only machine
// load is its end all size it, so the largest of them is the size.
func TestCommandSizeMissingLoadSizes(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "vet"}
	recordSizedRun(t, s, uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000))
	machineStartOnly := uncrowdedCaptureRun(argv, 2, 90_000_000, 9_000, 4_000_000)
	machineStartOnly.MachineLoadStart = ptrTo(10.0)
	recordSizedRun(t, s, machineStartOnly)
	hostEndMissing := uncrowdedCaptureRun(argv, 3, 90_000_000, 9_000, 4_000_000)
	hostEndMissing.HostLoadEnd = nil
	recordSizedRun(t, s, hostEndMissing)
	noLoads := uncrowdedCaptureRun(argv, 4, 90_000_000, 9_000, 4_000_000)
	noLoads.HostLoadStart, noLoads.HostLoadEnd = nil, nil
	recordSizedRun(t, s, noLoads)
	machineEndOnly := uncrowdedCaptureRun(argv, 5, 90_000_000, 9_000, 4_000_000)
	machineEndOnly.HostLoadStart, machineEndOnly.HostLoadEnd = nil, nil
	machineEndOnly.MachineLoadEnd = ptrTo(10.0)
	recordSizedRun(t, s, machineEndOnly)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 90_000_000, PeakBytes: 9_000, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeAllCrowdedIsMeasured: a command whose runs are all crowded is measured by them, as a command whose
// runs are uncrowded is, and it names the machine of its newest run of any outcome.
func TestCommandSizeAllCrowdedIsMeasured(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "build"}
	crowdedHost := uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000)
	crowdedHost.HostLoadStart = ptrTo(120.0)
	recordSizedRun(t, s, crowdedHost)
	crowdedBox := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 6_000_000)
	crowdedBox.Machine, crowdedBox.WorkUsec = "orrery-gate/64", 3_000_000
	crowdedBox.MachineLoadStart, crowdedBox.MachineLoadEnd = ptrTo(120.0), ptrTo(120.0)
	recordSizedRun(t, s, crowdedBox)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 9_000_000, PeakBytes: 900, RunUsec: 6_000_000, WorkUsec: 3_000_000, Measured: true,
		Machine: "orrery-gate",
	})
}

// TestCommandSizeTaskRunsBeforeProject: a task that has a run of a command that sizes it is sized from its own runs,
// though the project has a newer and larger run of it. A task whose only run of the command sizes nothing, as one that
// held all its time does, is sized from the project's.
func TestCommandSizeTaskRunsBeforeProject(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "test"}
	taskRun := uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000)
	taskRun.Epic, taskRun.Task = "e1", "t1"
	recordSizedRun(t, s, taskRun)
	otherTask := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 4_000_000)
	otherTask.Epic, otherTask.Task = "e1", "t2"
	recordSizedRun(t, s, otherTask)
	crowdedTask := uncrowdedCaptureRun(argv, 3, 90_000_000, 9_000, 4_000_000)
	crowdedTask.Epic, crowdedTask.Task = "e1", "t3"
	crowdedTask.HeldUsec = ptrTo(int64(4_000_000))
	recordSizedRun(t, s, crowdedTask)
	requireCommandSize(t, s, "orrery", "e1", "t1", argv, CommandSize{
		CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
	requireCommandSize(t, s, "orrery", "e1", "t3", argv, CommandSize{
		CPUUsec: 9_000_000, PeakBytes: 900, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeJudgedMachineIsNewestRunOfAnyOutcome: the machine of a sized command is that of its newest run of any
// outcome, so a killed run on another machine, newer than the uncrowded run that sizes the command, names the machine.
// An unmeasured command with only such a killed run names its machine too.
func TestCommandSizeJudgedMachineIsNewestRunOfAnyOutcome(t *testing.T) {
	t.Parallel()
	killedOnOtherBox := func(argv []string, offset int64) ProcessRun {
		run := uncrowdedCaptureRun(argv, offset, 9_000_000, 900, 4_000_000)
		run.Killed, run.Machine = ptrTo(true), "other-box/16"
		return run
	}
	t.Run("sized", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "check"}
		recordSizedRun(t, s, uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000))
		recordSizedRun(t, s, killedOnOtherBox(argv, 2))
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "other-box",
		})
	})
	t.Run("unmeasured", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "vet"}
		recordSizedRun(t, s, killedOnOtherBox(argv, 1))
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{Machine: "other-box"})
	})
}

// TestCommandSizeNewestRunWithNoMachine: an unmeasured command names the machine its newest run reported, which is
// empty when that run reported none, and it does not take the run's host. A sized command names its newest run's host
// when that run reported no machine.
func TestCommandSizeNewestRunWithNoMachine(t *testing.T) {
	t.Parallel()
	t.Run("unmeasured", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "lint"}
		crowdedHost := uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000)
		crowdedHost.HostLoadStart = ptrTo(120.0)
		crowdedHost.HeldUsec = ptrTo(int64(4_000_000))
		recordSizedRun(t, s, crowdedHost)
		loadless := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 4_000_000)
		loadless.HostLoadStart, loadless.HostLoadEnd = nil, nil
		loadless.HeldUsec = ptrTo(int64(4_000_000))
		recordSizedRun(t, s, loadless)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{Machine: ""})
	})
	t.Run("sized", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "test"}
		recordSizedRun(t, s, uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000))
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
		})
	})
}

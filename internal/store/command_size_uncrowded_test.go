package store

import "testing"

// uncrowdedCaptureRun returns a capture run of argv in the orrery project that ran on vermissian and was not killed.
// It measured cpu microseconds of CPU time and peak bytes of memory, ran for run microseconds, ended offset seconds
// after the base, and recorded host loads of 50 at its start and at its end, so it is uncrowded.
func uncrowdedCaptureRun(argv []string, offset, cpu, peak, run int64) ProcessRun {
	return ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: argv, Host: "vermissian", RunUsec: run,
		Cost: &GateCost{CPUUsec: cpu, PeakBytes: peak}, Killed: ptrTo(false), Ended: ledgerTime(offset),
		HostLoadStart: ptrTo(50.0), HostLoadEnd: ptrTo(50.0),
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

// TestCommandSizeOlderUncrowdedWhenNewestCrowded: when the newest runs of a command were crowded, it is sized from the
// older uncrowded runs, and the crowded runs, which would otherwise be larger, are left out.
func TestCommandSizeOlderUncrowdedWhenNewestCrowded(t *testing.T) {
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
		CPUUsec: 3_000_000, PeakBytes: 30, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeCrowdedStartOrEndLeftOut: a run whose load at its start is over 100, and one whose load at its end is
// over 100, are each left out. A run whose loads are both exactly 100 is uncrowded, so it sizes the command.
func TestCommandSizeCrowdedStartOrEndLeftOut(t *testing.T) {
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
		CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeUncrowdedReadsMachineLoadWhenRecorded: a run that recorded a machine load reads its machine loads, so
// machine loads over 100 leave it out even when its host loads are low, and its low machine loads count even when its
// host loads are over 100. A run that recorded no machine load reads its host loads.
func TestCommandSizeUncrowdedReadsMachineLoadWhenRecorded(t *testing.T) {
	t.Parallel()
	t.Run("machine loads decide when recorded", func(t *testing.T) {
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
			CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 2_000_000, Measured: true, Machine: "vermissian",
		})
	})
	t.Run("host loads decide when no machine load is recorded", func(t *testing.T) {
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
			CPUUsec: 3_000_000, PeakBytes: 30, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
		})
	})
}

// TestCommandSizeMissingLoadLeftOut: a run missing a load of the pair it reads sizes nothing. A run that recorded a
// machine load reads the machine pair, so one with only its host loads is left out, and so is one missing a host load
// it reads, one with no loads at all, and one whose only machine load is its end.
func TestCommandSizeMissingLoadLeftOut(t *testing.T) {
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
		CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
	})
}

// TestCommandSizeAllCrowdedIsUnmeasured: a command whose runs are all crowded is unmeasured, as a command with no runs
// is, and it still names the machine of its newest run of any outcome.
func TestCommandSizeAllCrowdedIsUnmeasured(t *testing.T) {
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
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{Machine: "orrery-gate"})
}

// TestCommandSizeTaskRunsBeforeProject: a task that has an uncrowded run of a command is sized from its own runs,
// though the project has a newer and larger run of it. A task whose only runs are crowded is sized from the project's.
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
	crowdedTask.HostLoadStart = ptrTo(120.0)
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
		recordSizedRun(t, s, crowdedHost)
		loadless := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 4_000_000)
		loadless.HostLoadStart, loadless.HostLoadEnd = nil, nil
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

package store

import (
	"math"
	"testing"
)

// TestHeldTimeSizesRunAt300PercentLoad: a run at 300 percent load on its host and on its machine sizes its command, and
// its cores are its CPU time over the time it was free to work: its work less its held time. Here 712 CPU seconds over
// 95 seconds of work, 2 of them held, is 7.7 cores, and its run time is less its held time too.
func TestHeldTimeSizesRunAt300PercentLoad(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	run := uncrowdedCaptureRun(argv, 1, 712_000_000, 400, 120_000_000)
	run.HostLoadStart, run.HostLoadEnd = ptrTo(300.0), ptrTo(300.0)
	run.MachineLoadStart, run.MachineLoadEnd = ptrTo(300.0), ptrTo(300.0)
	run.WorkUsec, run.HeldUsec = 95_000_000, ptrTo(int64(2_000_000))
	recordSizedRun(t, s, run)
	want := CommandSize{
		CPUUsec: 712_000_000, PeakBytes: 400, RunUsec: 118_000_000, WorkUsec: 93_000_000, Measured: true,
		Machine: "vermissian",
	}
	requireCommandSize(t, s, "orrery", "", "", argv, want)
	if cores := runCores(want.CPUUsec, want.RunUsec, want.WorkUsec); math.Round(cores*10) != 77 {
		t.Errorf("cores of %+v = %v, want 7.7", want, cores)
	}
}

// TestHeldTimeRunWithoutHeldSizesNothing: a run that recorded no held time sizes nothing, though it measured a cost, as
// a run recorded before held time was kept does. A command with only such a run is unmeasured, and an older run that
// recorded a held time sizes the command.
func TestHeldTimeRunWithoutHeldSizesNothing(t *testing.T) {
	t.Parallel()
	t.Run("a run with no held time is unmeasured", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "check"}
		run := uncrowdedCaptureRun(argv, 1, 9_000_000, 900, 4_000_000)
		run.HeldUsec = nil
		recordSizedRun(t, s, run)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{})
	})
	t.Run("an older run that recorded held time sizes the command", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "vet"}
		recordSizedRun(t, s, uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000))
		newer := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 4_000_000)
		newer.HeldUsec = nil
		recordSizedRun(t, s, newer)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
		})
	})
}

// TestHeldTimeHeldAllTimeSizesNothing: a run held for at least its whole time sizes nothing, so its peak and its cores
// are left out. Its time is its work when it reported work, so a box run held for all its work sizes nothing, though
// its run time is longer. A command with only such runs is unmeasured.
func TestHeldTimeHeldAllTimeSizesNothing(t *testing.T) {
	t.Parallel()
	t.Run("a run held for its whole run time sizes nothing", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "check"}
		recordSizedRun(t, s, uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000))
		heldAll := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 4_000_000)
		heldAll.HeldUsec = ptrTo(int64(4_000_000))
		recordSizedRun(t, s, heldAll)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 2_000_000, PeakBytes: 20, RunUsec: 4_000_000, Measured: true, Machine: "vermissian",
		})
	})
	t.Run("a box run held for its whole work sizes nothing", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "lint"}
		box := uncrowdedCaptureRun(argv, 1, 9_000_000, 900, 6_000_000)
		box.Machine, box.WorkUsec, box.HeldUsec = "orrery-gate/64", 3_000_000, ptrTo(int64(3_000_000))
		recordSizedRun(t, s, box)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{Machine: "orrery-gate"})
	})
}

// TestHeldTimeAllWithoutHeldUnsized: a command whose runs all recorded no held time is unmeasured, in its task and in
// its project alike, so a task's runs with no held time are no size, and the project's runs are none either.
func TestHeldTimeAllWithoutHeldUnsized(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "vet"}
	first := uncrowdedCaptureRun(argv, 1, 2_000_000, 20, 4_000_000)
	first.Epic, first.Task, first.HeldUsec = "e1", "t1", nil
	recordSizedRun(t, s, first)
	second := uncrowdedCaptureRun(argv, 2, 9_000_000, 900, 4_000_000)
	second.HeldUsec = nil
	recordSizedRun(t, s, second)
	requireCommandSize(t, s, "orrery", "e1", "t1", argv, CommandSize{})
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{})
}

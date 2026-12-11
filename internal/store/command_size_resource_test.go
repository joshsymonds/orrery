package store

import "testing"

// resourceRun returns uncrowdedCaptureRun of argv with its GPUs kept busy and peak video memory set to gpus and vram,
// and with instance as the machine instance it ran on.
func resourceRun(argv []string, offset, cpu, peak, run int64, gpus float64, vram int64, instance string) ProcessRun {
	r := uncrowdedCaptureRun(argv, offset, cpu, peak, run)
	r.GPU, r.PeakVRAMBytes, r.MachineInstance = ptrTo(gpus), ptrTo(vram), instance
	return r
}

// TestResourceCommandSizeFourResourcesFromUncrowdedRuns: a command is sized in cores, memory, GPU and video memory from
// its newest uncrowded runs only. The video memory is the largest of the runs, and the GPU is the GPU of the run with
// the most cores, not the largest GPU of them, and a crowded run larger in all four is left out.
func TestResourceCommandSizeFourResourcesFromUncrowdedRuns(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "test", "./..."}
	const run = 4_000_000
	recordSizedRun(t, s, resourceRun(argv, 1, 8_000_000, 10, run, 1, 300, "i-a"))
	recordSizedRun(t, s, resourceRun(argv, 2, 12_000_000, 40, run, 2, 100, "i-b"))
	recordSizedRun(t, s, resourceRun(argv, 3, 4_000_000, 50, run, 4, 200, "i-c"))
	crowded := resourceRun(argv, 0, 90_000_000, 9_000, run, 8, 9_000, "i-x")
	crowded.HostLoadStart = ptrTo(120.0)
	recordSizedRun(t, s, crowded)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 12_000_000, PeakBytes: 50, RunUsec: run, GPU: 2, VRAMBytes: 300, Measured: true,
		Machine: "vermissian", Instance: "i-c",
	})
}

// TestResourceCommandSizeInstanceOfNewestRunOfAnyOutcome: the instance is that of the command's newest run of any
// outcome. A killed run newer than the uncrowded runs that size the command names its instance, and the sizes stay
// those of the uncrowded runs. A command with only a killed run is unmeasured and names the instance of that run.
func TestResourceCommandSizeInstanceOfNewestRunOfAnyOutcome(t *testing.T) {
	t.Parallel()
	t.Run("sized", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "check"}
		recordSizedRun(t, s, resourceRun(argv, 1, 8_000_000, 10, 4_000_000, 1, 300, "i-a"))
		killed := resourceRun(argv, 2, 90_000_000, 900, 4_000_000, 8, 9_000, "i-b")
		killed.Killed = ptrTo(true)
		recordSizedRun(t, s, killed)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
			CPUUsec: 8_000_000, PeakBytes: 10, RunUsec: 4_000_000, GPU: 1, VRAMBytes: 300, Measured: true,
			Machine: "vermissian", Instance: "i-b",
		})
	})
	t.Run("unmeasured", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"make", "vet"}
		killed := resourceRun(argv, 1, 90_000_000, 900, 4_000_000, 8, 9_000, "i-c")
		killed.Killed = ptrTo(true)
		recordSizedRun(t, s, killed)
		requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{Instance: "i-c"})
	})
}

// TestResourceCommandSizeUnrecordedGPUReadsZero: a run that recorded no GPU reads as zero of it, so the GPU of the run
// with the most cores is zero when that run recorded none, though an older run recorded one. The video memory is still
// the largest one recorded.
func TestResourceCommandSizeUnrecordedGPUReadsZero(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "lint"}
	recordSizedRun(t, s, resourceRun(argv, 1, 4_000_000, 10, 4_000_000, 2, 800, "i-a"))
	recordSizedRun(t, s, uncrowdedCaptureRun(argv, 2, 9_000_000, 90, 4_000_000))
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 9_000_000, PeakBytes: 90, RunUsec: 4_000_000, VRAMBytes: 800, Measured: true, Machine: "vermissian",
	})
}

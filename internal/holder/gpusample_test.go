package holder

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// gpuTestGateLimit is the limit of the gate the GPU holder test runs: one sample interval and a half, so the sampler
// takes one sample before the limit stops the child.
const gpuTestGateLimit = 1500 * time.Millisecond

// fakeGPU answers a sampler's nvidia-smi commands with the reports a test sets before each sample: apps for the
// compute-apps query, which fails with appsErr when that is set, and pmon for the pmon report. A sample ends with its
// last command, and its end is sent on sampled, so a test knows the sample was taken. sampled has room for one end.
type fakeGPU struct {
	apps, pmon []byte
	appsErr    error
	sampled    chan struct{}
}

// newFakeGPU returns a fake with no reports set.
func newFakeGPU() *fakeGPU {
	return &fakeGPU{sampled: make(chan struct{}, 1)}
}

// run is the gpuCommand of the fake.
func (f *fakeGPU) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	if slices.Contains(args, "pmon") {
		defer f.endSample()
		return f.pmon, nil
	}
	if f.appsErr != nil {
		defer f.endSample()
		return nil, f.appsErr
	}
	return f.apps, nil
}

// endSample records that a sample ended.
func (f *fakeGPU) endSample() {
	f.sampled <- struct{}{}
}

// inventedSample is one sample a test invents: the pids its scope holds when the sample is taken, and what the reports
// give, or appsErr when the compute-apps query fails.
type inventedSample struct {
	procs   string
	apps    string
	pmon    string
	appsErr error
}

// takeSamples runs a sampler of scope over a fake clock and a fake nvidia-smi, and takes one sample for each of samples.
// The scope's pids and the reports are set before each tick, so each sample sees its own. It returns the GPU use the
// samples measured.
func takeSamples(t *testing.T, scope string, samples []inventedSample) *GPUUse {
	t.Helper()
	clock := newFakeClock()
	gpu := newFakeGPU()
	sampler := gpuSampler{
		run: gpu.run, scope: scope, interval: gpuSampleEvery, logger: slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tick := func() <-chan time.Time { return clock.After(gpuSampleEvery) }
	done := make(chan *GPUUse, 1)
	go func() {
		done <- sampler.watch(ctx, tick)
	}()
	for _, sample := range samples {
		clock.waitArmed(t, 1)
		writeScopeFile(t, scope, "cgroup.procs", sample.procs)
		gpu.apps, gpu.appsErr, gpu.pmon = []byte(sample.apps), sample.appsErr, []byte(sample.pmon)
		clock.Advance(gpuSampleEvery)
		<-gpu.sampled
	}
	cancel()
	return <-done
}

// scopedSamples are two invented samples of a scope. The first holds pids 100 and 101, and the second holds only 100,
// which has no SM percent to give. Pid 200 is outside the scope in both, and its use must count for nothing.
func scopedSamples() []inventedSample {
	return []inventedSample{
		{
			procs: "100\n101\n",
			apps:  "100, 512\n101, 2048\n200, 4096\n",
			pmon: "    0    100    C    50    10    0    0    0    0    512    -    python\n" +
				"    0    101    C    25     5    0    0    0    0   2048    -    python\n" +
				"    0    200    C    90    20    0    0    0    0   4096    -    other\n",
		},
		{
			procs: "100\n",
			apps:  "100, 1024\n200, 8192\n",
			pmon: "    0    100    C     -    -    0    0    0    0   1024    -    python\n" +
				"    0    200    C   100   20    0    0    0    0   8192    -    other\n",
		},
	}
}

// TestGPUTimeSumsOnlyTheScopesOwnPids checks the GPU time of invented samples: each scoped process's SM percent times the
// sample's interval, summed over the samples, with the process outside the scope and the "-" row left out. The first
// sample gives 50% and 25% of a second, 750 ms, and the second gives nothing.
func TestGPUTimeSumsOnlyTheScopesOwnPids(t *testing.T) {
	t.Parallel()
	got := takeSamples(t, t.TempDir(), scopedSamples())
	if got == nil || got.GPUUsec != 750_000 {
		t.Fatalf("GPU use = %+v, want 750000 us of GPU time", got)
	}
}

// TestVRAMPeakIsTheLargestScopeSum checks the video memory peak of invented samples: the largest sum, over the samples,
// of the video memory of the scoped processes. The first sample's two processes hold 2560 MiB together, which beats the
// second sample's 1024 MiB, and it is not the sum of each process's own peak, which would be 3072 MiB.
func TestVRAMPeakIsTheLargestScopeSum(t *testing.T) {
	t.Parallel()
	got := takeSamples(t, t.TempDir(), scopedSamples())
	if got == nil || got.PeakVRAMBytes != 2560*bytesPerMiB {
		t.Fatalf("GPU use = %+v, want a video memory peak of 2560 MiB", got)
	}
}

// TestGPUSampleLeavesOutAFailedSample checks that a sample whose compute-apps query fails adds nothing, and the samples
// around it still count.
func TestGPUSampleLeavesOutAFailedSample(t *testing.T) {
	t.Parallel()
	scope := t.TempDir()
	got := takeSamples(t, scope, []inventedSample{
		{procs: "100\n", appsErr: errors.New("driver busy")},
		{
			procs: "100\n",
			apps:  "100, 512\n",
			pmon:  "    0    100    C    40    10    0    0    0    0    512    -    python\n",
		},
	})
	want := &GPUUse{GPUUsec: 400_000, PeakVRAMBytes: 512 * bytesPerMiB}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GPU use = %+v, want %+v", got, want)
	}
}

// TestGPUSampleMeasuresNothingWithoutNvidiaSMI checks that a sampler whose nvidia-smi is not installed measures nothing:
// it reports no GPU use at all, not a zero one.
func TestGPUSampleMeasuresNothingWithoutNvidiaSMI(t *testing.T) {
	t.Parallel()
	scope := t.TempDir()
	if got := takeSamples(t, scope, []inventedSample{{procs: "100\n", appsErr: exec.ErrNotFound}}); got != nil {
		t.Fatalf("GPU use = %+v, want none without nvidia-smi", got)
	}
}

// TestGPUExitCostCarriesTheSampledUse checks that a gate whose holder runs in a scope records the GPU use its sampler
// measured in the cost of its exit record. The fake clock drives the holder: its first tick takes the one sample, and the
// gate limit, half a tick later, stops the child.
func TestGPUExitCostCarriesTheSampledUse(t *testing.T) {
	t.Parallel()
	mem, scope := fakeCostScope(t)
	writeScopeFile(t, scope, "cpu.stat", "usage_usec 4200\n")
	writeScopeFile(t, scope, "memory.peak", "8388608\n")
	writeScopeFile(t, scope, "cgroup.procs", "100\n")
	gpu := newFakeGPU()
	gpu.apps = []byte("100, 512\n")
	gpu.pmon = []byte("    0    100    C    50    10    0    0    0    0    512    -    python\n")
	// A shell can ignore QUIT before exec. With the clock frozen after the limit,
	// the grace timer would never escalate it. Arm the trap before announcing readiness.
	ready := mkFifo(t, filepath.Join(scope, "ready"))
	hold := mkFifo(t, filepath.Join(scope, "hold"))
	script := `trap 'printf stopped; exit 0' QUIT; exec 3<>"$2"; : >"$1"; read -r line <&3`
	cfg := costHolderConfig(t, mem, gpuTestGateLimit, "-c", script, "sh", ready, hold)
	cfg.gpu = gpu.run
	clock := newFakeClock()
	cfg.Clock = clock
	run := startHolder(t.Context(), t, cfg)
	awaitFifo(t, ready)
	// The holder arms four timers on the clock before it takes its first tick: its watch of the directory, its live
	// output, the GPU sampler's tick and the gate limit. Once all four are armed, the first tick is the sampler's.
	if !clock.waitArmedOr(4, run.done) {
		t.Fatal("holder ended before its timers were armed")
	}
	clock.Advance(gpuSampleEvery)
	<-gpu.sampled
	clock.Advance(gpuTestGateLimit - gpuSampleEvery)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if run.exit.Stdout != "stopped" {
		t.Fatalf("gate did not acknowledge QUIT: %q", run.exit.Stdout)
	}
	want := &GateCost{
		CPUUsec: 4200, PeakBytes: 8388608, GPU: &GPUUse{GPUUsec: 500_000, PeakVRAMBytes: 512 * bytesPerMiB},
	}
	if !reflect.DeepEqual(run.exit.Cost, want) || run.exit.CostUnread != "" {
		t.Errorf("Run's exit cost = %+v, unread %q; want %+v, unread none", run.exit.Cost, run.exit.CostUnread, want)
	}
}

// TestGPUWireCarriesTheGPUUse checks that an exit record's GPU use crosses the wire, and that a record with no GPU use
// comes back with none.
func TestGPUWireCarriesTheGPUUse(t *testing.T) {
	t.Parallel()
	sampled := Exit{
		Reason: ReasonLimit, Code: -1, Signal: "terminated",
		Cost: &GateCost{
			CPUUsec: 4200, PeakBytes: 8388608,
			GPU: &GPUUse{GPUUsec: 500_000, PeakVRAMBytes: 512 * bytesPerMiB},
		},
	}
	unsampled := Exit{Reason: ReasonExited, Code: 0, Cost: &GateCost{CPUUsec: 4200, PeakBytes: 8388608}}
	var wire bytes.Buffer
	for _, exit := range []Exit{sampled, unsampled} {
		if err := WriteFrame(&wire, Frame{Type: TypeExit, Exit: &exit}); err != nil {
			t.Fatalf("WriteFrame: %v", err)
		}
	}
	reader := NewFrameReader(&wire)
	for _, want := range []Exit{sampled, unsampled} {
		frame, err := reader.Read()
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !reflect.DeepEqual(frame.Exit, &want) {
			t.Errorf("exit read back = %+v, want %+v", frame.Exit, want)
		}
	}
}

package holder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// gpuSampleEvery is the interval between the holder's samples of a gate's GPU use. A sample covers one interval.
const gpuSampleEvery = time.Second

// nvidiaSMI is the program a GPU sample reads the driver's per-process reports from.
const nvidiaSMI = "nvidia-smi"

// bytesPerMiB is the number of bytes in a MiB, the unit nvidia-smi reports video memory in.
const bytesPerMiB = 1 << 20

// The columns of a pmon row that a sample reads: the process id and the SM percent, which "-" gives for none.
const (
	pmonPidColumn = 1
	pmonSMColumn  = 3
)

// gpuCommand runs the program name with args and returns its standard output. A sample runs nvidia-smi through it, and
// a test replaces it with a fake that answers with invented reports. A program that is not installed fails with an error
// that matches exec.ErrNotFound.
type gpuCommand func(ctx context.Context, name string, args ...string) ([]byte, error)

// execGPUCommand runs the program name, found on the PATH, with args, and kills it once ctx ends. It is the gpuCommand a
// holder runs with. A program that is not on the PATH fails with an error that matches exec.ErrNotFound.
func execGPUCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("holder: find %s: %w", name, err)
	}
	var out bytes.Buffer
	cmd := &exec.Cmd{Path: path, Args: append([]string{name}, args...), Stdout: &out}
	if err = runBounded(ctx, cmd); err != nil {
		return nil, fmt.Errorf("holder: run %s: %w", name, err)
	}
	return out.Bytes(), nil
}

// gpuSampler samples the GPU use of the processes in one scope: the pids its cgroup.procs names, read at each sample.
type gpuSampler struct {
	// run runs nvidia-smi.
	run gpuCommand
	// scope is the directory of the scope, whose cgroup.procs names the pids of its processes.
	scope string
	// interval is the time one sample covers.
	interval time.Duration
	// logger receives a sample that failed.
	logger *slog.Logger
}

// gpuSample is what one sample measured: the GPU time the scope's processes used over the sample's interval, and the
// video memory they held.
type gpuSample struct {
	usec int64
	vram int64
}

// watch takes a sample each time tick delivers one, until ctx ends, and returns the GPU use the samples measured. It
// returns nil when no sample succeeded, and at once, with nil, when nvidia-smi is not installed: nothing is measured
// then. A sample that fails is logged and left out of the total. tick is called before each sample, and it returns the
// channel the next sample waits on, which the holder takes from its clock.
func (s gpuSampler) watch(ctx context.Context, tick func() <-chan time.Time) *GPUUse {
	var use *GPUUse
	for {
		select {
		case <-ctx.Done():
			return use
		case <-tick():
		}
		sample, err := s.sample(ctx)
		switch {
		case errors.Is(err, exec.ErrNotFound):
			return nil
		case err != nil:
			if ctx.Err() == nil {
				s.logger.DebugContext(ctx, "holder: sample GPU use", "err", err)
			}
		default:
			if use == nil {
				use = &GPUUse{}
			}
			use.GPUUsec += sample.usec
			use.PeakVRAMBytes = max(use.PeakVRAMBytes, sample.vram)
		}
	}
}

// sample reads the scope's pids, the compute-apps report and the pmon report, and returns what they show of the
// scope's own pids: their video memory, and their GPU time over the interval.
func (s gpuSampler) sample(ctx context.Context) (gpuSample, error) {
	pids, err := scopePids(s.scope)
	if err != nil {
		return gpuSample{}, err
	}
	// The compute-apps report: each line is a process id and its video memory in MiB.
	apps, err := s.run(ctx, nvidiaSMI, "--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits")
	if err != nil {
		return gpuSample{}, fmt.Errorf("holder: query GPU compute apps: %w", err)
	}
	vram, err := scopeVRAM(apps, pids)
	if err != nil {
		return gpuSample{}, err
	}
	// The pmon report of one sample: each row is a GPU, a process id, a type and the process's SM percent over the sample,
	// among other columns.
	pmon, err := s.run(ctx, nvidiaSMI, "pmon", "-s", "um", "-c", "1")
	if err != nil {
		return gpuSample{}, fmt.Errorf("holder: read GPU process usage: %w", err)
	}
	usec, err := scopeGPUUsec(pmon, pids, s.interval)
	if err != nil {
		return gpuSample{}, err
	}
	return gpuSample{usec: usec, vram: vram}, nil
}

// scopePids returns the set of pids the scope directory dir's cgroup.procs names.
func scopePids(dir string) (map[int]bool, error) {
	path := filepath.Join(dir, "cgroup.procs")
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("holder: read scope pids %s: %w", path, err)
	}
	pids := make(map[int]bool)
	for line := range strings.Lines(string(data)) {
		pid, convErr := strconv.Atoi(strings.TrimSpace(line))
		if convErr != nil {
			return nil, fmt.Errorf("holder: scope pid %q in %s: %w", strings.TrimSpace(line), path, convErr)
		}
		pids[pid] = true
	}
	return pids, nil
}

// scopeVRAM returns the video memory, in bytes, of the processes in pids that the compute-apps report apps names. Each
// line of the report is a process id and its used memory in MiB, separated by a comma. A process outside pids is left
// out, whatever its memory.
func scopeVRAM(apps []byte, pids map[int]bool) (int64, error) {
	var total int64
	for line := range strings.Lines(string(apps)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidField, memField, ok := strings.Cut(line, ",")
		if !ok {
			return 0, fmt.Errorf("holder: GPU compute app %q names no used memory", line)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(pidField))
		if err != nil {
			return 0, fmt.Errorf("holder: GPU compute app pid in %q: %w", line, err)
		}
		mib, err := strconv.ParseInt(strings.TrimSpace(memField), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("holder: GPU compute app used memory in %q: %w", line, err)
		}
		if pids[pid] {
			total += mib * bytesPerMiB
		}
	}
	return total, nil
}

// scopeGPUUsec returns the GPU time, in microseconds, of the processes in pids that the pmon report apps names: each
// process's SM percent times interval. A row is a GPU, a process id, a type and an SM percent, in whitespace-separated
// columns, and its SM percent is "-" for none. Lines that start with "#" are headers. A process outside pids is left out.
func scopeGPUUsec(report []byte, pids map[int]bool, interval time.Duration) (int64, error) {
	var total int64
	for line := range strings.Lines(string(report)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) <= pmonSMColumn {
			return 0, fmt.Errorf("holder: GPU process row %q has no SM column", strings.TrimSpace(line))
		}
		pid, err := strconv.Atoi(fields[pmonPidColumn])
		if err != nil {
			return 0, fmt.Errorf("holder: GPU process pid in %q: %w", strings.TrimSpace(line), err)
		}
		if !pids[pid] || fields[pmonSMColumn] == "-" {
			continue
		}
		sm, err := strconv.ParseInt(fields[pmonSMColumn], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("holder: GPU process SM percent in %q: %w", strings.TrimSpace(line), err)
		}
		total += sm * interval.Microseconds() / 100
	}
	return total, nil
}

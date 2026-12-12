package holder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const (
	// pulseTestLimit is the gate limit a pulse test gives its child. It is longer than any test runs on the fake clock, so
	// the limit never stops the child.
	pulseTestLimit = 2 * time.Hour
	// pulseOutputTicks bounds the ticks a pulse test waits for its child's output to reach the live file. The child's
	// output arrives in real time, so the ticks take as long as the child takes to print.
	pulseOutputTicks = 100_000
	// pulseUptime is the uptime file of a pulse test's procfs: 1000 seconds since boot.
	pulseUptime = "1000.00 0.00\n"
)

// failingGPU is the nvidia-smi of a pulse test. It fails each sample, which the GPU sampler logs and carries on past, so
// its tick keeps arming a timer.
func failingGPU(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("holder test: nvidia-smi is not run")
}

// pulseHolder is a gate holder over a fake clock, running a gate child the test names. Its procfs and its scope are fakes
// the test writes, and it is ended by the context it was started with.
type pulseHolder struct {
	clock  *fakeClock
	run    *running
	dir    string
	procfs string
	// scope is the scope's cgroup directory. It is empty for a holder with no scope.
	scope string
	// self is the holder's pid, which is the test's own.
	self int
	// child is the gate child's pid.
	child int
}

// startSleepHolder runs a gate holder whose child is the sleep binary itself, sleeping for an hour. No shell runs, so the
// child ends at once on the stop's QUIT, whenever that reaches it.
func startSleepHolder(ctx context.Context, t *testing.T, scoped bool) *pulseHolder {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatalf("find sleep: %v", err)
	}
	return startPulseHolder(ctx, t, scoped, sleep, "3600")
}

// startPulseHolder runs a gate holder whose child is the binary at path with args. A scoped holder runs in a fake scope
// with an empty CPU and memory record, and an unscoped one in no scope. The holder's clock is the fake clock, and it has
// armed its timers when startPulseHolder returns, so each tick is one sample.
func startPulseHolder(ctx context.Context, t *testing.T, scoped bool, path string, args ...string) *pulseHolder {
	t.Helper()
	cfg := newHolderConfig(t)
	clock := newFakeClock()
	cfg.Clock = clock
	procfs := t.TempDir()
	if err := os.WriteFile(filepath.Join(procfs, "uptime"), []byte(pulseUptime), 0o600); err != nil {
		t.Fatalf("write fake uptime: %v", err)
	}
	cfg.procfs = procfs
	cfg.gpu = failingGPU
	h := &pulseHolder{clock: clock, procfs: procfs, self: os.Getpid()}
	// The timers armed at a steady tick: the directory check, the live write and the gate limit, and the GPU sampler's when
	// the holder has a scope.
	timers := 3
	if scoped {
		mem, scope := fakeCostScope(t)
		writeScopeFile(t, scope, "cpu.stat", "usage_usec 0\n")
		writeScopeFile(t, scope, "memory.peak", "0\n")
		writeScopeFile(t, scope, "memory.current", "0\n")
		cfg.memory = mem
		h.scope = scope
		timers = 4
	} else {
		cfg.memory = memoryCap{self: filepath.Join(t.TempDir(), "no-cgroup"), root: t.TempDir()}
	}
	cfg.Child = ChildConfig{
		Path:           path,
		Args:           args,
		Dir:            t.TempDir(),
		GateLimit:      pulseTestLimit,
		StallPoint:     stallReportPoint,
		StallPointRuns: stallReportRuns,
	}
	h.run = startHolder(ctx, t, cfg)
	// Cleanups run last in, first out, so this one runs before startHolder's, which waits for Run to return.
	t.Cleanup(func() {
		endAfterContext(ctx, clock, h.run)
	})
	if !clock.waitArmedOr(timers, h.run.done) {
		t.Fatal("holder ended before its timers were armed")
	}
	pids, err := ReadPids(cfg.Dir)
	if err != nil {
		t.Fatalf("read the holder's pids: %v", err)
	}
	h.dir = cfg.Dir
	h.child = pids.Child
	return h
}

// endAfterContext waits for ctx to end, then advances clock by DefaultGrace each time the clock arms a timer, until run
// returns. A stop arms its grace only once its signal is sent, so a child that ignores the QUIT, such as a shell, gets
// its TERM and then its KILL. Each advance waits on the armed signal and on run, never on time. The capture of armed comes
// before the advance, so an arm made during the advance is not missed.
func endAfterContext(ctx context.Context, clock *fakeClock, run *running) {
	<-ctx.Done()
	for {
		clock.mu.Lock()
		armed := clock.armed
		clock.mu.Unlock()
		select {
		case <-run.done:
			return
		default:
		}
		clock.Advance(DefaultGrace)
		select {
		case <-armed:
		case <-run.done:
			return
		}
	}
}

// fakeProc is one process of an invented tree: its pid and parent, its command name, and its start and CPU time in clock
// ticks.
type fakeProc struct {
	pid, ppid            int
	name                 string
	startTicks, cpuTicks int64
}

// writeFakeProc writes the stat file of p under procfs. The fields a sample reads are p's, and the others are zero.
func writeFakeProc(t *testing.T, procfs string, p fakeProc) {
	t.Helper()
	dir := filepath.Join(procfs, strconv.Itoa(p.pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make fake process %d: %v", p.pid, err)
	}
	body := fmt.Sprintf("%d (%s) S %d 0 0 0 0 0 0 0 0 0 %d 0 0 0 0 0 1 0 %d\n",
		p.pid, p.name, p.ppid, p.cpuTicks, p.startTicks)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(body), 0o600); err != nil {
		t.Fatalf("write fake stat of process %d: %v", p.pid, err)
	}
}

// setProc writes the stat file of p under the holder's procfs.
func (h *pulseHolder) setProc(t *testing.T, p fakeProc) {
	t.Helper()
	writeFakeProc(t, h.procfs, p)
}

// removeProc removes the stat file of process pid, as a process that has ended leaves none.
func (h *pulseHolder) removeProc(t *testing.T, pid int) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(h.procfs, strconv.Itoa(pid))); err != nil {
		t.Fatalf("remove fake process %d: %v", pid, err)
	}
}

// setScope writes the scope's cgroup.procs: the holder's own pid, which a scope holds, and each of pids.
func (h *pulseHolder) setScope(t *testing.T, pids ...int) {
	t.Helper()
	var body string
	for _, pid := range slices.Concat([]int{h.self}, pids) {
		body += strconv.Itoa(pid) + "\n"
	}
	writeScopeFile(t, h.scope, "cgroup.procs", body)
}

// pulse returns the pulse the newest tick wrote to the live file.
func (h *pulseHolder) pulse(t *testing.T) Pulse {
	t.Helper()
	live, found := readLive(t, h.dir)
	if !found || live.Pulse == nil {
		t.Fatalf("live output %+v has no pulse, want one from the scope", live)
	}
	return *live.Pulse
}

// requireStall fails unless pulse has the current stall and the longest earlier stall given.
func requireStall(t *testing.T, what string, pulse Pulse, stall, earlier time.Duration) {
	t.Helper()
	if pulse.StallUsec != stall.Microseconds() || pulse.LongestEarlierStallUsec != earlier.Microseconds() {
		t.Fatalf("%s: stall %d us and longest earlier %d us, want %d us and %d us", what, pulse.StallUsec,
			pulse.LongestEarlierStallUsec, stall.Microseconds(), earlier.Microseconds())
	}
}

// processNames returns the names of procs, in order.
func processNames(procs []PulseProcess) []string {
	names := make([]string, 0, len(procs))
	for _, p := range procs {
		names = append(names, p.Name)
	}
	return names
}

// TestHolderPulseLeavesOutHolderAndSampler checks that a sample keeps neither the holder nor what the holder started other
// than the gate child, such as the GPU sampler's nvidia-smi. The holder's own stat and the sampler's are invented with
// CPU time, so either one a sample kept would show. The gate child and a process it started are kept.
func TestHolderPulseLeavesOutHolderAndSampler(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	const sampler, worker = 3001, 3002
	h.setProc(t, fakeProc{pid: h.self, ppid: 1, name: "orrery", cpuTicks: 500})
	h.setProc(t, fakeProc{pid: sampler, ppid: h.self, name: "nvidia-smi", cpuTicks: 900})
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setProc(t, fakeProc{pid: worker, ppid: h.child, name: "compile", cpuTicks: 100})
	h.setScope(t, sampler, h.child, worker)
	tickHolder(t, h.clock)

	pulse := h.pulse(t)
	if pulse.ProcessCount != 2 {
		t.Errorf("ProcessCount = %d, want 2: the gate child and its worker", pulse.ProcessCount)
	}
	if got := processNames(pulse.Processes); !slices.Equal(got, []string{"compile", "sh"}) {
		t.Errorf("processes = %q, want the worker and the gate child, most CPU time first", got)
	}
}

// TestHolderPulseProgressOnOutput checks that a run makes progress when its output rises: its stall restarts at the
// sample that first sees the output, with no CPU used and no process changed. The child prints once a line comes down a
// FIFO the test writes, after the stall has grown over three samples.
func TestHolderPulseProgressOnOutput(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("make the release FIFO: %v", err)
	}
	h := startPulseHolder(t.Context(), t, true, shPath(t),
		"-c", `read -r line < "$1"; echo "$line"; exec sleep 3600`, "sh", fifo)
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setScope(t, h.child)
	for range 3 {
		tickHolder(t, h.clock)
	}
	if got := h.pulse(t); got.OutputBytes != 0 || got.StallUsec != (2*time.Second).Microseconds() {
		t.Fatalf("before the release: output %d bytes and stall %d us, want none and 2 s", got.OutputBytes,
			got.StallUsec)
	}

	// Opening the FIFO for writing waits until the child opens it for reading, which it does at once.
	release, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open the release FIFO: %v", err)
	}
	if _, err = release.WriteString("go\n"); err != nil {
		t.Fatalf("write the release line: %v", err)
	}
	if err = release.Close(); err != nil {
		t.Fatalf("close the release FIFO: %v", err)
	}
	// The child's line is read in real time, so the ticks go on until the live file shows it.
	for range pulseOutputTicks {
		tickHolder(t, h.clock)
		got := h.pulse(t)
		if got.OutputBytes == 0 {
			continue
		}
		if want := int64(len("go\n")); got.OutputBytes != want || got.StallUsec != 0 ||
			!got.OutputAt.Equal(clockNow(h.clock)) {
			t.Fatalf("output %d bytes at %v, stall %d us; want %d bytes at the sample that saw it and no stall",
				got.OutputBytes, got.OutputAt, got.StallUsec, want)
		}
		return
	}
	t.Fatalf("the child's output never reached the live file in %d ticks", pulseOutputTicks)
}

// TestHolderPulseProgressOnProcessSet checks that a process that appears makes progress, and so does one that ends: the
// stall restarts at each change of the scope's processes, and the longest stall that ended is kept.
func TestHolderPulseProgressOnProcessSet(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	const other = 3001
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setScope(t, h.child)
	tickHolder(t, h.clock)
	tickHolder(t, h.clock)
	requireStall(t, "a second with no change", h.pulse(t), time.Second, 0)

	h.setProc(t, fakeProc{pid: other, ppid: h.child, name: "worker"})
	h.setScope(t, h.child, other)
	tickHolder(t, h.clock)
	got := h.pulse(t)
	requireStall(t, "a process appears", got, 0, 2*time.Second)
	if got.ProcessCount != 2 {
		t.Fatalf("ProcessCount = %d after a process appears, want 2", got.ProcessCount)
	}
	tickHolder(t, h.clock)
	tickHolder(t, h.clock)
	requireStall(t, "two seconds after it appears", h.pulse(t), 2*time.Second, 2*time.Second)

	h.removeProc(t, other)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)
	got = h.pulse(t)
	requireStall(t, "a process ends", got, 0, 3*time.Second)
	if got.ProcessCount != 1 {
		t.Fatalf("ProcessCount = %d after a process ends, want 1", got.ProcessCount)
	}
}

// TestHolderPulseProgressOnCPUSecond checks that a run makes progress once its processes have used another CPU-second
// since its last progress, with no output and no change of processes. The child's CPU time rises by 0.6 s a sample, so
// the second sample a second's rise is seen at is the one that makes progress.
func TestHolderPulseProgressOnCPUSecond(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setScope(t, h.child)
	// Each entry is the child's CPU time in ticks at a sample, and the stall and longest earlier stall the sample then shows.
	steps := []struct {
		cpuTicks int64
		stall    time.Duration
		earlier  time.Duration
	}{
		{cpuTicks: 60, stall: 0, earlier: 0},
		{cpuTicks: 120, stall: time.Second, earlier: 0},
		{cpuTicks: 180, stall: 0, earlier: 2 * time.Second},
		{cpuTicks: 240, stall: time.Second, earlier: 2 * time.Second},
		{cpuTicks: 300, stall: 0, earlier: 2 * time.Second},
	}
	for i, step := range steps {
		h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh", cpuTicks: step.cpuTicks})
		tickHolder(t, h.clock)
		requireStall(t, fmt.Sprintf("sample %d at %d ticks of CPU", i+1, step.cpuTicks), h.pulse(t),
			step.stall, step.earlier)
	}
}

// TestHolderPulseProgressOnMiBMoved checks that a tracker given byte totals makes progress once the total has risen by
// a MiB since its last progress, and derives the bytes over the last minute from the totals. The tracker takes the
// observations directly, since no sample reads a byte total.
func TestHolderPulseProgressOnMiBMoved(t *testing.T) {
	t.Parallel()
	const mib = bytesPerMiB
	var tracker pulseTracker
	start := time.Unix(1_000, 0)
	procs := []sampledProc{{pid: 1, name: "fetch"}}
	observe := func(sec int, total int64) {
		tracker.observe(pulseObservation{
			at: start.Add(time.Duration(sec) * time.Second), procs: procs, hasIO: true, ioBytes: total,
		})
	}
	observe(0, 0)
	observe(1, mib-1)
	requireStall(t, "a rise of a MiB less a byte", tracker.snapshot(), time.Second, 0)
	observe(2, mib)
	requireStall(t, "a rise of a MiB", tracker.snapshot(), 0, 2*time.Second)
	observe(3, 2*mib+5)
	requireStall(t, "a further rise of a MiB and 5 bytes", tracker.snapshot(), 0, 2*time.Second)
	observe(4, 2*mib+10)
	got := tracker.snapshot()
	requireStall(t, "a rise of 5 bytes", got, time.Second, 2*time.Second)
	if want := int64(2*mib + 10); got.IOMinuteBytes != want {
		t.Fatalf("IOMinuteBytes = %d, want %d: the total since the first observation within the minute",
			got.IOMinuteBytes, want)
	}
}

// TestHolderPulseSlowTreeStallsUntilCPUSecond checks that a tree using 5 ms of CPU a second, with no output, stays stalled
// until the second of 200 seconds at which it has used a CPU-second since its first sample, and then makes progress.
func TestHolderPulseSlowTreeStallsUntilCPUSecond(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setScope(t, h.child)
	// The child's CPU time is one tick, 10 ms, every two seconds: 5 ms a second, which /proc reports in whole ticks.
	for second := int64(1); second <= 200; second++ {
		h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh", cpuTicks: second / 2})
		tickHolder(t, h.clock)
		if second < 200 {
			requireStall(t, fmt.Sprintf("at %d s", second), h.pulse(t), time.Duration(second-1)*time.Second, 0)
			continue
		}
		requireStall(t, "at 200 s", h.pulse(t), 0, 199*time.Second)
	}
}

// TestHolderPulseCurrentStallIsLongest checks that a stall which is longer than the one that ended before it is the
// current stall, published beside the earlier one, and that the pulse carries the stall point the child was started
// with.
func TestHolderPulseCurrentStallIsLongest(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setScope(t, h.child)
	for tick := int64(1); tick <= 13; tick++ {
		// The child uses a CPU-second from the fourth sample on, which makes progress once, then nothing more.
		cpuTicks := int64(0)
		if tick >= 4 {
			cpuTicks = 100
		}
		h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh", cpuTicks: cpuTicks})
		tickHolder(t, h.clock)
		if tick == 4 {
			requireStall(t, "the progress at 4 s", h.pulse(t), 0, 3*time.Second)
		}
	}
	got := h.pulse(t)
	requireStall(t, "nine seconds after the progress", got, 9*time.Second, 3*time.Second)
	if got.StallPointUsec != stallReportPoint.Microseconds() || got.StallPointRuns != stallReportRuns {
		t.Errorf("stall point = %d us over %d runs, want %d us over %d runs", got.StallPointUsec, got.StallPointRuns,
			stallReportPoint.Microseconds(), stallReportRuns)
	}
}

// TestHolderPulseLiveCutsProcessesTo20 checks that the live pulse lists at most MaxPulseProcesses processes, most CPU
// time first, and counts all of them. The scope holds the gate child and 24 workers, worker i using i seconds of CPU.
func TestHolderPulseLiveCutsProcessesTo20(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	const workers = 24
	pids := make([]int, 0, workers+1)
	pids = append(pids, h.child)
	for i := range workers {
		pid := 4001 + i
		h.setProc(t, fakeProc{
			pid: pid, ppid: h.child, name: fmt.Sprintf("worker-%d", i+1), cpuTicks: int64(i+1) * userHZ,
		})
		pids = append(pids, pid)
	}
	h.setScope(t, pids...)
	tickHolder(t, h.clock)

	got := h.pulse(t)
	if got.ProcessCount != workers+1 {
		t.Errorf("ProcessCount = %d, want %d: every process of the scope", got.ProcessCount, workers+1)
	}
	if len(got.Processes) != MaxPulseProcesses {
		t.Fatalf("listed %d processes, want %d", len(got.Processes), MaxPulseProcesses)
	}
	for i, p := range got.Processes {
		if want := fmt.Sprintf("worker-%d", workers-i); p.Name != want {
			t.Errorf("process %d is %q, want %q: the most CPU time first", i, p.Name, want)
		}
	}
	if top := got.Processes[0].CPUUsec; top != (workers * time.Second).Microseconds() {
		t.Errorf("the most CPU process used %d us, want %d", top, (workers * time.Second).Microseconds())
	}
}

// TestHolderPulseNoScopeNoPulse checks that a gate holder with no scope of its own publishes no pulse, though its live
// file is written each tick and the child is launched with a stall point.
func TestHolderPulseNoScopeNoPulse(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	tickHolder(t, h.clock)

	live, found := readLive(t, h.dir)
	if !found {
		t.Fatalf("%s is missing after a tick", LiveFileName)
	}
	if live.Pulse != nil {
		t.Errorf("pulse = %+v, want none for a holder with no scope", *live.Pulse)
	}
}

// TestHolderPulseKilledInStallRecordsIt checks that a gate killed in a stall records that stall in its exit record's
// cost: the current stall at the end, which is longer than the stall that ended before it.
func TestHolderPulseKilledInStallRecordsIt(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := startSleepHolder(ctx, t, true)
	h.setScope(t, h.child)
	for tick := int64(1); tick <= 6; tick++ {
		// The child uses a CPU-second from the second sample on, which makes progress once, then it stalls.
		cpuTicks := int64(0)
		if tick >= 2 {
			cpuTicks = 100
		}
		h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh", cpuTicks: cpuTicks})
		tickHolder(t, h.clock)
	}
	requireStall(t, "four seconds after the progress", h.pulse(t), 4*time.Second, time.Second)

	cancel()
	if err := h.run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	cost := h.run.exit.Cost
	if cost == nil || cost.LongestStallUsec == nil || *cost.LongestStallUsec != (4*time.Second).Microseconds() {
		t.Fatalf("exit cost = %+v, want a longest stall of 4 s", cost)
	}
}

// TestHolderPulseCPUMinuteCountsTheLastMinute checks the CPU over the last minute: it is read from the observation a
// minute back, or from the first observation while the run is younger than a minute.
func TestHolderPulseCPUMinuteCountsTheLastMinute(t *testing.T) {
	t.Parallel()
	var tracker pulseTracker
	start := time.Unix(1_000, 0)
	// The one process uses half a CPU-second each second, so its CPU time at second s is s/2 seconds.
	for sec := range 91 {
		tracker.observe(pulseObservation{
			at:    start.Add(time.Duration(sec) * time.Second),
			procs: []sampledProc{{pid: 1, name: "compile", cpuUsec: int64(sec) * 500_000}},
		})
		if sec == 30 {
			if got := tracker.snapshot().CPUMinuteUsec; got != (15 * time.Second).Microseconds() {
				t.Errorf("CPU minute at 30 s = %d us, want %d: from the first observation", got,
					(15 * time.Second).Microseconds())
			}
		}
	}
	if got := tracker.snapshot().CPUMinuteUsec; got != (30 * time.Second).Microseconds() {
		t.Errorf("CPU minute at 90 s = %d us, want %d: from the observation a minute back", got,
			(30 * time.Second).Microseconds())
	}
}

// TestHolderPulseStatReadsFieldsAfterTheName checks that a stat file whose command name holds spaces and parentheses has
// its fields read after the name's last parenthesis, and that a file with no name is refused.
func TestHolderPulseStatReadsFieldsAfterTheName(t *testing.T) {
	t.Parallel()
	stat, err := parsePidStat("321 (my (odd) name) S 7 0 0 0 0 0 0 0 0 0 250 50 0 0 0 0 1 0 900\n")
	want := pidStat{name: "my (odd) name", ppid: 7, cpuTicks: 300, startTicks: 900}
	if err != nil || stat != want {
		t.Errorf("parsePidStat = %+v, %v; want %+v", stat, err, want)
	}
	if _, err := parsePidStat("321 nameless S 7"); err == nil {
		t.Error("parsePidStat of a file with no command name = nil error, want one")
	}
}

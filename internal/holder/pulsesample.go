package holder

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// procRoot is the procfs a holder reads a gate's processes from, unless a test sets another root.
const procRoot = "/proc"

// userHZ is the number of clock ticks a second in the times of /proc/<pid>/stat, USER_HZ, which Linux reports as 100 on
// every architecture.
const userHZ = 100

// usecPerTick is the number of microseconds in one clock tick of those times.
const usecPerTick = usecPerSecond / userHZ

// usecPerSecond is the number of microseconds in one second.
const usecPerSecond = 1_000_000

// The fields of /proc/<pid>/stat after its command name, counted from zero at the state, which is field 3 of the file.
const (
	statPPIDField  = 1
	statUtimeField = 11
	statStimeField = 12
	statStartField = 19
	// statFields is the number of fields a sample reads, through the start time.
	statFields = statStartField + 1
)

// The progress thresholds of a run, measured from its last progress: the CPU time its processes must use, in
// microseconds, which is a full CPU-second, and the bytes its byte total must rise by, which is a MiB.
const (
	pulseCPUStepUsec = usecPerSecond
	pulseIOStepBytes = bytesPerMiB
)

// pulseWindow is the span the CPU and byte totals a pulse gives for the last minute are read over.
const pulseWindow = time.Minute

// pulseSampler reads a gate's processes for its pulse. The processes are the pids in the scope's cgroup.procs, except
// the holder's own pid and every process whose parent is the holder other than the gate child: what the holder started to
// measure, such as the GPU sampler's nvidia-smi, is left out. It keeps the running byte total of those processes across
// its samples, so it is used by pointer.
type pulseSampler struct {
	// procfs is the root the processes' stat and io files and the uptime are read from.
	procfs string
	// scope is the scope's cgroup directory, which names the pids and holds memory.current.
	scope string
	// self is the holder's pid.
	self int
	// child is the gate child's pid.
	child int
	// io is the running byte total of the processes, which keeps what each sample saw.
	io      ioTally
	tree    bool
	root    *int64
	devices deviceCounters
}

// pulseReading is one sample of a gate's scope: the processes it kept, the scope's memory in bytes, and the running
// byte total of those processes with the number of them whose io file could not be read.
type pulseReading struct {
	memoryKnown bool

	procs        []sampledProc
	memory       int64
	ioBytes      int64
	ioUnreadable int
}

// sampledProc is one process a sample kept: its pid and name, its age and its CPU time, in microseconds.
type sampledProc struct {
	start   int64
	pid     int
	name    string
	ageUsec int64
	cpuUsec int64
}

// sample takes one sample of the scope and observes it in the child's pulse tracker, at at.
func (s *pulseSampler) sample(child *Child, at time.Time) error {
	reading, err := s.read()
	if err != nil {
		return err
	}
	obs := pulseObservation{
		procs: reading.procs, memory: reading.memory,
		hasIO: true, ioBytes: reading.ioBytes, ioUnreadable: int64(reading.ioUnreadable),
	}
	if s.tree {
		obs.signal = s.treeSignal(at, reading)
	}
	child.observePulse(at, obs)
	return nil
}

// read reads the scope's pids, the uptime, the stat and io files of each process the sample keeps, and the scope's
// memory. A process whose stat file is gone has ended since the pids were read, so it is left out. The running byte
// total is taken only once every file has been read, so a sample that fails leaves it as it was.
func (s *pulseSampler) read() (pulseReading, error) {
	if s.tree {
		return s.readTree()
	}
	pids, err := scopePids(s.scope)
	if err != nil {
		return pulseReading{}, err
	}
	uptime, err := readUptimeUsec(s.procfs)
	if err != nil {
		return pulseReading{}, err
	}
	memory, ok := readCount(filepath.Join(s.scope, "memory.current"))

	if !ok {
		return pulseReading{}, fmt.Errorf("holder: memory.current missing or malformed in %s", s.scope)
	}
	procs := make([]sampledProc, 0, len(pids))
	ios := make([]ioProc, 0, len(pids))
	for _, pid := range slices.Sorted(maps.Keys(pids)) {
		if pid == s.self {
			continue
		}
		stat, statErr := readPidStat(s.procfs, pid)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return pulseReading{}, statErr
		}
		if stat.ppid == s.self && pid != s.child {
			continue
		}
		procs = append(procs, sampledProc{
			pid:     pid,
			name:    stat.name,
			ageUsec: max(0, uptime-stat.startTicks*usecPerTick),
			cpuUsec: stat.cpuTicks * usecPerTick,
		})
		ios = append(ios, readIOProc(s.procfs, pid, stat.ppid))
	}
	total, unreadable := s.io.observe(ios)
	return pulseReading{procs: procs, memory: memory, ioBytes: total, ioUnreadable: unreadable}, nil
}

// pidStat is what one process's /proc/<pid>/stat gives a sample: its name, its parent, and its CPU and start times in
// clock ticks.
type pidStat struct {
	name       string
	ppid       int
	cpuTicks   int64
	startTicks int64
}

// readPidStat reads the stat file of process pid under procfs.
func readPidStat(procfs string, pid int) (pidStat, error) {
	path := filepath.Join(procfs, strconv.Itoa(pid), "stat")
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return pidStat{}, fmt.Errorf("holder: read process stat %s: %w", path, err)
	}
	stat, err := parsePidStat(string(data))
	if err != nil {
		return pidStat{}, fmt.Errorf("holder: process stat %s: %w", path, err)
	}
	return stat, nil
}

// parsePidStat parses the text of a /proc/<pid>/stat file. The command name is in parentheses and may hold spaces and
// parentheses of its own, so the fields are those after its last closing parenthesis.
func parsePidStat(data string) (pidStat, error) {
	open := strings.IndexByte(data, '(')
	end := strings.LastIndexByte(data, ')')
	if open < 0 || end < open {
		return pidStat{}, errors.New("no command name in parentheses")
	}
	fields := strings.Fields(data[end+1:])
	if len(fields) < statFields {
		return pidStat{}, fmt.Errorf("%d fields after the command name, want at least %d", len(fields), statFields)
	}
	ppid, err := strconv.Atoi(fields[statPPIDField])
	if err != nil {
		return pidStat{}, fmt.Errorf("parent pid %q: %w", fields[statPPIDField], err)
	}
	utime, err := strconv.ParseInt(fields[statUtimeField], 10, 64)
	if err != nil {
		return pidStat{}, fmt.Errorf("user time %q: %w", fields[statUtimeField], err)
	}
	stime, err := strconv.ParseInt(fields[statStimeField], 10, 64)
	if err != nil {
		return pidStat{}, fmt.Errorf("system time %q: %w", fields[statStimeField], err)
	}
	start, err := strconv.ParseInt(fields[statStartField], 10, 64)
	if err != nil {
		return pidStat{}, fmt.Errorf("start time %q: %w", fields[statStartField], err)
	}
	return pidStat{name: data[open+1 : end], ppid: ppid, cpuTicks: utime + stime, startTicks: start}, nil
}

// readUptimeUsec returns the seconds since boot the uptime file under procfs gives, in microseconds.
func readUptimeUsec(procfs string) (int64, error) {
	path := filepath.Join(procfs, "uptime")
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, fmt.Errorf("holder: read uptime %s: %w", path, err)
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, fmt.Errorf("holder: uptime %s is empty", path)
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, fmt.Errorf("holder: uptime in %s: %w", path, err)
	}
	return int64(math.Round(seconds * usecPerSecond)), nil
}

// pulseObservation is one sample of a gate's scope as the tracker takes it: when it was taken, the processes it kept,
// the child's output so far and the scope's memory. A sample that has a running byte total of the processes sets
// hasIO, ioBytes and ioUnreadable, the total and the number of processes whose I/O could not be read. A waiting
// observation sets waiting, the reason the run's command has not started, and has no processes.
type pulseObservation struct {
	reported bool
	signal   *fleetv1.FleetPulse
	at       time.Time
	procs    []sampledProc
	output   int64
	memory   int64
	hasIO    bool
	// ioBytes is the running byte total of the processes, when hasIO is set.
	ioBytes int64
	// ioUnreadable is the number of processes whose I/O could not be read, when hasIO is set.
	ioUnreadable int64
	// waiting is why the run's command has not started, or empty when it has started or the sample says nothing of it.
	waiting string
}

// pulseBase is the state at a run's last progress: when it was, and the processes, their CPU time, the output and the
// byte total then.
type pulseBase struct {
	at     time.Time
	pids   map[int]int64
	cpu    int64
	output int64
	io     int64
}

// pulseTracker follows a gate's run from its observations: when it made progress, how long its current stall is, the
// longest stall that ended before it, and what its processes used over the last minute. Its zero value is ready for
// the first observation. It is safe for concurrent use.
type pulseTracker struct {
	mu     sync.Mutex
	window executionWindow
	// NVIDIA reports arrive asynchronously; consume each only once.
	nvidia []*fleetv1.FleetDeviceUsage
	// history holds the observations of the last minute, oldest first. Its first is the newest observation at or before
	// the minute's start, or the first observation when none is that old, so the minute's CPU and bytes are read from
	// its first and its last.
	history []pulseObservation
	// base is the state at the run's last progress.
	base pulseBase
	// longestEarlierUsec is the longest stall that ended before the current one, in microseconds.
	longestEarlierUsec int64
	// outputAt is when output last came.
	outputAt time.Time
	// waitingFor is the reason the run's command has not started, from the newest observation, and empty once it has.
	waitingFor string
	// waitingSince is when the first waiting observation with waitingFor arrived.
	waitingSince time.Time
}

// observe takes one observation. The first one sets the base. Each later one makes progress when its output has
// risen, its processes are not those of the base, its CPU time has risen by pulseCPUStepUsec since the base, or its
// byte total has risen by pulseIOStepBytes since the base. A waiting observation always makes progress, since a run
// whose command has not started is not stalled. Progress ends the current stall, which becomes an earlier stall, and
// makes the observation the new base. A stall that ends in a waiting observation, or in the first observation after
// one, is not recorded: no stall is counted while the run waits. Each observation then sets what the run waits for.
func (t *pulseTracker) observe(obs pulseObservation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.history) == 0 {
		t.base = baseOf(obs)
	} else {
		t.observeProgress(obs)
		if t.waitingFor != "" && obs.waiting == "" {
			t.history = nil
		}
	}
	t.observeWaiting(obs)
	if obs.signal != nil && obs.signal.Scope != nil && len(t.nvidia) > 0 {
		scope := obs.signal.Scope
		scope.Devices = mergeDeviceSources(scope.Devices, t.nvidia)
		t.nvidia = nil
	}
	t.recordSignal(obs)
	t.history = append(t.history, obs)
	cutoff := obs.at.Add(-pulseWindow)
	for len(t.history) > 1 && !t.history[1].at.After(cutoff) {
		t.history = t.history[1:]
	}
}

// observeProgress sets the output time from obs and, when obs makes progress over the base, ends the current stall. The
// caller holds t.mu, and the history holds at least one observation.
func (t *pulseTracker) observeProgress(obs pulseObservation) {
	newest := t.history[len(t.history)-1]
	if obs.output > newest.output {
		t.outputAt = obs.at
	}
	if obs.waiting == "" && newest.waiting == "" && !t.progressed(obs) {
		return
	}
	// A stall that ends in a waiting observation, or in the first observation after one, is not recorded.
	if newest.waiting == "" && obs.waiting == "" {
		t.longestEarlierUsec = max(t.longestEarlierUsec, obs.at.Sub(t.base.at).Microseconds())
	}
	t.base = baseOf(obs)
}

// observeWaiting sets what the run waits for from obs: the reason of a waiting observation, and since when the first
// waiting observation with that reason arrived. Any other observation clears it. The caller holds t.mu.
func (t *pulseTracker) observeWaiting(obs pulseObservation) {
	switch {
	case obs.waiting == "":
		t.waitingFor, t.waitingSince = "", time.Time{}
	case obs.waiting != t.waitingFor:
		t.waitingFor, t.waitingSince = obs.waiting, obs.at
	}
}

// progressed reports whether obs makes progress over the base. The caller holds t.mu.
func (t *pulseTracker) progressed(obs pulseObservation) bool {
	base := t.base
	if obs.output > base.output {
		return true
	}
	if !samePids(obs.procs, base.pids) {
		return true
	}
	if sumCPU(obs.procs)-base.cpu >= pulseCPUStepUsec {
		return true
	}
	return obs.hasIO && obs.ioBytes-base.io >= pulseIOStepBytes
}

// longestStall returns the longest stall the run has had: the current one, from its last progress to its newest
// observation, or the longest that ended before it, whichever is longer. It returns false before any observation.
func (t *pulseTracker) longestStall() (int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.history) == 0 {
		return 0, false
	}
	current := t.history[len(t.history)-1].at.Sub(t.base.at).Microseconds()
	return max(current, t.longestEarlierUsec), true
}

// snapshot returns the pulse the tracker's newest observation shows: the current stall and the longest earlier one,
// what the run waits for and since when, the CPU and byte total over the last minute, the unreadable count of the
// newest observation, the output, the memory, and the processes, most CPU time first and at most MaxPulseProcesses. It
// returns the zero Pulse before any observation.
func (t *pulseTracker) snapshot() Pulse {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.history) == 0 {
		return Pulse{}
	}
	newest, minuteBase := t.history[len(t.history)-1], t.history[0]
	pulse := Pulse{
		Signal:                  newest.signal,
		StallUsec:               newest.at.Sub(t.base.at).Microseconds(),
		LongestEarlierStallUsec: t.longestEarlierUsec,
		SampledAt:               newest.at,
		WaitingFor:              t.waitingFor,
		WaitingSince:            t.waitingSince,
		CPUMinuteUsec:           cpuSince(minuteBase.procs, newest.procs),
		IOUnreadable:            int(newest.ioUnreadable),
		MemoryBytes:             newest.memory,
		OutputBytes:             newest.output,
		OutputAt:                t.outputAt,
		ProcessCount:            len(newest.procs),
		Processes:               topProcesses(newest.procs),
	}
	if newest.hasIO && minuteBase.hasIO && newest.ioBytes >= minuteBase.ioBytes {
		pulse.IOMinuteBytes = newest.ioBytes - minuteBase.ioBytes
	}
	return pulse
}

// observePulse observes obs, taken at at, in the child's pulse tracker, with the child's stdout and stderr bytes so
// far, since output is counted from the child's streams whoever took the sample. The child must have a tracker, which
// startPulse gives a gate child whose holder has a scope, and which a reported sample gives when it is first read.
func (c *Child) observePulse(at time.Time, obs pulseObservation) {
	_, stdoutBytes := c.proc.StdoutTailCounted()
	_, stderrBytes := c.proc.StderrCounted()
	obs.at = at
	obs.output = stdoutBytes + stderrBytes
	if obs.signal != nil {
		if obs.reported {
			obs.output = 0
		}
		if obs.signal.Progress == nil {
			obs.signal.Progress = new(fleetv1.FleetProgress)
		}
		if n := obs.signal.Progress.OutputBytes; n != nil {
			obs.output = *n
		} else if !obs.reported {
			obs.signal.Progress.OutputBytes = &obs.output
		}
	}
	c.pulse.observe(obs)
}

// baseOf returns the base an observation makes.
func baseOf(obs pulseObservation) pulseBase {
	pids := make(map[int]int64, len(obs.procs))
	for _, p := range obs.procs {
		pids[p.pid] = p.start
	}
	return pulseBase{at: obs.at, pids: pids, cpu: sumCPU(obs.procs), output: obs.output, io: obs.ioBytes}
}

// samePids reports whether procs are exactly the processes pids holds.
func samePids(procs []sampledProc, pids map[int]int64) bool {
	if len(procs) != len(pids) {
		return false
	}
	for _, p := range procs {
		if start, found := pids[p.pid]; !found || start != p.start {
			return false
		}
	}
	return true
}

// sumCPU returns the CPU time of procs, in microseconds.
func sumCPU(procs []sampledProc) int64 {
	var total int64
	for _, p := range procs {
		total += p.cpuUsec
	}
	return total
}

// cpuSince returns the CPU time, in microseconds, that the processes of now used since the observation base was taken:
// each process's CPU time less its time in base, or all of it for a process base does not hold.
func cpuSince(base, now []sampledProc) int64 {
	before := make(map[int]sampledProc, len(base))
	for _, process := range base {
		before[process.pid] = process
	}
	var used int64
	for _, process := range now {
		prior, ok := before[process.pid]
		prev := prior.cpuUsec
		if !ok || process.start != prior.start || process.cpuUsec < prev {
			prev = 0
		}
		used += process.cpuUsec - prev
	}
	return used
}

// topProcesses returns procs as the pulse lists them: most CPU time first, at most MaxPulseProcesses of them.
func topProcesses(procs []sampledProc) []PulseProcess {
	ranked := slices.Clone(procs)
	slices.SortStableFunc(ranked, func(a, b sampledProc) int { return cmp.Compare(b.cpuUsec, a.cpuUsec) })
	ranked = ranked[:min(len(ranked), MaxPulseProcesses)]
	out := make([]PulseProcess, 0, len(ranked))
	for _, p := range ranked {
		out = append(out, PulseProcess{Name: p.name, AgeUsec: p.ageUsec, CPUUsec: p.cpuUsec})
	}
	return out
}

// Walk children of every thread (including nested cgroups), never the host's PID list.
// Parent and birth checks keep replacements out even if a task exits between file reads.
func (s *pulseSampler) readTree() (pulseReading, error) {
	uptime, err := readUptimeUsec(s.procfs)
	if err != nil {
		return pulseReading{}, err
	}
	reading := pulseReading{memoryKnown: true}
	var ios []ioProc
	seen := map[int]bool{}
	var visit func(int, int)
	visit = func(pid, parent int) {
		if seen[pid] || pid == s.self {
			return
		}
		stat, e := readPidStat(s.procfs, pid)
		if e != nil || parent != 0 && stat.ppid != parent {
			return
		}
		if pid == s.child && !s.matchesRoot(stat) {
			return
		}
		seen[pid] = true
		dir := filepath.Join(s.procfs, strconv.Itoa(pid))
		io := readIOProc(s.procfs, pid, stat.ppid)
		io.start = stat.startTicks
		rss, known := residentBytes(dir)
		children := childPids(dir)
		if !sameBirth(s.procfs, pid, stat.startTicks) {
			return
		}
		reading.memoryKnown = reading.memoryKnown && known
		reading.memory += rss
		ios = append(ios, io)
		reading.procs = append(
			reading.procs,
			sampledProc{
				pid:     pid,
				start:   stat.startTicks,
				name:    stat.name,
				ageUsec: max(0, uptime-stat.startTicks*usecPerTick),
				cpuUsec: stat.cpuTicks * usecPerTick,
			},
		)
		for _, child := range children {
			visit(child, pid)
		}
	}
	visit(s.child, 0)
	if len(reading.procs) == 0 {
		return pulseReading{}, errors.New("holder: execution root unavailable")
	}
	reading.ioBytes, reading.ioUnreadable = s.io.observe(ios)
	return reading, nil
}

func sameBirth(root string, pid int, birth int64) bool {
	st, err := readPidStat(root, pid)
	return err == nil && st.startTicks == birth
}

func childPids(dir string) []int {
	tasks, listErr := os.ReadDir(filepath.Join(dir, "task"))
	if listErr != nil {
		return nil
	}
	var children []int
	for _, task := range tasks {
		b, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "task", task.Name(), "children")))
		if err != nil {
			continue
		}
		for _, id := range strings.Fields(string(b)) {
			if pid, e := strconv.Atoi(id); e == nil && pid > 0 {
				children = append(children, pid)
			}
		}
	}
	return children
}

// PSS apportions shared pages, rather than charging each process the entire mapping.
func residentBytes(dir string) (int64, bool) {
	b, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "smaps_rollup")))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "Pss:") {
			return memoryBytes(strings.TrimPrefix(line, "Pss:"))
		}
	}
	return 0, false
}

func (s *pulseSampler) treeSignal(at time.Time, reading pulseReading) *fleetv1.FleetPulse {
	scope := &fleetv1.FleetSample{Source: runinfo.Direct, Observed: timestamppb.New(at)}
	progress := &fleetv1.FleetProgress{
		CpuUsec:      proto.Int64(sumCPU(reading.procs)),
		IoUnreadable: proto.Int64(int64(reading.ioUnreadable)),
	}
	if reading.memoryKnown {
		progress.MemoryBytes = &reading.memory
	} else {
		scope.Missing = map[string]string{"memory_bytes": "process PSS unavailable"}
	}
	if reading.ioUnreadable == 0 {
		progress.IoBytes = &reading.ioBytes
	}
	if s.scope != "" {
		scope.Cpu = scopePressure(s.scope, "cpu")
		scope.Memory = scopePressure(s.scope, "memory")
		scope.Io = scopePressure(s.scope, "io")
		if held, ok := readHeldUsec(filepath.Join(s.scope, "cpu.pressure")); ok {
			progress.HeldUsec = &held
		}
	}
	s.devices.observe(scope, s.procfs, reading.procs, at)
	return &fleetv1.FleetPulse{Scope: scope, Progress: progress}
}

func scopePressure(dir, resource string) *fleetv1.FleetPressure {
	b, err := os.ReadFile(filepath.Clean(filepath.Join(dir, resource+".pressure")))
	if err != nil {
		return nil
	}
	var pressure *fleetv1.FleetPressure
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "full ") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(field, "avg60="); ok {
				n, e := strconv.ParseFloat(v, 64)
				if e == nil && n >= 0 && n <= 100 {
					pressure = &fleetv1.FleetPressure{FullAvg60: &n}
				}
			}
		}
	}
	return pressure
}

// executionWindow is the retained reduction of observations, independent of minute history eviction.
type executionWindow struct {
	readings *fleetv1.FleetReadings
	devices  map[string]*fleetv1.FleetDeviceUsage
}

func peak[T int64 | float64](dst **T, value *T) {
	if value != nil && (*dst == nil || **dst < *value) {
		v := *value
		*dst = &v
	}
}

func pressureMax(dst **fleetv1.FleetPressure, progress *fleetv1.FleetPressure) {
	if progress == nil {
		return
	}
	if *dst == nil {
		*dst = new(fleetv1.FleetPressure)
	}
	peak(&(*dst).FullAvg60, progress.FullAvg60)
	peak(&(*dst).SomeAvg60, progress.SomeAvg60)
	peak(&(*dst).FullAvg10, progress.FullAvg10)
	peak(&(*dst).SomeAvg10, progress.SomeAvg10)
}

func (t *pulseTracker) recordSignal(obs pulseObservation) {
	if obs.signal == nil || obs.waiting != "" {
		return
	}
	progress := obs.signal.Progress
	if progress == nil {
		progress = new(fleetv1.FleetProgress)
		obs.signal.Progress = progress
	}
	stall := obs.at.Sub(t.base.at).Microseconds()
	if progress.StallUsec == nil {
		progress.StallUsec = &stall
	}
	if progress.LongestStallUsec == nil {
		progress.LongestStallUsec = proto.Int64(max(stall, t.longestEarlierUsec))
	}
	if progress.LastProgress == nil {
		progress.LastProgress = timestamppb.New(t.base.at)
	}
	t.window.add(obs.signal)
}

func (w *executionWindow) add(signal *fleetv1.FleetPulse) {
	if w.readings == nil {
		w.readings = &fleetv1.FleetReadings{
			Actual:   new(fleetv1.FleetDimensions),
			Scope:    new(fleetv1.FleetSample),
			Progress: new(fleetv1.FleetProgress),
		}
		w.devices = make(map[string]*fleetv1.FleetDeviceUsage)
	}
	readings := w.readings
	if p := signal.Progress; p != nil {
		peak(&readings.Actual.RamBytes, p.MemoryBytes)
		peak(&readings.CpuUsec, p.CpuUsec)
		peak(&readings.WallUsec, p.WallUsec)
		longest := readings.Progress.LongestStallUsec
		proto.Merge(readings.Progress, p)
		peak(&readings.Progress.LongestStallUsec, longest)
	}
	for _, dump := range signal.Dumps {
		if !slices.ContainsFunc(
			readings.Dumps,
			func(prior *fleetv1.FleetEvidence) bool { return proto.Equal(prior, dump) },
		) {
			readings.Dumps = append(readings.Dumps, proto.CloneOf(dump))
		}
	}
	scope := signal.Scope
	if scope == nil {
		return
	}
	readings.Scope.Source = scope.Source
	readings.Scope.Observed, readings.Scope.Received = scope.Observed, scope.Received
	readings.Scope.BootId, readings.Scope.Machine = scope.BootId, scope.Machine
	if scope.Source == runinfo.Direct && signal.Progress != nil {
		peak(&readings.SampledTreePssBytes, signal.GetProgress().MemoryBytes)
	}
	mergeGaps(readings.Scope, scope)
	pressureMax(&readings.Scope.Cpu, scope.Cpu)
	pressureMax(&readings.Scope.Memory, scope.Memory)
	pressureMax(&readings.Scope.Io, scope.Io)
	w.addDevices(scope.Devices)
}

func mergeGaps(dest, scope *fleetv1.FleetSample) {
	if len(scope.Missing) > 0 {
		if dest.Missing == nil {
			dest.Missing = make(map[string]string)
		}
		maps.Copy(dest.Missing, scope.Missing)
	}
	for _, metric := range scope.Reset_ {
		if !slices.Contains(dest.Reset_, metric) {
			dest.Reset_ = append(dest.Reset_, metric)
		}
	}
}

func (w *executionWindow) addDevices(devices []*fleetv1.FleetDeviceUsage) {
	readings := w.readings
	var total *int64
	heaps := map[string]bool{}
	for _, device := range devices {
		key := device.DeviceId + "\x00" + device.HeapId
		if heaps[key] {
			continue
		}
		heaps[key] = true
		prior := w.devices[key]
		if prior == nil {
			prior = &fleetv1.FleetDeviceUsage{
				DeviceId:  device.DeviceId,
				HeapId:    device.HeapId,
				SharedRam: device.SharedRam,
			}
			w.devices[key] = prior
			readings.Devices = append(readings.Devices, prior)
		}
		peak(&prior.VramBytes, device.VramBytes)
		peak(&prior.Utilization, device.Utilization)
		if device.GpuUsec != nil {
			prior.GpuUsec = proto.Int64(prior.GetGpuUsec() + *device.GpuUsec)
		}
		if device.VramBytes != nil && !device.GetSharedRam() {
			if total == nil {
				total = new(int64)
			}
			*total += *device.VramBytes
		}
	}
	peak(&readings.Actual.VramBytes, total)
}

// finish includes short-lived waited descendants, even between ticks. A sampled
// tree peak or CPU lower bound can exceed wait4's largest individual RSS or CPU
// when the root was stopped before it could reap its descendants.
func (w *executionWindow) finish(start, end time.Time, state *os.ProcessState) *fleetv1.FleetReadings {
	if w.readings == nil {
		w.add(&fleetv1.FleetPulse{})
	}
	readings := w.readings
	if !start.IsZero() && !end.Before(start) {
		readings.ExecutionStart = timestamppb.New(start)
		readings.ExecutionEnd = timestamppb.New(end)
		readings.WallUsec = proto.Int64(end.Sub(start).Microseconds())
	}
	if state != nil {
		peak(&readings.CpuUsec, proto.Int64((state.UserTime() + state.SystemTime()).Microseconds()))
		if usage, ok := state.SysUsage().(*syscall.Rusage); ok && usage.Maxrss > 0 {
			readings.WaitMaxRssBytes = proto.Int64(usage.Maxrss * bytesPerKiB)
			peak(&readings.Actual.RamBytes, readings.WaitMaxRssBytes)
		}
	}
	readings.Progress.CpuUsec, readings.Progress.WallUsec = readings.CpuUsec, readings.WallUsec
	for _, device := range readings.Devices {
		if device.GpuUsec != nil && readings.GetWallUsec() > 0 {
			device.Utilization = proto.Float64(min(1, float64(*device.GpuUsec)/float64(*readings.WallUsec)))
		}
	}
	runinfo.Derive(readings)
	return readings
}

// complete merges the destination's final counters, not a further interval.
func (w *executionWindow) complete(final *fleetv1.FleetReadings) {
	w.add(&fleetv1.FleetPulse{Progress: final.Progress, Dumps: final.Dumps})
	readings := w.readings
	if final.Scope != nil {
		pressureMax(&final.Scope.Cpu, readings.Scope.Cpu)
		pressureMax(&final.Scope.Memory, readings.Scope.Memory)
		pressureMax(&final.Scope.Io, readings.Scope.Io)
		mergeGaps(final.Scope, readings.Scope)
		readings.Scope = final.Scope
	}
	if a := final.Actual; a != nil {
		peak(&readings.Actual.RamBytes, a.RamBytes)
		peak(&readings.Actual.VramBytes, a.VramBytes)
		readings.Actual.GpuCount = a.GpuCount
		readings.Actual.CpuCores = a.CpuCores
	}
	peak(&readings.CpuUsec, final.CpuUsec)
	peak(&readings.WallUsec, final.WallUsec)
	readings.WaitMaxRssBytes = final.WaitMaxRssBytes
	peak(&readings.SampledTreePssBytes, final.SampledTreePssBytes)
	readings.ScopeBlockIo, readings.ScopeMemoryPeakBytes = final.ScopeBlockIo, final.ScopeMemoryPeakBytes
	readings.Machine, readings.DestinationMax = final.Machine, final.DestinationMax
	readings.ExecutionStart, readings.ExecutionEnd = final.ExecutionStart, final.ExecutionEnd
	readings.DeviceIds, readings.GpuUtilization = final.DeviceIds, final.GpuUtilization
	if len(final.Devices) > 0 {
		readings.Devices = final.Devices
	}
}

func (s *pulseSampler) matchesRoot(stat pidStat) bool {
	if s.root == nil {
		s.root = &stat.startTicks
	}
	return *s.root == stat.startTicks && (s.self == 0 || stat.ppid == s.self)
}

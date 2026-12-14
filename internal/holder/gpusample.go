package holder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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

// A DRM client may be visible through many descriptors and inherited by
// several processes. Deduplicate within a tick, but difference only a client
// that retained its device, owner generation and engine across both ticks.
type drmClient struct {
	device, driver, id string
	pid                int
	birth              int64
}

type deviceCounters struct {
	root     string // optional fdinfo mount; process identities still come from procfs
	at       time.Time
	previous map[drmClient]map[string]int64
}

const bytesPerKiB = 1024

func memoryBytes(text string) (int64, bool) {
	const valueAndUnit = 2
	fields := strings.Fields(text)
	if len(fields) < 1 || len(fields) > valueAndUnit {
		return 0, false
	}
	multiplier := int64(1)
	if len(fields) == valueAndUnit {
		switch fields[1] {
		case "kB", "KiB":
			multiplier = bytesPerKiB
		case "MiB":
			multiplier = bytesPerMiB
		case "bytes", "B":
		default:
			return 0, false
		}
	}
	n, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/multiplier {
		return 0, false
	}
	return n * multiplier, true
}

type drmReading struct {
	client  drmClient
	engines map[string]int64
	memory  map[string]int64
}

func parseDRM(data []byte, p sampledProc) drmReading {
	reading := drmReading{
		client:  drmClient{pid: p.pid, birth: p.start},
		engines: map[string]int64{},
		memory:  map[string]int64{},
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "drm-pdev":
			reading.client.device = value
		case "drm-driver":
			reading.client.driver = value
		case "drm-client-id":
			reading.client.id = value
		default:
			reading.counter(key, value)
		}
	}
	return reading
}

func (d *deviceCounters) clients(procfs string, procs []sampledProc) []drmReading {
	root := d.root
	if root == "" {
		root = procfs
	}
	var out []drmReading
	for _, process := range procs {
		dir := filepath.Join(root, strconv.Itoa(process.pid), "fdinfo")
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var clients []drmReading
		for _, file := range files {
			b, e := os.ReadFile(filepath.Clean(filepath.Join(dir, file.Name())))
			if e != nil || !bytes.Contains(b, []byte("drm-client-id:")) {
				continue
			}
			r := parseDRM(b, process)
			if r.client.device != "" && r.client.id != "" {
				clients = append(clients, r)
			}
		}
		if sameBirth(procfs, process.pid, process.start) {
			out = append(out, clients...)
		}
	}
	return out
}

func (d *deviceCounters) observe(scope *fleetv1.FleetSample, procfs string, procs []sampledProc, at time.Time) {
	interval := at.Sub(d.at).Nanoseconds()
	current := map[drmClient]map[string]int64{}
	seen := map[[2]string]bool{}
	busy := map[string]int64{}
	devices := map[string]*fleetv1.FleetDeviceUsage{}
	for _, reading := range d.clients(procfs, procs) {
		client := reading.client
		id := client.device
		key := [2]string{id, client.id}
		if seen[key] {
			continue
		}
		seen[key] = true
		current[client] = reading.engines
		if devices[id] == nil {
			devices[id] = &fleetv1.FleetDeviceUsage{DeviceId: id}
		}
		usage := devices[id]
		reading.addMemory(usage)
		for engine, elapsed := range reading.engines {
			previous, ok := d.previous[client][engine]
			if !ok || interval <= 0 {
				continue
			}
			if elapsed < previous {
				scope.Reset_ = append(scope.Reset_, "devices."+id+"."+engine)
				continue
			}
			busy[id] += min(elapsed-previous, interval)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(devices)) {
		usage := devices[id]
		if elapsed, ok := busy[id]; ok {
			elapsed = min(elapsed, interval)
			usage.GpuUsec = proto.Int64(elapsed / 1000)
			usage.Utilization = proto.Float64(float64(elapsed) / float64(interval))
		}
		scope.Devices = append(scope.Devices, usage)
	}
	d.previous, d.at = current, at
}

// Run the blocking NVIDIA probe off the live publisher. pmon's numeric
// index is local to this observation: match it to PCI identity each tick.
func (h *holder) watchDevices(ctx context.Context, tracker *pulseTracker) {
	sampler := pulseSampler{tree: true, procfs: h.cfg.procfs, self: os.Getpid(), child: h.child.Pid()}
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.cfg.Clock.After(gpuSampleEvery):
		}
		tree, err := sampler.readTree()
		if err != nil {
			continue
		}
		devices, err := h.nvidiaDevices(ctx, tree.procs)
		if errors.Is(err, exec.ErrNotFound) {
			return
		}
		if err != nil {
			h.cfg.Logger.DebugContext(ctx, "holder: device observation", "err", err)
			continue
		}
		if len(devices) != 0 {
			tracker.mu.Lock()
			tracker.flushDevices()
			tracker.nvidia = devices
			tracker.mu.Unlock()
		}
	}
}

func (h *holder) nvidiaDevices(ctx context.Context, procs []sampledProc) ([]*fleetv1.FleetDeviceUsage, error) {
	const csv = "--format=csv,noheader,nounits"
	ids, err := h.cfg.gpu(ctx, nvidiaSMI, "--query-gpu=index,pci.bus_id", csv)
	if err != nil {
		return nil, err
	}
	index := map[string]string{}
	for _, line := range strings.Split(string(ids), "\n") {
		if i, id, ok := strings.Cut(line, ","); ok {
			index[strings.TrimSpace(i)] = pciDevice(id)
		}
	}
	apps, appErr := h.cfg.gpu(ctx, nvidiaSMI, "--query-compute-apps=pid,gpu_bus_id,used_memory", csv)
	pmon, smErr := h.cfg.gpu(ctx, nvidiaSMI, "pmon", "-s", "um", "-c", "1")
	if appErr != nil && smErr != nil {
		return nil, errors.Join(appErr, smErr)
	}
	owned := map[int]bool{}
	for _, p := range procs {
		owned[p.pid] = sameBirth(h.cfg.procfs, p.pid, p.start)
	}
	if appErr != nil {
		apps = nil
	}
	if smErr != nil {
		pmon = nil
	}
	return nvidiaUsage(index, owned, apps, pmon), nil
}

func nvidiaUsage(index map[string]string, owned map[int]bool, apps, pmon []byte) []*fleetv1.FleetDeviceUsage {
	byID := map[string]*fleetv1.FleetDeviceUsage{}
	device := func(id string) *fleetv1.FleetDeviceUsage {
		if byID[id] == nil {
			byID[id] = &fleetv1.FleetDeviceUsage{DeviceId: id, HeapId: "local", SharedRam: proto.Bool(false)}
		}
		return byID[id]
	}
	addComputeMemory(apps, owned, device)
	for _, line := range strings.Split(string(pmon), "\n") {
		cols := strings.Fields(line)
		if len(cols) <= pmonSMColumn {
			continue
		}
		pid, e := strconv.Atoi(cols[pmonPidColumn])
		id := index[cols[0]]
		n, err := strconv.Atoi(cols[pmonSMColumn])
		if e == nil && owned[pid] && id != "" && err == nil && n >= 0 && n <= 100 {
			d := device(id)
			d.GpuUsec = proto.Int64(min(usecPerSecond, d.GetGpuUsec()+int64(n)*usecPerSecond/100))
			d.Utilization = proto.Float64(float64(*d.GpuUsec) / usecPerSecond)
		}
	}
	devices := make([]*fleetv1.FleetDeviceUsage, 0, len(byID))
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		devices = append(devices, byID[id])
	}
	return devices
}

func pciDevice(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if len(id) == len("00000000:00:00.0") {
		id = strings.TrimPrefix(id, "0000")
	}
	return id
}

func (r *drmReading) counter(key, value string) {
	if name, ok := strings.CutPrefix(key, "drm-engine-"); ok && strings.HasSuffix(value, " ns") {
		n, err := strconv.ParseInt(strings.TrimSuffix(value, " ns"), 10, 64)
		if err == nil && n >= 0 {
			r.engines[name] = n
		}
	}
	for _, prefix := range []string{"drm-memory-", "drm-resident-"} {
		if heap, ok := strings.CutPrefix(key, prefix); ok {
			if n, valid := memoryBytes(value); valid {
				r.memory[heap] = n
			}
		}
	}
}

func (r *drmReading) addMemory(usage *fleetv1.FleetDeviceUsage) {
	for heap, n := range r.memory {
		switch {
		case strings.HasPrefix(heap, "vram"), strings.HasPrefix(heap, "local"), strings.HasPrefix(heap, "lmem"):
			usage.VramBytes = proto.Int64(usage.GetVramBytes() + n)
			usage.HeapId = "local"
			usage.SharedRam = proto.Bool(false)
		case heap == "system" || heap == "gtt" || heap == "shared":
			if usage.VramBytes == nil {
				usage.HeapId = "system"
				usage.SharedRam = proto.Bool(true)
			}
		}
	}
}

func addComputeMemory(apps []byte, owned map[int]bool, device func(string) *fleetv1.FleetDeviceUsage) {
	const columns = 3
	for _, line := range strings.Split(string(apps), "\n") {
		cols := strings.Split(line, ",")
		if len(cols) != columns {
			continue
		}
		pid, e := strconv.Atoi(strings.TrimSpace(cols[0]))
		id := pciDevice(cols[1])
		n, ok := memoryBytes(strings.TrimSpace(cols[2]) + " MiB")
		if e == nil && owned[pid] && id != "" && ok {
			d := device(id)
			d.VramBytes = proto.Int64(d.GetVramBytes() + n)
		}
	}
}

// Different APIs can report the same client's work. Prefer DRM's measured
// interval and use the process monitor only for missing device dimensions.
func mergeDeviceSources(drm, nvidia []*fleetv1.FleetDeviceUsage) []*fleetv1.FleetDeviceUsage {
	for _, gpu := range nvidia {
		i := slices.IndexFunc(drm, func(d *fleetv1.FleetDeviceUsage) bool { return d.DeviceId == gpu.DeviceId })
		if i < 0 {
			drm = append(drm, gpu)
			continue
		}
		usage := drm[i]
		if usage.GpuUsec == nil {
			usage.GpuUsec, usage.Utilization = gpu.GpuUsec, gpu.Utilization
		}
		if usage.VramBytes == nil && !usage.GetSharedRam() {
			usage.VramBytes = gpu.VramBytes
			usage.HeapId = gpu.HeapId
		}
	}
	return drm
}

// flushDevices retains a completed interval when there is no live tick
// to consume it (for instance, the command ended during the probe).
func (t *pulseTracker) flushDevices() {
	if len(t.nvidia) == 0 {
		return
	}
	// A device-only observation cannot replace the last scope's timestamp or missing counters.
	if t.window.readings == nil {
		t.window.add(&fleetv1.FleetPulse{})
	}
	t.window.addDevices(t.nvidia)
	t.nvidia = nil
}

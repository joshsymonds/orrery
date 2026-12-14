package holder

import (
	"bufio"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/engine/proc"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// Both trees rendezvous after a finite CPU workload. The shell remains
// alive to reap its descendant; there is no timing race with a sleep.
func readyTree(t *testing.T) (*proc.Process, int) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	const work = `i=0; while [ "$i" -lt 100000 ]; do i=$((i+1)); done; printf '%s\n' "$$"; read -r line || :`
	p, err := proc.Start(proc.Config{Path: sh, Args: []string{"-c", `"$1" -c "$2"; exit $?`, "tree", sh, work}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Stdout().Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		select {
		case <-p.Done():
		default:
			finishTree(t, p)
		}
	})
	var pid int
	if _, err := fmt.Fscanln(bufio.NewReader(p.Stdout()), &pid); err != nil || pid == p.Pid() {
		t.Fatalf("child rendezvous: %d %v", pid, err)
	}
	return p, pid
}

func finishTree(t *testing.T, p *proc.Process) {
	t.Helper()
	if err := p.Stdin().Close(); err != nil {
		t.Error(err)
	}
	if err := p.Wait(); err != nil {
		t.Errorf("child: %v: %s", err, p.Stderr())
	}
}

func kernelTotals(t *testing.T, pids ...int) (int64, int64) {
	t.Helper()
	var ticks, kib int64
	for _, pid := range pids {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		b, err := os.ReadFile(filepath.Join(dir, "stat"))
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(string(b))
		for _, index := range []int{13, 14} {
			n, err := strconv.ParseInt(fields[index], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			ticks += n
		}
		b, err = os.ReadFile(filepath.Join(dir, "smaps_rollup"))
		if err != nil {
			t.Fatal(err)
		}
		var pss int64
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "Pss:") {
				if _, err := fmt.Sscanf(line, "Pss: %d kB", &pss); err != nil {
					t.Fatal(err)
				}
			}
		}
		kib += pss
	}
	return ticks * 10000, kib * 1024
}

func controlledDRM(t *testing.T, root string, pid int, id string, ns, kib int64, heap string) string {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid), "fdinfo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(
		"drm-pdev: %s\ndrm-driver: test\ndrm-client-id: %d\ndrm-engine-render: %d ns\ndrm-memory-%s: %d KiB\n",
		id,
		pid,
		ns,
		heap,
		kib,
	)
	for _, fd := range []string{"3", "4"} {
		writeScopeFile(t, dir, fd, body)
	}
	return filepath.Join(dir, "3")
}

func independentDRM(t *testing.T, path string) (int64, int64) {
	t.Helper()
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	var ns, kib int64
	if _, err := fmt.Sscanf(
		strings.Join(strings.Split(string(b), "\n")[3:], "\n"),
		"drm-engine-render: %d ns\ndrm-memory-vram: %d KiB",
		&ns,
		&kib,
	); err != nil {
		t.Fatal(err)
	}
	return ns, kib * 1024
}

func TestFleetR3_DestinationTree(t *testing.T) {
	p, child := readyTree(t)
	other, busy := readyTree(t)
	root := t.TempDir()
	at := time.Unix(200, 0)
	s := pulseSampler{
		procfs:  "/proc",
		child:   p.Pid(),
		self:    os.Getpid(),
		tree:    true,
		devices: deviceCounters{root: root},
	}
	c := &Child{proc: p, pulse: &pulseTracker{}}
	const id = "0000:01:00.0"
	path := controlledDRM(t, root, child, id, 5000, 400, "vram")
	before, _ := independentDRM(t, path)
	noise := controlledDRM(t, root, busy, id, 5000, 800000, "vram")
	if err := s.sample(c, at); err != nil {
		t.Fatal(err)
	}
	controlledDRM(t, root, child, id, 250005000, 900, "vram")
	controlledDRM(t, root, busy, id, 990005000, 800000, "vram")
	after, vram := independentDRM(t, path)
	noiseNS, noiseVRAM := independentDRM(t, noise)
	cpu, pss := kernelTotals(t, p.Pid(), child)
	foreign, _ := kernelTotals(t, busy)
	if err := s.sample(c, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	pulse := c.pulse.snapshot()
	d := pulse.Signal.Scope.Devices
	if cpu <= 0 || foreign <= 0 || pulse.ProcessCount != 2 || pulse.Signal.Progress.GetCpuUsec() != cpu || pss <= 0 ||
		pulse.MemoryBytes <= 0 ||
		len(d) != 1 ||
		d[0].DeviceId != id ||
		d[0].GetGpuUsec() != (after-before)/1000 ||
		d[0].GetVramBytes() != vram ||
		d[0].GetUtilization() != 0.25 {
		t.Fatalf("tree vs kernel %d %d: %+v", cpu, pss, pulse)
	}
	finishTree(t, p)
	finishTree(t, other)
	h := holder{cfg: Config{source: runinfo.Direct}, child: c}
	r := h.executionExit(Exit{}).Cost.Execution
	start, end, state := p.Execution()
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok {
		t.Fatal("wait4 rusage missing")
	}
	waitCPU := usage.Utime.Sec*1000000 + usage.Utime.Usec + usage.Stime.Sec*1000000 + usage.Stime.Usec
	waitPeak := usage.Maxrss * 1024
	expectedPeak := max(waitPeak, pulse.MemoryBytes, c.pulse.history[0].memory)
	if r.GetWallUsec() != end.Sub(start).Microseconds() || r.GetCpuUsec() != max(waitCPU, cpu) ||
		r.Actual.GetRamBytes() != expectedPeak ||
		waitPeak <= 0 ||
		r.Actual.GetGpuCount() != 1 ||
		r.Actual.GetVramBytes() != vram {
		t.Fatalf("wait CPU %d peak %d vs %v", waitCPU, waitPeak, r)
	}
	t.Logf(
		"real synchronized PIDs %d/%d kernel CPU=%d recorded=%d us PSS=%d sampled=%d bytes; wait4 CPU=%d recorded=%d peak RSS=%d recorded tree peak=%d bytes, wall=start to wait; excluded unrelated PID %d CPU=%d us",
		p.Pid(),
		child,
		cpu,
		pulse.Signal.Progress.GetCpuUsec(),
		pss,
		pulse.MemoryBytes,
		waitCPU,
		r.GetCpuUsec(),
		waitPeak,
		r.Actual.GetRamBytes(),
		busy,
		foreign,
	)
	t.Logf(
		"controlled PID-keyed DRM fdinfo, NOT live hardware: independent %s delta=%d us VRAM=%d recorded=%v; duplicate descriptors counted once; excluded busy PID %d counters %d ns/%d bytes",
		id,
		(after-before)/1000,
		vram,
		d,
		busy,
		noiseNS,
		noiseVRAM,
	)
}

func TestFleetR3_PulseReplay(t *testing.T) {
	t.Run("holder source isolation", checkHolderSourceIsolation)
	t.Run("self-reported runner", checkSelfReportedRunner)
	t.Run("forwarded holder", checkForwardedHolder)
	t.Run("legacy forwarded stall", checkLegacyForwardedStall)
	t.Run("overlapping device reports", checkDeviceOverlap)
	at := time.Unix(300, 0)
	dir := t.TempDir()
	root := t.TempDir()
	writeFakeProc(t, root, fakeProc{pid: 42, startTicks: 7})
	s := pulseSampler{procfs: root, scope: dir, tree: true}
	read := pulseReading{
		procs:       []sampledProc{{pid: 42, start: 7, name: "work", cpuUsec: 30000}},
		memoryKnown: true,
		memory:      5192,
		ioBytes:     23,
	}
	for _, resource := range []string{"cpu", "memory", "io"} {
		writeScopeFile(t, dir, resource+".pressure", "full avg10=1 avg60=4.25 avg300=0 total=871\n")
	}
	var local, remote pulseTracker
	waiting, err := runinfo.ParseSample([]byte("n=0\nwaiting=copy\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tracker := range []*pulseTracker{&local, &remote} {
		obs := reportedObservation(waiting)
		obs.at = at.Add(-time.Minute)
		tracker.observe(obs)
		if tracker.snapshot().WaitingFor != "copy" || tracker.window.readings != nil {
			t.Fatal("charged waiting")
		}
	}
	for i, ns := range []int64{5000, 300005000, 4, 4, 4, 4} {
		tick := at.Add(time.Duration(i) * liveEvery)
		controlledDRM(t, root, 42, "integrated", ns, 100, "system")
		if i == 1 {
			writeScopeFile(t, dir, "cpu.pressure", "full avg60=2.5 total=982\n")
		}
		if i == 3 {
			read.ioBytes += 1 << 20
		}
		if i == 4 {
			read.procs[0].cpuUsec += 1000000
		}
		signal := s.treeSignal(tick, read)
		signal.Progress.OutputBytes = proto.Int64(12)
		if i == 1 {
			signal.Dumps = []*fleetv1.FleetEvidence{{ArtifactId: "exit-dump"}}
		}
		if i == 2 && (len(signal.Scope.Reset_) != 1 || signal.Scope.Devices[0].Utilization != nil) {
			t.Fatalf("reset: %v", signal)
		}
		encoded, err := protojson.Marshal(signal)
		if err != nil {
			t.Fatal(err)
		}
		wire := fmt.Sprintf(
			"n=%d\nmemory=5192\nproc=42 0 %d work\nio=%d 0\nsignal=%s\n",
			i+1,
			read.procs[0].cpuUsec,
			read.ioBytes,
			encoded,
		)
		sample, err := runinfo.ParseSample([]byte(wire))
		if err != nil {
			t.Fatal(err)
		}
		received := reportedObservation(sample)
		received.at = tick
		received.output = 12
		remote.observe(received)
		local.observe(
			pulseObservation{
				at:      tick,
				signal:  signal,
				procs:   []sampledProc{read.procs[0]},
				memory:  read.memory,
				hasIO:   true,
				ioBytes: read.ioBytes,
				output:  12,
			},
		)
		a, b := local.snapshot(), remote.snapshot()
		if !proto.Equal(a.Signal, b.Signal) || a.StallUsec != b.StallUsec || a.IOMinuteBytes != b.IOMinuteBytes ||
			a.CPUMinuteUsec != b.CPUMinuteUsec ||
			a.SampledAt != tick {
			t.Fatalf("tick %d: local %+v remote %+v", i, a, b)
		}
	}
	last := remote.snapshot()
	r := remote.window.finish(time.Time{}, time.Time{}, nil)
	if last.StallUsec != 1000000 || last.LongestEarlierStallUsec != 3000000 || last.IOMinuteBytes != 1<<20 ||
		last.CPUMinuteUsec != 1000000 ||
		r.Progress.GetHeldUsec() != 982 ||
		r.Scope.Cpu.GetFullAvg60() != 4.25 ||
		r.Scope.Memory.GetFullAvg60() != 4.25 ||
		r.Scope.Io.GetFullAvg60() != 4.25 ||
		r.Actual.VramBytes != nil ||
		r.Actual.GetGpuCount() != 1 ||
		!r.Devices[0].GetSharedRam() ||
		r.Devices[0].GetGpuUsec() != 300000 ||
		len(r.Dumps) != 1 ||
		r.Dumps[0].ArtifactId != "exit-dump" ||
		r.WallUsec != nil {
		t.Fatalf("pulse %+v exit %v", last, r)
	}
	old, err := runinfo.ParseSample([]byte("n=4\nmemory=50\n"))
	if err != nil || reportedObservation(old).signal != nil {
		t.Fatalf("old: %+v %v", old, err)
	}
	read.procs[0].start = 8
	writeFakeProc(t, root, fakeProc{pid: 42, startTicks: 8})
	controlledDRM(t, root, 42, "integrated", 999999, 100, "system")
	if s.treeSignal(at.Add(6*time.Second), read).Scope.Devices[0].Utilization != nil {
		t.Fatal("bridged reused PID")
	}
	if err := os.RemoveAll(filepath.Join(root, "42", "fdinfo")); err != nil {
		t.Fatal(err)
	}
	if len(s.treeSignal(at.Add(7*time.Second), read).Scope.Devices) != 0 {
		t.Fatal("invented device on absent counter")
	}
	sampling := pulseSampling{
		report: pulseReport{path: filepath.Join(dir, "pulse")},
		logger: slog.New(slog.DiscardHandler),
	}
	c := new(Child)
	writeScopeFile(t, dir, "pulse", "n=1\nmemory=bad\n")
	if err := sampling.take(c, at); err != nil || c.pulse != nil {
		t.Fatalf("malformed fallback: %v", err)
	}
	t.Logf(
		"local/remote six 1s samples equal; waiting copy excluded; CPU progress=%d us IO progress=%d bytes output=%d RAM=%d; current stall=%d longest=%d us dump=%v",
		last.CPUMinuteUsec,
		last.IOMinuteBytes,
		last.OutputBytes,
		last.MemoryBytes,
		last.StallUsec,
		last.LongestEarlierStallUsec,
		r.Dumps,
	)
	t.Logf(
		"scope CPU/memory/IO full avg60 maxima=%.2f/%.2f/%.2f%% vs held=%d us; integrated shared %v, dedicated VRAM unknown; reset, PID reuse, absent, malformed and old samples kept unknown",
		r.Scope.Cpu.GetFullAvg60(),
		r.Scope.Memory.GetFullAvg60(),
		r.Scope.Io.GetFullAvg60(),
		r.Progress.GetHeldUsec(),
		r.Devices,
	)
}

func checkLegacyForwardedStall(t *testing.T) {
	dir := t.TempDir()
	lock, err := Lock(filepath.Join(dir, LockName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	})
	tracker := new(pulseTracker)
	h := holder{
		cfg:   Config{Dir: dir, source: runinfo.Forwarded},
		lock:  lock,
		child: &Child{gate: true, pulse: tracker},
	}
	for i, cpu := range []int{0, 0, 0, 2000000, 2000000} {
		sample, err := runinfo.ParseSample([]byte(startedSample(i+1, 512, fmt.Sprintf("42 1 %d build", cpu))))
		if err != nil {
			t.Fatal(err)
		}
		obs := reportedObservation(sample)
		obs.at = time.Unix(int64(100+i), 0)
		tracker.observe(obs)
	}
	writeScopeFile(t, dir, runinfo.FileName, "cpu_usec=2000000\npeak_bytes=512\n")
	cost := h.withGateCost(Exit{}, nil).Cost
	if cost == nil || cost.LongestStallUsec == nil || *cost.LongestStallUsec != 3000000 || cost.Execution != nil {
		t.Fatalf("legacy reported stall at exit: %+v", cost)
	}
	writeScopeFile(t, dir, runinfo.FileName, `execution={"cpuUsec":2000000}`)
	partial := h.withGateCost(Exit{}, nil).Cost
	if partial == nil || partial.Execution.GetProgress().GetLongestStallUsec() != 3000000 {
		t.Fatalf("partial final report lost measured stall: %+v", partial)
	}
	t.Logf("forwarded stall %d us retained with legacy and partial reports", *cost.LongestStallUsec)
}

func checkSelfReportedRunner(t *testing.T) {
	t.Setenv(runinfo.SourceEnv, runinfo.Unplaced)
	mem, _ := fakeCostScope(t)
	end := func(script string) *GateCost {
		t.Helper()
		cfg := costHolderConfig(t, mem, gateTestLimit, "-c", script)
		t.Setenv(runinfo.Env, filepath.Join(cfg.Dir, runinfo.FileName))
		t.Setenv(runinfo.PulseEnv, filepath.Join(cfg.Dir, PulseFileName))
		run := startHolder(t.Context(), t, cfg)
		if err := run.wait(t); err != nil || run.exit.Code != 0 {
			t.Fatalf("manual runner: %+v %v", run.exit, err)
		}
		return run.exit.Cost
	}
	if cost := end("exit 0"); cost == nil || cost.Execution.GetScope().GetSource() != runinfo.Direct {
		t.Fatalf("unplaced local execution: %+v", cost)
	}
	if cost := end(`printf 'machine=box\nexecution={bad' > "$ORRERY_RUN_INFO"`); cost != nil {
		t.Fatalf("interrupted report retained wrapper: %+v", cost)
	}
	const pulse = `printf 'n=1\nmemory=25\n' > "$ORRERY_RUN_PULSE"`
	stall := end(pulse)
	if stall == nil || stall.Execution == nil || stall.Execution.CpuUsec != nil ||
		stall.Execution.Actual.RamBytes != nil || stall.LongestStallUsec == nil {
		t.Fatalf("legacy stall invented a cost: %+v", stall)
	}
	legacy := end(
		pulse + `; printf 'cpu_usec=73\npeak_bytes=25\nheld_usec=5\ngpu_usec=4\npeak_vram_bytes=12\n' > "$ORRERY_RUN_INFO"`,
	)
	if legacy == nil || legacy.Execution != nil || legacy.CPUUsec != 73 || legacy.PeakBytes != 25 ||
		legacy.HeldUsec == nil || *legacy.HeldUsec != 5 || legacy.LongestStallUsec == nil ||
		legacy.GPU == nil || legacy.GPU.GPUUsec != 4 || legacy.GPU.PeakVRAMBytes != 12 {
		t.Fatalf("legacy runner exit: %+v", legacy)
	}
	// A late report resets even a previously populated local tracker. A
	// disappearing file cannot re-enable the local tree or its GPU probe.
	dir := t.TempDir()
	tree := new(pulseTracker)
	tree.window.add(&fleetv1.FleetPulse{Progress: &fleetv1.FleetProgress{CpuUsec: proto.Int64(99000)}})
	h := holder{cfg: Config{Dir: dir, source: runinfo.Unplaced}, child: &Child{pulse: tree}}
	sampling := &pulseSampling{
		scope:  &pulseSampler{tree: true},
		report: pulseReport{path: filepath.Join(dir, PulseFileName)},
	}
	writeScopeFile(t, dir, PulseFileName, "n=1\nwaiting=copy\n")
	if !h.useReports(sampling) || h.child.pulse != nil || sampling.scope != nil {
		t.Fatal("provisional tree survived runner report")
	}
	if err := os.Remove(sampling.report.path); err != nil {
		t.Fatal(err)
	}
	if !h.useReports(sampling) {
		t.Fatal("lost runner provenance after report disappeared")
	}
	t.Logf("manual runner discarded provisional CPU=%d us; legacy exit CPU=%d us RAM=%d, stall-only cost unknown",
		tree.window.readings.GetCpuUsec(), legacy.CPUUsec, legacy.PeakBytes)
}

func checkHolderSourceIsolation(t *testing.T) {
	const script = `test "${ORRERY_RUN_SOURCE+set}" != set &&
		test "$ORRERY_RUN_INFO" = "$1" && test "$ORRERY_RUN_PULSE" = "$2"`
	for _, source := range []string{runinfo.Direct, runinfo.Forwarded} {
		mem, _ := fakeCostScope(t)
		cfg := costHolderConfig(t, mem, gateTestLimit, "-c", script, "sh")
		info, pulse := filepath.Join(cfg.Dir, runinfo.FileName), filepath.Join(cfg.Dir, PulseFileName)
		cfg.Child.Args = append(cfg.Child.Args, info, pulse)
		t.Setenv(runinfo.SourceEnv, source)
		t.Setenv(runinfo.Env, info)
		t.Setenv(runinfo.PulseEnv, pulse)
		nested := costHolderConfig(t, mem, gateTestLimit, "-c", "exit 0")
		if cfg.withDefaults().source != source || nested.withDefaults().source != "" {
			t.Fatalf("%s selection did not stay with the controller's holder", source)
		}
		run := startHolder(t.Context(), t, cfg)
		if err := run.wait(t); err != nil || run.exit.Code != 0 || os.Getenv(runinfo.SourceEnv) != source {
			t.Fatalf("%s: holder and child environment isolation: %+v, %v", source, run.exit, err)
		}
	}
}

func checkForwardedHolder(t *testing.T) {
	t.Setenv(runinfo.SourceEnv, runinfo.Forwarded)
	mem, scope := fakeCostScope(t)
	writeScopeFile(t, scope, "cpu.stat", "usage_usec 99000000\n")
	writeScopeFile(t, scope, "memory.peak", "99000000\n")
	cfg := costHolderConfig(t, mem, gateTestLimit, "-c", "exit 0")
	t.Setenv(runinfo.Env, filepath.Join(cfg.Dir, runinfo.FileName))
	h := holder{cfg: cfg.withDefaults(), child: &Child{gate: true}}
	sampling := h.startPulse()
	if sampling.scope != nil || h.child.pulse != nil || h.startGPU(t.Context()) != nil {
		t.Fatal("wrapper sampler enabled before first destination pulse")
	}
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatal(err)
	}
	if run.exit.Cost != nil || run.exit.CostUnread == "" {
		t.Fatalf("missing report charged forwarding scope: %+v", run.exit)
	}
	cfg = costHolderConfig(
		t,
		mem,
		gateTestLimit,
		"-c",
		`printf '%s\n' 'n=1' 'memory=24' 'signal={"progress":{"memoryBytes":24,"heldUsec":50},"dumps":[{"artifactId":"last"}]}' > "$1"; printf '%s\n' 'execution={"wallUsec":98,"cpuUsec":49,"actual":{"ramBytes":20}}' > "$2"`,
		"sh",
	)
	t.Setenv(runinfo.Env, filepath.Join(cfg.Dir, runinfo.FileName))
	cfg.Child.Args = append(
		cfg.Child.Args,
		filepath.Join(cfg.Dir, PulseFileName),
		filepath.Join(cfg.Dir, runinfo.FileName),
	)
	run = startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatal(err)
	}
	cost := run.exit.Cost
	if cost == nil || cost.CPUUsec != 49 || cost.PeakBytes != 24 || cost.Execution.GetWallUsec() != 98 ||
		cost.Execution.GetProgress().GetHeldUsec() != 50 ||
		len(cost.Execution.Dumps) != 1 ||
		cost.Execution.Progress.OutputBytes != nil {
		t.Fatalf("last sample: %+v", cost)
	}
	t.Logf(
		"wrapper scope 99000000 excluded before first report and at exit, last pulse and partial report retained: %v",
		cost.Execution,
	)
}

func checkDeviceOverlap(t *testing.T) {
	const pci = "0000:01:00.0"
	ids := map[string]string{"0": pci, "1": "0000:02:00.0"}
	usage := nvidiaUsage(
		ids,
		map[int]bool{42: true},
		[]byte("42, 00000000:01:00.0, 4\n99, 00000000:01:00.0, 125\n"),
		[]byte("0 42 C 80\n0 99 C 90\n1 42 C -\n"),
	)
	if len(usage) != 1 || usage[0].GetVramBytes() != 4<<20 || usage[0].GetUtilization() != 0.8 {
		t.Fatalf("per-device NVIDIA process input: %v", usage)
	}
	tracker := pulseTracker{nvidia: usage}
	drm := &fleetv1.FleetDeviceUsage{DeviceId: pci, GpuUsec: proto.Int64(250000), Utilization: proto.Float64(.25)}
	tracker.observe(
		pulseObservation{
			at:     time.Unix(50, 0),
			signal: &fleetv1.FleetPulse{Scope: &fleetv1.FleetSample{Devices: []*fleetv1.FleetDeviceUsage{drm}}},
		},
	)
	tracker.flushDevices()
	readings := tracker.window.finish(time.Unix(49, 0), time.Unix(50, 0), nil)
	if len(readings.Devices) != 1 || readings.GetGpuUtilization() != .25 || readings.Actual.GetVramBytes() != 4<<20 {
		t.Fatalf("double-charged overlap: %v", readings)
	}
	var late pulseTracker
	late.window.add(&fleetv1.FleetPulse{Scope: &fleetv1.FleetSample{
		Source: runinfo.Direct, Missing: map[string]string{"memory_bytes": "process PSS unavailable"},
	}})
	late.nvidia = usage
	late.flushDevices()
	last := late.window.finish(time.Unix(49, 0), time.Unix(50, 0), nil)
	if last.Scope.Source != runinfo.Direct || last.Scope.Missing["memory_bytes"] == "" ||
		last.GetGpuUtilization() != .8 {
		t.Fatalf("late device interval replaced the last scope or lost utilization: %v", last)
	}
	t.Logf(
		"controlled overlapping NVIDIA and DRM process counters: 1 device, DRM utilization %.2f, NVIDIA-only memory %d bytes, PID 99 excluded",
		readings.GetGpuUtilization(),
		readings.Actual.GetVramBytes(),
	)
}

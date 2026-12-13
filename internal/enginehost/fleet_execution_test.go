package enginehost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runinfo"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR3_ExecutionLedger(t *testing.T) {
	t.Run("authenticated window", checkExecutionWindow)
	t.Run("unplaced scoped runner", checkUnplacedRunner)
	ctx := t.Context()
	db, _ := openStore(t)
	end := time.Unix(1800000000, 0)
	l := gateLedger{ledger: db, now: func() time.Time { return end }}
	run := gateRun{Host: gateTestHost(), Dir: t.TempDir(), Ledger: l}
	req := costLedgerRequest(grants.KindStepGate, []string{"harmless"})
	req.Host = "forwarder"
	held := grants.Grant{ID: "first", Placed: grants.Candidate{Runner: "remote", Machine: "worker", Instance: "boot-a"}}
	env := executionEnviron([]string{runinfo.SourceEnv + "=" + runinfo.Direct}, "scope", held.Placed)
	if !slices.Equal(env, []string{runinfo.SourceEnv + "=" + runinfo.Forwarded}) {
		t.Fatalf("source before launch: %v", env)
	}
	plan := gatePlan{dir: t.TempDir(), started: end.Add(-90 * time.Second), tail: 8192}
	noisy := hostexec.Exit{
		Reason: hostexec.ReasonExited,
		Code:   1,
		Cost: &holder.GateCost{
			CPUUsec:   90000000,
			PeakBytes: 80000000,
			GPU:       &holder.GPUUse{GPUUsec: 40000000, PeakVRAMBytes: 999999},
			HeldUsec:  proto.Int64(80000000),
			Execution: &fleetv1.FleetReadings{
				Scope:   &fleetv1.FleetSample{Source: runinfo.Direct},
				CpuUsec: proto.Int64(90000000),
			},
		},
	}
	save := func(report string) store.ProcessRun {
		t.Helper()
		if err := os.WriteFile(filepath.Join(plan.dir, gateRunInfoName), []byte(report), 0600); err != nil {
			t.Fatal(err)
		}
		result := gateExitResult(held, plan, noisy)
		id := l.record(ctx, run, req, result)
		got, _, err := db.ProcessRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, bad := range []string{"", "machine=worker\nrun_usec=3000000\npeak_bytes=123\n", "cpu_usec=123\npeak_bytes=45\nexecution={bad"} {
		got := save(bad)
		if got.Cost != nil || got.GPU != nil || got.HeldUsec != nil || got.Execution != nil || got.WorkUsec != 0 ||
			got.PeakVRAMBytes != nil {
			t.Fatalf("charged transfer on missing/malformed: %+v", got)
		}
	}
	const report = `machine=worker
instance=boot-a
run_usec=90000000
cpu_usec=90000000
peak_bytes=80000000
gpu_usec=40000000
peak_vram_bytes=999999
execution={"attemptId":"untrusted","wallUsec":2000000,"cpuUsec":3000000,"actual":{"ramBytes":8192,"vramBytes":4096},"devices":[{"deviceId":"A","utilization":0.5},{"deviceId":"B","utilization":0.25}],"progress":{"heldUsec":172,"longestStallUsec":830},"scope":{"cpu":{"fullAvg60":7.2}},"dumps":[{"artifactId":"failed-exit"}]}`
	failed := save(report)
	r := failed.Execution
	if r == nil || r.AttemptId != "" || failed.Cost == nil || failed.Cost.CPUUsec != 3000000 ||
		failed.Cost.PeakBytes != 8192 ||
		failed.WorkUsec != 2000000 ||
		r.Actual.GetCpuCores() != 1.5 ||
		r.Actual.GetGpuCount() != 2 ||
		failed.GPU == nil ||
		*failed.GPU != 0.75 ||
		failed.PeakVRAMBytes == nil ||
		*failed.PeakVRAMBytes != 4096 ||
		failed.HeldUsec == nil ||
		*failed.HeldUsec != 172 ||
		r.Scope.Cpu.GetFullAvg60() != 7.2 ||
		failed.LongestStallUsec == nil ||
		*failed.LongestStallUsec != 830 ||
		len(r.Dumps) != 1 ||
		failed.Exit == nil ||
		*failed.Exit != 1 {
		t.Fatalf("failed attempt %+v", failed)
	}
	t.Logf(
		"failed run %d: excluded wrapper/transfer CPU=%d us RAM=%d and 90s elapsed, missing/malformed reports uncharged; recorded destination CPU=%d / wall=%d us = %.2f cores peak RAM=%d VRAM=%d bytes GPUs=%d utilization=%.2f held=%d us vs %.1f%% longest stall=%d dump=%v",
		failed.ID,
		noisy.Cost.CPUUsec,
		noisy.Cost.PeakBytes,
		failed.Cost.CPUUsec,
		failed.WorkUsec,
		r.Actual.GetCpuCores(),
		failed.Cost.PeakBytes,
		*failed.PeakVRAMBytes,
		r.Actual.GetGpuCount(),
		*failed.GPU,
		*failed.HeldUsec,
		r.Scope.Cpu.GetFullAvg60(),
		*failed.LongestStallUsec,
		r.Dumps,
	)
	partial := save(`execution={"cpuUsec":0,"actual":{"gpuCount":1}}`)
	if partial.Execution.CpuUsec == nil || *partial.Execution.CpuUsec != 0 || partial.Execution.WallUsec != nil ||
		partial.Execution.Actual.CpuCores != nil ||
		partial.Cost != nil ||
		partial.HeldUsec != nil ||
		partial.GPU != nil ||
		partial.PeakVRAMBytes != nil {
		t.Fatalf("partial: %+v", partial)
	}
	// Old holder records carry the pulse stall alongside unrelated local
	// scope counters. Only the runner's scalar pair may supply the cost.
	noisy.Cost.Execution = nil
	noisy.Cost.LongestStallUsec = proto.Int64(7000)
	legacy := save("machine=worker\ncpu_usec=4200\npeak_bytes=8192\n")
	if legacy.LongestStallUsec == nil || *legacy.LongestStallUsec != 7000 || legacy.Execution != nil ||
		legacy.Cost == nil || legacy.Cost.CPUUsec != 4200 || legacy.Cost.PeakBytes != 8192 ||
		legacy.HeldUsec != nil || legacy.GPU != nil {
		t.Fatalf("legacy forwarded cost and stall: %+v", legacy)
	}
	unpriced := save("")
	if unpriced.LongestStallUsec == nil || *unpriced.LongestStallUsec != 7000 || unpriced.Cost != nil ||
		unpriced.HeldUsec != nil || unpriced.GPU != nil {
		t.Fatalf("legacy forwarded stall without cost: %+v", unpriced)
	}
	t.Logf("legacy box stall=%d us with and without runner cost, wrapper counters excluded", *legacy.LongestStallUsec)
	// A stop has already lost its holder directory. The exit wire alone
	// carries the last reported sample and dump through the ruling path.
	last := &fleetv1.FleetReadings{
		Scope:    &fleetv1.FleetSample{Source: runinfo.Forwarded},
		Progress: &fleetv1.FleetProgress{LongestStallUsec: proto.Int64(7100)},
		Actual:   &fleetv1.FleetDimensions{RamBytes: proto.Int64(93)},
		Dumps:    []*fleetv1.FleetEvidence{{ArtifactId: "stop-dump"}},
	}
	noisy.Cost.Execution = last
	noisy.Stdout = "dump after quit"
	noisy.Reason = hostexec.ReasonStopped
	costLedgerEndedHolder(t, run.Dir, "stopped", noisy)
	plan.dir = filepath.Join(run.Dir, "holders", "stopped")
	exit, ok := run.Host.ExitRecord(plan.dir)
	if !ok {
		t.Fatal("exit unreadable")
	}
	stop := gateStop{plan: plan, grant: held, record: &exit, ruling: &grants.RunStop{Reason: "stop"}}
	course := gateCourse{run: run, req: req}
	id := course.enterStopped(ctx, stop, ExceptionalStop)
	got, ok, err := db.StoppedRun(ctx, held.ID)
	if err != nil || !ok || got.ID != id || id == failed.ID || !proto.Equal(got.Execution, last) ||
		got.Stdout != noisy.Stdout ||
		got.Cost != nil ||
		got.GPU != nil ||
		got.HeldUsec != nil ||
		got.LongestStallUsec == nil ||
		*got.LongestStallUsec != 7100 {
		t.Fatalf("stopped attempt %+v %v", got, err)
	}
	byGrant, ok, err := db.GrantRun(ctx, held.ID)
	if err != nil || !ok || byGrant.ID != id || !proto.Equal(byGrant.Execution, last) {
		t.Fatalf("grant lookup: %+v %v", byGrant, err)
	}
	data, err := json.Marshal(
		holder.LiveOutput{
			Pulse: &holder.Pulse{Signal: &fleetv1.FleetPulse{Progress: last.Progress, Dumps: last.Dumps}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	live := NewLiveRuns(func(string, string) {})
	liveRegister(
		t,
		live,
		liveRunEntry{
			LiveRun: LiveRun{Grant: held.ID, Dir: plan.dir},
			exec:    liveFakeHost{files: map[string][]byte{filepath.Join(plan.dir, holder.LiveFileName): data}},
		},
	)
	view, ok := live.Live(ctx, held.ID)
	if !ok || view.Pulse == nil || !proto.Equal(view.Pulse.Signal.Progress, last.Progress) ||
		len(view.Pulse.Signal.Dumps) != 1 {
		t.Fatalf("live evidence: %+v", view)
	}
	t.Logf(
		"partial run %d measured zero CPU, wall/cores unknown. Stopped attempt %d grant=%s recorded independently: peak RAM=%d CPU/GPU/VRAM/held unknown; live and exit longest stall=%d us, preserved %q and %v",
		partial.ID,
		got.ID,
		got.Grant,
		got.Execution.Actual.GetRamBytes(),
		*got.LongestStallUsec,
		got.Stdout,
		got.Execution.Dumps,
	)
}

// An unplaced command can run a transport itself. Even an exit carrying a
// complete local tree must not price the machine named by that transport.
func checkUnplacedRunner(t *testing.T) {
	ctx := t.Context()
	db, _ := openStore(t)
	end := time.Unix(1800000000, 0)
	ledger := gateLedger{ledger: db, now: func() time.Time { return end }}
	run := gateRun{Host: gateTestHost(), Scope: "scope"}
	env := executionEnviron(nil, run.Scope, grants.Candidate{})
	if !slices.Equal(env, []string{runinfo.SourceEnv + "=" + runinfo.Unplaced}) {
		t.Fatalf("unplaced launch source: %v", env)
	}
	req := grants.Request{Host: "engine", Kind: grants.KindStepGate, Command: []string{"manual"}}
	plan := gatePlan{dir: t.TempDir(), started: end.Add(-30 * time.Second)}
	tree := &fleetv1.FleetReadings{
		Scope:          &fleetv1.FleetSample{Source: runinfo.Direct},
		CpuUsec:        proto.Int64(50000),
		WallUsec:       proto.Int64(30000000),
		Actual:         &fleetv1.FleetDimensions{RamBytes: proto.Int64(30000000), VramBytes: proto.Int64(512)},
		GpuUtilization: proto.Float64(0.5),
		Progress:       &fleetv1.FleetProgress{HeldUsec: proto.Int64(55), LongestStallUsec: proto.Int64(99)},
	}
	exit := hostexec.Exit{Reason: hostexec.ReasonExited, Cost: &holder.GateCost{Execution: tree}}
	save := func(report string) store.ProcessRun {
		t.Helper()
		if report != "" {
			if err := os.WriteFile(filepath.Join(plan.dir, gateRunInfoName), []byte(report), 0600); err != nil {
				t.Fatal(err)
			}
		}
		id := ledger.record(ctx, run, req, gateExitResult(grants.Grant{ID: "unplaced"}, plan, exit))
		got, _, err := db.ProcessRun(ctx, id)
		if err != nil || id == 0 {
			t.Fatalf("read recorded run %d: %v", id, err)
		}
		return got
	}
	direct := save("")
	if direct.Machine != req.Host || direct.Execution.GetCpuUsec() != 50000 || direct.WorkUsec != 30000000 {
		t.Fatalf("unreported direct tree: %+v", direct)
	}
	const machine = "machine=worker/64\ninstance=boot-a\n"
	legacy := save(machine + "run_usec=22000000\ncpu_usec=900000000\npeak_bytes=4000000000\nheld_usec=87\n")
	if legacy.Machine != "worker/64" || legacy.MachineInstance != "boot-a" || legacy.Execution != nil ||
		legacy.Cost == nil || legacy.Cost.CPUUsec != 900000000 || legacy.Cost.PeakBytes != 4000000000 ||
		legacy.WorkUsec != 22000000 || legacy.HeldUsec == nil || *legacy.HeldUsec != 87 ||
		legacy.GPU != nil || legacy.PeakVRAMBytes != nil || legacy.LongestStallUsec != nil {
		t.Fatalf("manual runner legacy report: %+v", legacy)
	}
	for _, report := range []string{machine, machine + "peak_bytes=7\n", machine + "execution={bad"} {
		got := save(report)
		if got.Execution != nil || got.Cost != nil || got.WorkUsec != 0 || got.HeldUsec != nil ||
			got.GPU != nil || got.PeakVRAMBytes != nil || got.LongestStallUsec != nil {
			t.Fatalf("wrapper leaked on incomplete report %q: %+v", report, got)
		}
	}
	partial := save(machine + `execution={"cpuUsec":777}`)
	if partial.Execution.GetCpuUsec() != 777 || partial.Cost != nil || partial.WorkUsec != 0 ||
		partial.LongestStallUsec != nil || partial.HeldUsec != nil || partial.GPU != nil || partial.PeakVRAMBytes != nil {
		t.Fatalf("manual runner partial execution: %+v", partial)
	}
	t.Logf(
		"unplaced %s: excluded wrapper CPU=%d us RAM=%d; recorded CPU=%d us RAM=%d work=%d us; incomplete reports uncharged",
		legacy.Machine,
		tree.GetCpuUsec(),
		tree.Actual.GetRamBytes(),
		legacy.Cost.CPUUsec,
		legacy.Cost.PeakBytes,
		legacy.WorkUsec,
	)
}

// executionSamples represents the destination sample ledger, not a second
// SSH client. It returns only the window selected for the pinned machine.
type executionSamples struct {
	costLedgerFake
	key      fleet.AttemptKey
	from, to time.Time
}

func (s *executionSamples) DestinationMax(_ context.Context, key fleet.AttemptKey, r *fleetv1.FleetReadings) error {
	if key.AttemptID == "offline" {
		return fleet.ErrSignalsUnavailable
	}
	s.key = key
	s.from = r.ExecutionStart.AsTime()
	s.to = r.ExecutionEnd.AsTime()
	r.DestinationMax = &fleetv1.FleetSample{
		Source:  "ssh",
		Machine: r.Machine,
		Cpu:     &fleetv1.FleetPressure{FullAvg60: proto.Float64(17)},
	}
	return nil
}
func checkExecutionWindow(t *testing.T) {
	storeSamples := new(executionSamples)
	end := time.Unix(500, 0)
	ledger := gateLedger{ledger: storeSamples, now: func() time.Time { return end }}
	machine := &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "A"}
	run := gateRun{Run: store.ProcessRun{Execution: &fleetv1.FleetReadings{Machine: machine, AttemptId: "attempt"}}}
	start := time.Unix(300, 0)
	stop := start.Add(2 * time.Second)
	result := gateResult{
		started: time.Unix(100, 0),
		grant:   "grant",
		placed:  grants.Candidate{Runner: "ssh"},
		execution: &fleetv1.FleetReadings{
			Machine:        machine,
			ExecutionStart: timestamppb.New(start),
			ExecutionEnd:   timestamppb.New(stop),
			Scope:          &fleetv1.FleetSample{Source: runinfo.Forwarded},
			Actual:         &fleetv1.FleetDimensions{RamBytes: proto.Int64(200)},
		},
	}
	ledger.record(t.Context(), run, grants.Request{}, result)
	got := storeSamples.runs[0].Execution
	if !storeSamples.from.Equal(start) || !storeSamples.to.Equal(stop) || storeSamples.key.AttemptID != "attempt" ||
		storeSamples.key.GrantID != "grant" ||
		got.GetDestinationMax().GetCpu().GetFullAvg60() != 17 ||
		got.GetCpuUsec() != 0 ||
		got.CpuUsec != nil {
		t.Fatalf("window: %+v %v", storeSamples, got)
	}
	result.execution.Machine = &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "other"}
	ledger.record(t.Context(), run, grants.Request{}, result)
	if storeSamples.runs[1].Execution != nil {
		t.Fatal("attributed replaced destination")
	}
	result.execution.Machine = machine
	run.Run.Execution.AttemptId = "offline"
	result.execution.DestinationMax = got.DestinationMax
	ledger.record(t.Context(), run, grants.Request{}, result)
	if storeSamples.runs[2].Execution.DestinationMax != nil {
		t.Fatal("borrowed unverified destination peak after unavailable read")
	}
	t.Logf(
		"controlled SSH sample ledger: window %d..%d excludes transfer %d..%d, pressure maximum %.1f%%; mismatched incarnation excluded",
		start.Unix(),
		stop.Unix(),
		result.started.Unix(),
		end.Unix(),
		got.DestinationMax.Cpu.GetFullAvg60(),
	)
}

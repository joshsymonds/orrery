package grants

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR3_SamplingLifetime(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	state := admitState(0, 0)
	stamp := fixedNow().Add(-90 * time.Second)
	state.Sample = &fleetv1.FleetSample{
		Source:    "node",
		Machine:   &fleetv1.FleetMachine{MachineId: testHost, Incarnation: "i-1"},
		BootId:    "A",
		Observed:  timestamppb.New(stamp.Add(-time.Second)),
		Received:  timestamppb.New(stamp),
		BusyCores: proto.Float64(2),
	}
	hosts.set(testHost, state)
	timers := new(retryTimers)
	b, ends := admitBroker(t, s, hosts, timers, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := start(ctx, b, admitRequest(awakePool(t, "pool", 1, "m1"), "job"))
	if c.next(t).Position != 1 {
		t.Fatal("did not wait")
	}
	check := func(phase string, reads, grants, armed int) {
		t.Helper()
		awaitQuiet(b, ends)
		board := b.Board(testHost)
		n := timers.pendingSamples()
		if n != armed || hosts.ownReads() != reads || len(board.Running) != grants || !board.Sample.At.Equal(stamp) {
			t.Fatalf("%s reads=%d armed=%d board=%+v", phase, hosts.ownReads(), n, board)
		}
		t.Logf(
			"%s reads=%d grants=%d wait=%d timers=%d cached age=%s",
			phase,
			reads,
			len(board.Running),
			len(board.Waiting),
			n,
			fixedNow().Sub(board.Sample.At),
		)
	}
	check("waiting", 1, 0, 1)
	hosts.update(func(st *HostState) { st.MemAvailable = admitMemory })
	timers.fireAfter(t, sampleInterval)
	check("settling", 2, 1, 1)
	if c.next(t).Grant == nil {
		t.Fatal("no grant")
	}
	hosts.update(func(st *HostState) { st.Scopes[scopeOf("job")] = admitPeak })
	timers.fireAfter(t, sampleInterval)
	check("settled", 3, 1, 1)
	timers.fireAfter(t, sampleInterval)
	check("active after settlement", 4, 1, 1)
	shown := b.FleetBoard().Machines[0].Sample
	if shown.GetBusyCores() != 2 || shown.GetMachine().GetIncarnation() != "i-1" {
		t.Fatal(shown)
	}
	shown.BusyCores = nil
	if b.Status().Hosts[0].State.Sample.GetBusyCores() != 2 {
		t.Fatal("mutable board alias")
	}
	if err := b.Hold(t.Context(), testHost, "spare"); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := c.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	timers.fireAfter(t, sampleInterval)
	check("hold alone", 5, 0, 1)
	b.Close()
	if timers.pendingSamples() != 0 {
		t.Fatal("armed after close")
	}
	restored, restoredEnds := admitBroker(t, s, hosts, timers, nil)
	if err := restored.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(restored, restoredEnds)
	if hosts.ownReads() != 6 || len(restored.Status().Holds) != 1 {
		t.Fatal("hold not restored and sampled")
	}
	if err := restored.Free(t.Context(), testHost, "spare"); err != nil {
		t.Fatal(err)
	}
	if timers.pendingSamples() != 0 {
		t.Fatal("sampling after free")
	}
	t.Logf("restored hold reads=%d free/idle timers=%d", hosts.ownReads(), timers.pendingSamples())
	testRestoredFlight(t)
	testRemoteGrant(t)
	testGateShareFromHealth(t)
}

func testGateShareFromHealth(t *testing.T) {
	t.Helper()
	hosts, clock, timers := newAdmitHosts(), newStepClock(), new(retryTimers)
	b, ends := queueShownBroker(t, openStore(t), clock, hosts, timers, nil)
	// Broker polls are 5s apart, receipts 3s apart and observations 2s apart.
	for i, report := range []struct {
		phase string
		boot  string
		want  float64
	}{
		{"legacy baseline", "", 0},
		{"legacy pair", "", 10},
		{"legacy to modern", "A", 0},
		{"same boot A", "A", 25},
		{"cross-boot A to B", "B", 0},
	} {
		observed, received := at(int64(i)*2-10), at(int64(i)*3-5)
		r := &fleetv1.HostReadings{Cpus: 4, GateSliceCpuUsec: 1_000_000 + uint64(i)*2_000_000}
		if report.boot != "" {
			r.Sample = &fleetv1.FleetSample{
				Machine: &fleetv1.FleetMachine{MachineId: testHost, Incarnation: "i-1"},
				Source:  "node", BootId: report.boot, Observed: timestamppb.New(observed),
			}
		}
		health := &fleetv1.Health{Time: timestamppb.New(observed), Readings: r}
		hosts.set(testHost, HostState{
			CPUs: int(r.Cpus), GateSliceCPUUsec: r.GateSliceCpuUsec, Sample: HealthSample(health, received),
		})
		if i == 0 {
			if err := b.Hold(t.Context(), testHost, "spare"); err != nil {
				t.Fatal(err)
			}
		} else {
			clock.advance(5)
			timers.fireAfter(t, sampleInterval)
		}
		awaitQuiet(b, ends)
		got := b.Board(testHost).Sample
		if !got.At.Equal(received) || got.GateSliceCPUPercent != report.want ||
			(report.boot == "" && got.State.Sample.GetMissing()["sample"] == "") {
			t.Fatalf("%s: got %+v, want share %g%% at %s", report.phase, got, report.want, received)
		}
		if i > 0 {
			t.Logf("%s: gate slice +2,000,000 µs over 5 broker seconds (2 observed) on 4 CPUs: %g%%",
				report.phase, got.GateSliceCPUPercent)
		}
	}
}

func testRestoredFlight(t *testing.T) {
	t.Helper()
	s := openStore(t)
	before := brokerOn(t, s, nil)
	grant, c := grantTo(t, before, awakePool(t, "pool", 1, "one"), "project", livePID)
	closeWithBlockedCalls(t, before, c)
	started := make(chan struct{})
	var calls atomic.Int32
	timers := new(retryTimers)
	exits := newExitFakes()
	b := NewBroker(
		Config{
			Store:       s,
			Now:         fixedNow,
			Logger:      slog.New(slog.DiscardHandler),
			Host:        testHost,
			AfterFunc:   timers.arm,
			Alive:       func(int, int64) bool { return true },
			WatchClient: exits.watchClient,
			Sample: func(ctx context.Context, _ string) (HostState, error) {
				if calls.Add(1) == 1 {
					close(started)
				}
				<-ctx.Done()
				return HostState{}, ctx.Err()
			},
		},
	)
	t.Cleanup(b.Close)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	timers.fireAfter(t, sampleInterval)
	<-started
	timers.fireAfter(t, sampleInterval)
	if !b.Running(grant.ID) || timers.pendingSamples() != 1 {
		t.Fatal("blocked sample prevented broker reads or rearming")
	}
	b.Close()
	if calls.Load() != 1 || timers.pendingSamples() != 0 {
		t.Fatal("duplicate sample or timer after close")
	}
	t.Logf(
		"restored grant before reclaim: 2 ticks in-flight calls=%d closed timers=%d",
		calls.Load(),
		timers.pendingSamples(),
	)
}

// remoteProbe supplies destination-clock observations on an already bound route.
type remoteProbe struct{ reads int }

func (p *remoteProbe) ReadSample(_ context.Context, a fleet.Authority) (fleet.RawSample, error) {
	p.reads++
	return fleet.RawSample{
		Machine:  a.Machine,
		Source:   "ssh",
		BootID:   "boot-1",
		Observed: fixedNow().Add(time.Duration(p.reads-10) * time.Second),
	}, nil
}

func (*remoteProbe) Normalize(raw fleet.RawSample, prev *fleetv1.FleetSample) (*fleetv1.FleetSample, error) {
	sample := &fleetv1.FleetSample{
		Machine:           raw.Machine,
		BootId:            raw.BootID,
		Source:            raw.Source,
		SampleId:          raw.Observed.String(),
		Observed:          timestamppb.New(raw.Observed),
		Received:          timestamppb.New(raw.Received),
		AvailableRamBytes: proto.Int64(0),
	}
	if prev != nil {
		sample.IntervalUsec = proto.Int64(raw.Observed.Sub(prev.Observed.AsTime()).Microseconds())
	}
	return sample, nil
}

func testRemoteGrant(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("check", boxGate(4, 1<<30))
	timers := new(retryTimers)
	probe := new(remoteProbe)
	machine := &fleetv1.FleetMachine{MachineId: "vm", Incarnation: "i-23"}
	remote := RemoteSignals{
		Source:       probe,
		Normalize:    probe,
		Sink:         s,
		Destinations: map[string]fleet.Authority{fitBox: {Name: fitBox, Worker: true, Machine: machine}},
	}
	b := NewBroker(
		Config{
			Host:      testHost,
			Store:     s,
			Now:       fixedNow,
			Environ:   commandEnv(),
			Logger:    slog.New(slog.DiscardHandler),
			AfterFunc: timers.arm,
			Sample:    hosts.sample,
			Expect:    sizes.expect,
			Remote:    remote,
		},
	)
	t.Cleanup(b.Close)
	if err := b.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	ends := endSignals(b)
	call := fitQueue(ctx, t, b, ends, fitRequest(awakePool(t, "fleet", 1, "one"), "job", "check"))
	wantRuns(t, b, "despite telemetry-only zero free RAM", "job")
	if call.next(t).Grant == nil {
		t.Fatal("missing remote grant")
	}
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)
	rows, err := s.SampleWindow(ctx, machine, fixedNow(), fixedNow())
	if err != nil || len(rows) != 2 || rows[1].GetIntervalUsec()+rows[0].GetIntervalUsec() != 1000000 ||
		probe.reads != 2 {
		t.Fatalf("remote rows=%v reads=%d err=%v", rows, probe.reads, err)
	}
	shown := b.Board(fitBox).Sample.State.Sample
	if shown.GetSource() != "ssh" || shown.GetMachine().GetIncarnation() != "i-23" || hosts.ownReads() != 1 ||
		shown.AvailableRamBytes == nil ||
		*shown.AvailableRamBytes != 0 {
		t.Fatal(shown)
	}
	t.Logf(
		"grant destination=%s/%s origin=%s samples=%d interval=%dus available=%dB forwarding host reads=%d",
		shown.Machine.MachineId,
		shown.Machine.Incarnation,
		shown.Source,
		len(rows),
		shown.GetIntervalUsec(),
		*shown.AvailableRamBytes,
		hosts.ownReads(),
	)
	closeWithBlockedCalls(t, b, call)
}

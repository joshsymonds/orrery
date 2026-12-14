package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

type gateHolderStart struct{ grant, dir string }

type gateHolderProbe struct {
	launched chan gateHolderStart
	ready    *os.File
	done     chan struct{}
	result   gateResult
	err      error
}

// The same session is deliberately reused on retry. The child signals after installing its trap, then
// waits on a blocked FIFO reader so QUIT interrupts wait without a clock or a busy loop.
func startGateHolderProbe(t *testing.T, pools PoolCommands, req grants.Request) *gateHolderProbe {
	t.Helper()
	ready := gateLimitFIFO(t)
	events, err := os.OpenFile(ready, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	probe := &gateHolderProbe{launched: make(chan gateHolderStart, 1), ready: events, done: make(chan struct{})}
	const script = `read -r line < "$BLOCK" & waiter=$!
trap 'kill "$waiter"; wait "$waiter"; printf "dump\n" >&2; exit 0' QUIT
printf 'marker=%s\n' "${ORRERY_GATE_HOLDER_ID-unset}"
printf r > "$READY"
wait "$waiter"`
	var started gateHolderStart
	run := gateRun{
		Name: "gate-session", Host: gateTestHost(), StateDir: gateShortStateDir(t), Dir: t.TempDir(),
		Limit: time.Minute, limitSignal: gateLimitFIFO(t), Ledger: gateLedger{now: commandTestTime},
		Run: store.ProcessRun{Step: "step", Round: 1}, Argv: []string{"/bin/sh", "-c", script},
		Environ: gateEnv("READY="+ready, "BLOCK="+gateLimitFIFO(t),
			GateHolderIDEnv+"=spoof", GateHolderIDEnv+"="+strings.Repeat("a", 64)),
		Started: func(_ context.Context, grant, dir string) error {
			started = gateHolderStart{grant, dir}
			return nil
		},
		launched: func() { probe.launched <- started },
	}
	req.Command, req.Repository = run.Argv, run.Dir
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		defer close(probe.done)
		probe.result, probe.err = runGrantedGate(ctx, pools, req, run)
		// Unblock a readiness read if the child failed before signaling.
		if closeErr := events.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	t.Cleanup(func() { cancel(); <-probe.done })
	return probe
}

func (p *gateHolderProbe) pin(t *testing.T) (gateHolderStart, *holder.Conn) {
	t.Helper()
	var start gateHolderStart
	select {
	case start = <-p.launched:
	case <-p.done:
		t.Fatal("gate ended before attaching", p.err, p.result.Stderr)
	}
	var signal [1]byte
	if _, err := io.ReadFull(p.ready, signal[:]); err != nil || signal[0] != 'r' {
		t.Fatal("child not ready", err)
	}
	if filepath.Base(start.dir) != "gate-session" {
		t.Fatalf("Started directory %q lost launch session", start.dir)
	}
	socket, err := holder.SocketPath(start.dir)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := holder.Dial(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := peer.Close(); err != nil {
			t.Error(err)
		}
	})
	return start, peer
}

func (p *gateHolderProbe) admit(t *testing.T, lab *controllerLab, prior string) (gateHolderStart, FleetShedRun) {
	t.Helper()
	var turn labTurn
	for len(turn.Waiting) == 0 {
		select {
		case turn = <-lab.turns:
			if len(turn.Waiting) == 0 {
				close(turn.answer)
			}
		case <-p.done:
			t.Fatal("gate ended without an offer", p.err)
		}
	}
	if len(turn.Waiting) != 1 || turn.Waiting[0].PriorAttemptID != prior {
		t.Fatal("wrong occurrence or retry link", turn.Waiting)
	}
	choice := turn.admit(t, turn.Waiting[0].Version.RequestID)
	turn.decide(choice)
	start, peer := p.pin(t)
	state := lab.state()
	if len(state.Grants) != 1 || len(state.Histories) != 1 {
		t.Fatal("missing committed grant or lease")
	}
	grant := state.Grants[0]
	fence, _ := store.FleetOwner(state.Histories[0])
	if start.grant != grant.ID || grant.ID != fence.GrantID || start.dir != grant.Holder ||
		peer.Session() != fence.HolderID || fence.HolderID != choice.Placement.HolderID {
		t.Fatalf("Started=%+v grant=%+v hello=%q fence=%+v", start, grant, peer.Session(), fence)
	}
	board, err := lab.Broker.Snapshot(t.Context(), 0)
	if err != nil || len(board.Running) != 1 || !store.SameAttempt(board.Running[0].Use.Attempt, fence) {
		t.Fatal("missing running attempt", err)
	}
	t.Logf("attempt=%s grant=%s live hello=%s reserved HolderID=%s Started directory=%s grant directory=%s",
		fence.AttemptID, grant.ID, peer.Session(), fence.HolderID, start.dir, grant.Holder)
	readExit := func(context.Context) (hostexec.Exit, bool, error) {
		<-p.done
		if p.err != nil {
			return hostexec.Exit{}, false, p.err
		}
		if p.result.Holder != grant.Holder || p.result.grant != grant.ID {
			return hostexec.Exit{}, false, errors.New("gate result lost the grant or directory")
		}
		exit, ok := gateTestHost().ExitRecord(p.result.Holder)
		if !ok || exit.Stdout != p.result.Stdout || exit.Stderr != p.result.Stderr {
			return hostexec.Exit{}, false, errors.New("missing or different holder exit record")
		}
		return exit, false, nil
	}
	return start, FleetShedRun{Run: board.Running[0], Peer: peer, Exit: readExit}
}

func TestFleetR6_ManagedGateHolder(t *testing.T) {
	t.Run("legacy", testLegacyGateHolder)
	ctx := t.Context()
	lab := newControllerLab(t)
	lab.cfg.Ingress.Resolve = newManagedPort().resolve
	lab.cfg.Ingress.Reoffer = func(_ context.Context, retry FleetRetry) (fleet.AttemptFence, error) {
		// A launch failure must end the probe, not leave pin waiting on another ruling.
		if retry.Cause != "rerun" {
			return fleet.AttemptFence{}, fmt.Errorf("unexpected reoffer: %s", retry.Cause)
		}
		return retry.Attempt, nil
	}
	lab.open()
	req := grants.Request{Project: "east", Host: "origin", Kind: grants.KindStepGate}
	probe := startGateHolderProbe(t, lab.Managed, req)
	first, old := probe.admit(t, lab, "")
	if err := lab.Broker.StopRun(grants.RunStop{Grant: first.grant, Reason: "rerun"}); err != nil {
		t.Fatal(err)
	}
	prior := old.Run.Use.Attempt
	start, live := probe.admit(t, lab, prior.AttemptID)
	fence := live.Run.Use.Attempt
	if first.dir != start.dir || first.grant == start.grant ||
		prior.HolderID == fence.HolderID || lab.starts.Load() != 2 {
		t.Fatal("retry did not revalidate a fresh reservation at the same directory")
	}
	var stops, dumps, exits int
	pinned := live.Peer
	live.Peer = old.Peer
	shed := FleetShed{
		Lookup: func(context.Context, string) (FleetShedRun, error) {
			current := live
			current.Peer = labPeer{live.Peer, func() error { stops++; return nil }}
			return current, nil
		},
		Keep: func(_ context.Context, attempt fleet.AttemptFence, exit hostexec.Exit) (*fleetv1.FleetEvidence, error) {
			if !store.SameAttempt(attempt, fence) || exit.Reason != hostexec.ReasonStopped ||
				exit.Stdout != "marker=unset\n" {
				return nil, fmt.Errorf("wrong stopped exit: %+v", exit)
			}
			exits++
			dumps += strings.Count(exit.Stderr, "dump\n")
			return &fleetv1.FleetEvidence{ArtifactId: "gate-dump", SizeBytes: int64(len(exit.Stderr)),
				Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(exit.Stderr)))}, nil
		},
	}
	claim := fleet.AttemptClaim{Attempt: fence, Cause: "pressure"}
	if _, err := shed.Current(ctx, start.grant); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal("stale peer accepted", err)
	}
	if _, err := shed.Stop(ctx, claim); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal("stop accepted stale peer", err)
	}
	live.Peer = pinned
	current, err := shed.Current(ctx, start.grant)
	if err != nil || !store.SameAttempt(current.Use.Attempt, fence) {
		t.Fatal("current holder", err)
	}
	_, err = shed.Stop(ctx, fleet.AttemptClaim{Attempt: prior, Cause: "pressure"})
	if !errors.Is(err, fleet.ErrStaleRuling) || stops != 0 || exits != 0 {
		t.Fatal("stale fence reached the live holder", err, stops, exits)
	}
	t.Logf("stale stops=%d (previous peer and prior fence)", stops)
	out, err := shed.Stop(ctx, claim)
	if err != nil || out.Result.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED ||
		len(out.Evidence) != 1 || stops != 1 || dumps != 1 || exits != 1 {
		t.Fatal("matching stop", err, out, stops, dumps, exits)
	}
	t.Logf("grant directory=%s exit directory=%s stops=%d dumps=%d stopped exits=%d child stdout=%q stderr=%q",
		start.dir, probe.result.Holder, stops, dumps, exits, probe.result.Stdout, probe.result.Stderr)
}

func testLegacyGateHolder(t *testing.T) {
	for _, runner := range []string{"", "route"} {
		pools := &placePools{placed: grants.Candidate{Runner: runner, Address: strings.Repeat("b", 64)}}
		req := grants.Request{Routes: []grants.Route{{Runner: "route", MachineEnv: GateHolderIDEnv}}}
		probe := startGateHolderProbe(t, pools, req)
		start, peer := probe.pin(t)
		if peer.Session() != filepath.Base(start.dir) || pools.requested()[0].Holder != start.dir {
			t.Fatalf("spoofed legacy hello=%s directory=%s runner=%q", peer.Session(), start.dir, runner)
		}
		if err := peer.Stop(); err != nil {
			t.Fatal(err)
		}
		<-probe.done
		if probe.err != nil || probe.result.Holder != start.dir || probe.result.Stdout != "marker=unset\n" {
			t.Fatal("legacy gate exit", probe.err, probe.result)
		}
	}
}

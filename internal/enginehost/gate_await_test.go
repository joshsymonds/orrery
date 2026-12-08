package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// lateAgent is the fleet host that a late holder's gate is re-adopted through. Its clock times each attach the gate's
// follow makes to the holder.
const lateAgent = "b"

// lateAttempts is how many attempts to attach its holder a re-adopted gate makes while the holder withholds its answer.
// The test moves the agent's clock past each one.
const lateAttempts = 3

// lateGrant is the grant the late gate's re-adoption reclaims. It is named apart from the grant the gate's detached run held,
// which the fake pools name grant-1.
const lateGrant = "grant-2"

// lateOutcome is what a readoptGrantedGate call returned.
type lateOutcome struct {
	result gateResult
	err    error
}

// lateGate is a gate that was launched on this machine under a holder in host b's state directory and detached, whose
// holder the test stops, and that is re-adopted through host b. The holder is stopped, so it keeps its lock and never
// answers a hello.
type lateGate struct {
	fleet   *fleettest.Fleet
	pools   *fakeGatePools
	dir     string
	pids    holder.Pids
	counter string
	release string
	// ended closes once the re-adoption returns, and readopted receives what it returned.
	ended     <-chan struct{}
	readopted <-chan lateOutcome
}

// startLateGate starts host b, launches a gate under a holder in b's state directory, detaches it, and stops the holder. It
// then starts the re-adoption of the gate through host b, and returns once that has begun. The holder is resumed when the
// test ends, so the cleanups can end it. The gate is launched by this machine's gate launcher, hostexec.Local, which is
// the launcher the node of a host runs its gates with. A launch through the fleet would leave a follow of the holder
// queued, which attaches it on the agent's clock at a time the test does not set, so the attempts it counts would vary.
func startLateGate(t *testing.T) lateGate {
	t.Helper()
	fleet := fleettest.Start(t, lateAgent)
	stateDir := fleet.StateDirs[lateAgent]
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	pools := &fakeGatePools{}
	run := gateReadoptRun(t, stateDir, "late", counter, release)
	gateDetachedRun(t, pools, run, counter)
	dir := filepath.Join(stateDir, "holders", "late")
	pids := holderPids(t, dir)
	if err := syscall.Kill(pids.Holder, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop holder %d: %v", pids.Holder, err)
	}
	t.Cleanup(func() {
		if err := syscall.Kill(pids.Holder, syscall.SIGCONT); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("resume holder %d: %v", pids.Holder, err)
		}
	})

	remote := run
	remote.Host = fleet.Holders[lateAgent].Exec()
	outcomes := make(chan lateOutcome, 1)
	go func() {
		result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), remote, lateGrant)
		outcomes <- lateOutcome{result: result, err: err}
	}()
	ended, readopted := waittest.Closed(outcomes)
	return lateGate{
		fleet:     fleet,
		pools:     pools,
		dir:       dir,
		pids:      pids,
		counter:   counter,
		release:   release,
		ended:     ended,
		readopted: readopted,
	}
}

// withhold moves host b's clock past lateAttempts attempts to attach the holder. Each attempt is set and then gives up
// with no answer when the clock passes its bound, and its retry is set after it. The re-adoption is left in the retry that
// follows the last attempt, with the clock not moved since.
func (g lateGate) withhold(t *testing.T) {
	t.Helper()
	g.fleet.AwaitAttachWaits(t, lateAgent, holder.AttachTimeout, 1, g.ended)
	for k := 1; k <= lateAttempts; k++ {
		g.fleet.AdvanceAttachClock(t, lateAgent, holder.AttachTimeout)
		g.fleet.AwaitAttachWaits(t, lateAgent, holder.AttachTimeout, 2*k, g.ended)
		if k < lateAttempts {
			// The clock passes the retry, and attempt k+1 is set.
			g.fleet.AdvanceAttachClock(t, lateAgent, holder.AttachTimeout)
			g.fleet.AwaitAttachWaits(t, lateAgent, holder.AttachTimeout, 2*k+1, g.ended)
		}
	}
}

// requireWaiting checks what the gate is while its holder withholds its answer: the re-adoption has not returned, so no
// error ended it, and its owner still waits on it. Its reclaimed grant is held, and its holder keeps its lock, runs and
// keeps its directory, so it was neither stopped nor cleared.
func (g lateGate) requireWaiting(t *testing.T) {
	t.Helper()
	select {
	case <-g.ended:
		got := <-g.readopted
		t.Fatalf(
			"readoptGrantedGate returned while its holder withheld its answer: result %+v, err %v",
			got.result,
			got.err,
		)
	default:
	}
	gateWaitRequests(t, g.pools, 2, g.ended)
	if g.pools.ended(lateGrant) {
		t.Fatalf("the reclaimed %s ended while its gate still waited on its holder", lateGrant)
	}
	if reclaim := g.pools.requested()[1]; reclaim.GrantID != lateGrant || reclaim.Holder != g.dir {
		t.Fatalf("reclaim = grant %q holder %q, want %s naming %s", reclaim.GrantID, reclaim.Holder, lateGrant, g.dir)
	}
	live, err := holder.Live(g.dir)
	if err != nil || !live {
		t.Fatalf("holder of %s live = %v, err %v, want its lock still held", g.dir, live, err)
	}
	running, err := holder.Running(g.pids.Holder, g.pids.HolderStart)
	if err != nil || !running {
		t.Fatalf("holder %d running = %v, err %v, want it still running", g.pids.Holder, running, err)
	}
	if _, err := os.Stat(g.dir); err != nil {
		t.Fatalf("holder directory %s: %v, want it kept", g.dir, err)
	}
}

// resume resumes the stopped holder, which then answers what it is sent and records its child's end.
func (g lateGate) resume(t *testing.T) {
	t.Helper()
	if err := syscall.Kill(g.pids.Holder, syscall.SIGCONT); err != nil {
		t.Fatalf("resume holder %d: %v", g.pids.Holder, err)
	}
}

// releaseGate lets the gate's child finish, so it prints its output and exits with status 3.
func (g lateGate) releaseGate(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(g.release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
}

// requireLateOutcome checks that the gate's outcome is a re-adopted gate's: no error, the gate's exit and output, its holder
// directory kept for its caller, and its grant reclaimed and ended. The gate ran once.
func requireLateOutcome(t *testing.T, g lateGate, got lateOutcome) {
	t.Helper()
	if got.err != nil {
		t.Fatalf("readoptGrantedGate: %v, want the gate's outcome", got.err)
	}
	if got.result.Exit != 3 || !strings.Contains(got.result.Stdout, "done\n") {
		t.Fatalf("result = %+v, want the gate's exit 3 and its output", got.result)
	}
	if got.result.Holder != g.dir {
		t.Fatalf("Holder = %q, want %q", got.result.Holder, g.dir)
	}
	if want := []grants.Member{{Pool: "gpu", Name: "gpu-1"}}; !slices.Equal(got.result.Members, want) {
		t.Fatalf("Members = %v, want the reclaimed %v", got.result.Members, want)
	}
	requests := g.pools.requested()
	if len(requests) != 2 || requests[1].GrantID != lateGrant || requests[1].Holder != g.dir {
		t.Fatalf("Acquire requests = %+v, want the run and a reclaim of %s that names %s", requests, lateGrant, g.dir)
	}
	if !g.pools.ended(lateGrant) {
		t.Fatalf("the reclaimed %s is still held after readoptGrantedGate returned, want it ended", lateGrant)
	}
	data, err := os.ReadFile(g.counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
}

// TestGateAwaitsLateHolder re-adopts a gate through readoptGrantedGate, through host b, whose holder holds its lock and
// withholds its answer past several attempts to attach it. While the holder withholds, the gate is not lost, its holder is
// neither stopped nor cleared, its grant is kept, and its owner waits. A holder that answers once it is resumed gives the
// gate's outcome as a re-adopted gate's is. A holder whose lock frees while the re-adoption waits gives the outcome an ended
// gate's exit record gives, and the clock does not move to bring it about.
func TestGateAwaitsLateHolder(t *testing.T) {
	t.Parallel()
	t.Run("release", func(t *testing.T) {
		t.Parallel()
		g := startLateGate(t)
		g.withhold(t)
		g.requireWaiting(t)
		// The holder answers: it is resumed, and the attempt the clock sets off reaches it.
		g.resume(t)
		g.fleet.AdvanceAttachClock(t, lateAgent, holder.AttachTimeout)
		g.fleet.AwaitAttachWaits(t, lateAgent, holder.AttachTimeout, 2*lateAttempts+1, g.ended)
		g.releaseGate(t)
		requireLateOutcome(t, g, <-g.readopted)
	})
	t.Run("lock frees", func(t *testing.T) {
		t.Parallel()
		g := startLateGate(t)
		g.withhold(t)
		g.requireWaiting(t)
		// The gate ends while its holder is stopped, so the holder cannot record the end until it is resumed. Resumed, the
		// holder records the end and frees its lock, and the wait for the lock reads the exit record. No clock moves.
		g.releaseGate(t)
		g.resume(t)
		requireLateOutcome(t, g, <-g.readopted)
	})
}

package fleethost_test

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// holderLiveResult returns the Result that a host answers a launch with when the session's holder is live already.
func holderLiveResult() *fleetv1.Result {
	return &fleetv1.Result{
		Detail:     "node: session already has a live holder",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE,
	}
}

// liveGateKeeper is the Keeper of a host whose gate holder is live when a launch of its session reaches it. Its gate clear
// answers without stopping the holder, so the holder lives through the launch's clear, and its gate launch answers
// HOLDER_LIVE. Its other Works run on the localKeeper, which attaches the live holder.
type liveGateKeeper struct {
	*localKeeper
}

// Compile-time check that liveGateKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = liveGateKeeper{}

// CallHost answers a gate clear without stopping anything, and a gate launch with HOLDER_LIVE. Any other Work runs on the
// localKeeper.
func (k liveGateKeeper) CallHost(ctx context.Context, name string, work *fleetv1.Work) (*fleetv1.Result, error) {
	switch work.GetKind().(type) {
	case *fleetv1.Work_GateClear:
		return &fleetv1.Result{Ok: true}, nil
	case *fleetv1.Work_GateLaunch:
		return holderLiveResult(), nil
	}
	return k.localKeeper.CallHost(ctx, name, work)
}

// liveLaunchKeeper is the Keeper of a host whose holder of the session is live when a launch of the session reaches it. Its
// launch answers HOLDER_LIVE, and its other Works run on the fakeKeeper, which follows the live holder.
type liveLaunchKeeper struct {
	*fakeKeeper
}

// Compile-time check that liveLaunchKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = liveLaunchKeeper{}

// CallHost answers a launch with HOLDER_LIVE, and any other Work on the fakeKeeper.
func (k liveLaunchKeeper) CallHost(ctx context.Context, name string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if work.GetLaunch() == nil {
		return k.fakeKeeper.CallHost(ctx, name, work)
	}
	k.record(work)
	return holderLiveResult(), nil
}

// TestNodeAnswersOnceControllerAdoptsLiveHolder starts a session's holder on the host, then launches the session through a
// host whose launch answers HOLDER_LIVE. Launch returns the session following that holder with no error, and the session
// reads the holder's stdout from offset 0, so its first line starts at 0. The launch Work is followed by the follow alone,
// queued at offset 0.
func TestNodeAnswersOnceControllerAdoptsLiveHolder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const id = "adopted"
	startHolder(t, f, id)
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: liveLaunchKeeper{fakeKeeper: f.keeper}})

	sess, err := host.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Launch over a live holder: %v", err)
	}
	first, ok := <-sess.Lines()
	if !ok {
		t.Fatal("session ended before its first line")
	}
	if first.Start != 0 {
		t.Fatalf(
			"first line starts at offset %d, want 0: the adopted holder's stdout replays from its start",
			first.Start,
		)
	}
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	// The session's initialize write and its later writes follow the follow, so only the first two Works are checked.
	wantKinds := []string{"*fleetv1.Work_Launch", "*fleetv1.Work_Follow"}
	if got := f.keeper.kinds(); len(got) < len(wantKinds) || !slices.Equal(got[:len(wantKinds)], wantKinds) {
		t.Fatalf("Works = %q, want them to begin with %q", got, wantKinds)
	}
}

// TestNodeAnswersOnceControllerAdoptsLiveGate launches a gate and detaches it, so its holder runs on, then launches the same
// session's gate through a host whose gate launch answers HOLDER_LIVE. Exec.Launch returns the gate held with no error, and
// the gate's child, the first launch's, ends with the status it ends with when no launch adopts it.
func TestNodeAnswersOnceControllerAdoptsLiveGate(t *testing.T) {
	t.Parallel()
	stateDir := shortStateDir(t)
	const session = "adopted-gate"
	fifo := makeFIFO(t)
	first := newHost(&localKeeper{local: hostexec.NewLocal()}).Exec()
	held, _ := launchGate(t, first, stateDir, session, fifo)
	if err := held.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	adopter := newHost(liveGateKeeper{localKeeper: &localKeeper{local: hostexec.NewLocal()}}).Exec()
	adopted, err := adopter.Launch(t.Context(), hostexec.Launch{
		StateDir: stateDir,
		Session:  session,
		Path:     "/bin/sh",
		Args:     []string{"-c", gateScript},
		Env:      []string{"RELEASE=" + fifo},
		Limit:    gateLimit,
	})
	if err != nil {
		t.Fatalf("Launch over a live gate holder: %v", err)
	}
	release(t, fifo)
	if err = adopted.Wait(); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("Wait of the adopted gate = %v, want exit status 3", err)
	}
}

package fleethost_test

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// holderLiveResult returns the Result that a host answers a launch with when the session's holder is live already.
func holderLiveResult() *fleetv1.Result {
	return &fleetv1.Result{
		Detail:     "node: session already has a live holder",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE,
	}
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

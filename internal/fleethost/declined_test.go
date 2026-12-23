package fleethost_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// declinedBuild is the build the fake agent of the declined test runs, and declinedDetail the detail of the failed Result it
// answers the declined Work with: the id of the Work and the build, as the agent names them.
const (
	declinedBuild  = "0123456789abcdef0123456789abcdef01234567"
	declinedDetail = "this build cannot carry out work h7 (kind <nil>, build " + declinedBuild + "): not a decimal id"
)

// declinedKeeper is the Keeper of a host whose agent declines each Work it is sent: the first call answers declined, the
// failed Result of a Work the agent cannot read. A later call fails with an error that is not unreachable, so an op that
// would ask again ends with that error, and calls shows that it did ask again. Reach reads the host reachable, with
// changed as its change channel, which the test leaves open.
type declinedKeeper struct {
	declined *fleetv1.Result
	heard    time.Time
	changed  chan struct{}
	calls    int
}

// Compile-time check that *declinedKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*declinedKeeper)(nil)

// CallHost answers the declined Result for the first call, and counts each call.
func (k *declinedKeeper) CallHost(context.Context, string, *fleetv1.Work) (*fleetv1.Result, error) {
	k.calls++
	if k.calls > 1 {
		return nil, errors.New("declinedKeeper: the op asked the host again after its Work was declined")
	}
	return k.declined, nil
}

// Ready reports the host ready, with the change channel of the test.
func (k *declinedKeeper) Ready(string) (bool, <-chan struct{}) {
	return true, k.changed
}

// Reach reports the host reachable, with the change channel of the test.
func (k *declinedKeeper) Reach(string) (bool, <-chan struct{}) {
	return true, k.changed
}

// Heard returns the time the test set for the host.
func (k *declinedKeeper) Heard(string) time.Time {
	return k.heard
}

// Heartbeat has no heartbeat to return.
func (*declinedKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("declinedKeeper: no heartbeat")
}

// Health has no health message to return, since the declined host sends none.
func (*declinedKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow refuses the call, since the declined host runs no follow.
func (*declinedKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", errors.New("declinedKeeper: a declined host runs no follow")
}

// Feed returns a FollowFeed with no pushes, since the declined host runs no follow.
func (*declinedKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor refuses the call, since the declined host runs no follow.
func (*declinedKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return errors.New("declinedKeeper: a declined host runs no follow")
}

// TestAgentDeclinesUnreadableWorkSettlesFailed checks that when the agent answers a Work it cannot read with a failed
// Result, the op that sent the Work fails with that Result's detail. The error does not match ErrUnreachable, so the op
// does not ask the host again, and the host stays reachable with the heard time it had.
func TestAgentDeclinesUnreadableWorkSettlesFailed(t *testing.T) {
	t.Parallel()
	heard := time.Date(2026, time.December, 1, 22, 0, 0, 0, time.UTC)
	keeper := &declinedKeeper{
		declined: &fleetv1.Result{Id: "h7", Build: declinedBuild, Detail: declinedDetail},
		heard:    heard,
		changed:  make(chan struct{}),
	}
	_, err := newHost(keeper).Exec().Git(t.Context(), hostexec.GitCall{Dir: "/", Args: []string{"status"}})
	if err == nil || !strings.Contains(err.Error(), declinedDetail) {
		t.Fatalf("Git = %v, want an error that carries the declined Result's detail %q", err, declinedDetail)
	}
	if errors.Is(err, holderhost.ErrUnreachable) {
		t.Errorf("Git = %v, want an error that does not match ErrUnreachable", err)
	}
	if keeper.calls != 1 {
		t.Errorf("Git asked the host %d times, want once", keeper.calls)
	}
	reachable, changed := keeper.Reach("h1")
	if !reachable || keeper.Heard("h1") != heard {
		t.Errorf("after the declined work the host reads reachable %v, heard %v; want reachable, heard %v",
			reachable, keeper.Heard("h1"), heard)
	}
	select {
	case <-changed:
		t.Error("the host's reach changed after the declined work, want it unchanged")
	default:
	}
}

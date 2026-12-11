package grants

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
)

// withheldHost is the processes of a host whose answer the test withholds. Each ask waits until the test closes
// release, whatever its context says, so an ask that the broker makes under its lock holds that lock until then.
type withheldHost struct {
	release <-chan struct{}
}

// ProcessAlive waits until the test releases the host, and then answers the client gone.
func (h withheldHost) ProcessAlive(_ context.Context, _ int, _ int64) (bool, error) {
	<-h.release
	return false, nil
}

// HolderAlive waits until the test releases the host, and then answers the holder gone.
func (h withheldHost) HolderAlive(_ context.Context, _ string) (bool, error) {
	<-h.release
	return false, nil
}

// hangGuard is how long a test waits for the broker to answer before it fails the test. A passing run never reaches
// it: it only bounds a broker that holds its lock on an ask of a withheld host.
const hangGuard = 10 * time.Second

// TestBrokerLockNoHostAskAcquireOnAnotherPoolCompletes restores a grant whose client lives on a host whose answer is
// withheld, with its holder on this broker's host. The holder's watch then reports the holder gone. The broker decides
// from that report and the controller's own facts, so it asks no host under its lock, and an Acquire on another pool
// completes while the host's answer is still withheld.
func TestBrokerLockNoHostAskAcquireOnAnotherPoolCompletes(t *testing.T) {
	s := openStore(t)
	builds := awakePool(t, "builds", 1, "m1")
	tests := awakePool(t, "tests", 1, "t1")
	const callerPID = 8300
	const holderDir = "/holders/build-gone"
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	withheld := withheldHost{release: release}
	local := &localProcesses{live: map[int]bool{}}

	req := Request{
		Project: "release", Pools: []pools.Pool{builds}, Needs: []Need{{Pool: builds.Name, Count: 1}},
		ClientPID: callerPID, Holder: holderDir, Host: testHost, ClientHost: otherHost,
	}
	granting := NewBroker(clientConfig(s, local, map[string]HostProcesses{otherHost: withheld}))
	_, c := grantOf(t, granting, req)
	closeWithBlockedCalls(t, granting, c)

	exits := newExitFakes()
	b := restoreBroker(t, Config{
		Host: testHost, Hosts: map[string]HostProcesses{otherHost: withheld}, Store: s, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), Alive: local.alive,
		HolderAlive: func(string) bool { return false },
		WatchClient: exits.watchClient, WatchHolder: exits.watchHolder, AfterFunc: neverFires,
	})
	exits.signal(t, holderKey(holderDir))

	other := start(t.Context(), b, request("ci", tests, 1))
	guard := time.NewTimer(hangGuard)
	defer guard.Stop()
	select {
	case <-other.events:
	case <-guard.C:
		t.Fatal("Acquire on another pool did not complete while the host's answer was withheld: " +
			"the broker held its lock on an ask")
	}
	if e := other.next(t); e.Grant == nil {
		t.Fatalf("second event = %+v, want the grant of the other pool", e)
	}
}

// TestBrokerLockNoHostAskWatchesLearnGoneAndGrantEndsWithNoFurtherAsk restores a grant whose client and holder both
// live on another host, which answers both gone. Each watch polls its host once and learns its thing is gone. The
// grant then ends with no further ask of the host: the watches' own two asks are all that the host is asked, and a
// waiting request for the member the grant held is granted.
func TestBrokerLockNoHostAskWatchesLearnGoneAndGrantEndsWithNoFurtherAsk(t *testing.T) {
	s := openStore(t)
	builds := awakePool(t, "builds", 1, "m1")
	const callerPID = 8500
	const holder = "/holders/release-gone-both"
	host := &countingHost{alive: false, held: false}
	local := &localProcesses{live: map[int]bool{}}
	hosts := map[string]HostProcesses{otherHost: host}
	grantAndClose(t, clientConfig(s, local, hosts), remoteRequest(builds, callerPID, holder))

	clock := newPollClock()
	b := restoreBroker(t, watchedConfig(s, local, hosts, clock))
	waiter := start(t.Context(), b, request("c", builds, 1))
	if e := waiter.next(t); e.Position != 1 {
		t.Fatalf("waiter event = %+v, want position 1 while the kept grant holds m1", e)
	}
	clock.next()()
	clock.next()()
	if granted := waiter.next(t).Grant; granted == nil {
		t.Fatal("waiter got no grant: the watches' gone answers did not end the kept grant")
	}

	if asks := host.processAsks(); len(asks) != 1 || asks[0] != callerPID {
		t.Fatalf("process asks reached %s = %v, want exactly the client watch's one ask of %d",
			otherHost, asks, callerPID)
	}
	if asks := host.holderAsks(); len(asks) != 1 || asks[0] != holder {
		t.Fatalf("holder asks reached %s = %v, want exactly the holder watch's one ask of %s",
			otherHost, asks, holder)
	}
}

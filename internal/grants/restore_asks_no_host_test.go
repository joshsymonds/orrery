package grants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/startctx"
)

// silentHost is the processes of a host that never answers. Each ask is recorded, and then waits until its context ends,
// which only the broker's bound on an ask ends. A Restore that asked it would stall for that bound and fail the test.
type silentHost struct {
	mu   sync.Mutex
	asks []string
}

// ProcessAlive records the ask for pid, and never answers it.
func (h *silentHost) ProcessAlive(ctx context.Context, pid int, _ int64) (bool, error) {
	h.record(fmt.Sprintf("process %d", pid))
	<-ctx.Done()
	return false, ctx.Err()
}

// HolderAlive records the ask for dir, and never answers it.
func (h *silentHost) HolderAlive(ctx context.Context, dir string) (bool, error) {
	h.record("holder " + dir)
	<-ctx.Done()
	return false, ctx.Err()
}

// record notes one ask of the host.
func (h *silentHost) record(ask string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asks = append(h.asks, ask)
}

// count returns how many asks the host has been sent.
func (h *silentHost) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.asks)
}

// startProbe wraps the processes of a host and counts the asks made under orreryd's start, which the host refuses before
// the start is ready. A watch waits for its host as it does outside the start, so none of its asks may run under it.
type startProbe struct {
	inner HostProcesses

	mu       sync.Mutex
	starting int
}

// ProcessAlive asks the inner host, and counts the ask if its context is still under the start.
func (p *startProbe) ProcessAlive(ctx context.Context, pid int, start int64) (bool, error) {
	p.note(ctx)
	return p.inner.ProcessAlive(ctx, pid, start)
}

// HolderAlive asks the inner host, and counts the ask if its context is still under the start.
func (p *startProbe) HolderAlive(ctx context.Context, dir string) (bool, error) {
	p.note(ctx)
	return p.inner.HolderAlive(ctx, dir)
}

// note counts an ask made under the start.
func (p *startProbe) note(ctx context.Context) {
	if startctx.Starting(ctx) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.starting++
	}
}

// startingAsks returns how many asks ran under the start.
func (p *startProbe) startingAsks() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.starting
}

// remoteRequest is the request of a client on otherHost for one member of p, whose holder is holder, empty for none.
func remoteRequest(p pools.Pool, pid int, holder string) Request {
	return Request{
		Project: "release", Pools: []pools.Pool{p}, Needs: []Need{{Pool: p.Name, Count: 1}},
		ClientPID: pid, Holder: holder, Host: otherHost, ClientHost: otherHost,
	}
}

// TestRestoreAsksNoHostKeepsEveryRemoteGrantUnasked stores n grants whose clients and holders live on otherHost, then
// restores them on a broker whose host never answers. Restore asks that host nothing, each grant's pools are in use and
// its members held, and each grant waits with its exit watch.
func TestRestoreAsksNoHostKeepsEveryRemoteGrantUnasked(t *testing.T) {
	s := openStore(t)
	const n = 3
	p := awakePool(t, "builds", n, "m1", "m2", "m3")
	local := &localProcesses{live: map[int]bool{}}
	granter := &countingHost{alive: true, held: true}
	granting := NewBroker(clientConfig(s, local, map[string]HostProcesses{otherHost: granter}))
	grants := make([]*Grant, 0, n)
	calls := make([]*call, 0, n)
	for i := range n {
		g, c := grantOf(t, granting, remoteRequest(p, 8100+i, fmt.Sprintf("/holders/release-%d", i)))
		grants = append(grants, g)
		calls = append(calls, c)
	}
	granting.Close()
	for _, c := range calls {
		if err := c.finish(t); !errors.Is(err, ErrClosed) {
			t.Fatalf("Acquire on the closed broker = %v, want ErrClosed, which leaves its grant stored", err)
		}
	}

	silent := &silentHost{}
	b := restoreBroker(t, watchedConfig(s, local, map[string]HostProcesses{otherHost: silent}, newPollClock()))

	if asks := silent.count(); asks != 0 {
		t.Fatalf("Restore asked %s %d times, want none: its watches check each client and holder", otherHost, asks)
	}
	if rows := storedGrants(t, s); len(rows) != n {
		t.Fatalf("stored grants after Restore = %d, want the %d grants kept", len(rows), n)
	}
	b.mu.Lock()
	use := b.pools[keyOf(p)]
	inUse := use != nil && use.held()
	b.mu.Unlock()
	if !inUse {
		t.Fatalf("pool %s is not in use after Restore, want the kept grants' pool in use", p.Name)
	}
	for _, g := range grants {
		_, held := memberOf(t, b, p.Name, g.Members[0].Name)
		if held != g.ID {
			t.Fatalf("member %s held by %q after Restore, want kept grant %s", g.Members[0].Name, held, g.ID)
		}
		b.mu.Lock()
		w := b.detached[g.ID]
		watched := w != nil && w.watchStop != nil
		b.mu.Unlock()
		if !watched {
			t.Fatalf("grant %s has no exit watch after Restore", g.ID)
		}
	}
}

// TestRestoreAsksNoHostEndsGrantOnceHostAnswersGone restores a grant whose client and holder live on otherHost, on a
// broker whose host answers both gone. Restore asks nothing, the grant waits for its watch, and once the watch's polls
// fire and the host answers, the grant ends and frees its member for the request waiting on it.
func TestRestoreAsksNoHostEndsGrantOnceHostAnswersGone(t *testing.T) {
	s := openStore(t)
	p := awakePool(t, "builds", 1, "m1")
	const callerPID = 8200
	const holder = "/holders/release-gone"
	local := &localProcesses{live: map[int]bool{}}
	granter := &countingHost{alive: true, held: true}
	granting := NewBroker(clientConfig(s, local, map[string]HostProcesses{otherHost: granter}))
	_, c := grantOf(t, granting, remoteRequest(p, callerPID, holder))
	granting.Close()
	if err := c.finish(t); !errors.Is(err, ErrClosed) {
		t.Fatalf("Acquire on the closed broker = %v, want ErrClosed, which leaves its grant stored", err)
	}

	answering := &countingHost{alive: false, held: false}
	probe := &startProbe{inner: answering}
	clock := newPollClock()
	// Restore runs under orreryd's start, as at start, so the watch's asks must be made outside it.
	startCtx, _ := startctx.Begin(t.Context())
	b := NewBroker(watchedConfig(s, local, map[string]HostProcesses{otherHost: probe}, clock))
	t.Cleanup(b.Close)
	if err := b.Restore(startCtx); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if asks := answering.processAsks(); len(asks) != 0 {
		t.Fatalf("process asks reached %s at Restore = %v, want none", otherHost, asks)
	}
	if asks := answering.holderAsks(); len(asks) != 0 {
		t.Fatalf("holder asks reached %s at Restore = %v, want none", otherHost, asks)
	}
	waiter := start(t.Context(), b, request("b", p, 1))
	if e := waiter.next(t); e.Position != 1 {
		t.Fatalf("waiter event = %+v, want position 1 while the kept grant holds m1", e)
	}
	// The grant's client and holder each wait on the clock. The host answers both gone, so the grant ends.
	clock.next()()
	clock.next()()
	granted := waiter.next(t).Grant
	if granted == nil {
		t.Fatal("waiter got no grant: the host's gone answers did not end the kept grant")
	}
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != granted.ID {
		t.Fatalf("stored grants after the watch = %+v, want only the waiter's grant %s", rows, granted.ID)
	}
	if n := probe.startingAsks(); n != 0 {
		t.Fatalf("%d asks of %s ran under orreryd's start, want none: watches wait outside it", n, otherHost)
	}
	if asks := answering.processAsks(); !slices.Contains(asks, callerPID) {
		t.Fatalf("process asks reached %s = %v, want the caller %d", otherHost, asks, callerPID)
	}
	if asks := answering.holderAsks(); !slices.Contains(asks, holder) {
		t.Fatalf("holder asks reached %s = %v, want the holder %s", otherHost, asks, holder)
	}
}

// TestRestoreAsksNoHostLocalGrantsRestoreAsBefore restores grants that all lie on this broker's host, with a host
// configured that they never name. A grant whose client is gone and names no live holder ends at once. A grant whose
// client lives, and one whose holder lives, is kept with its members held and its exit watch. No host is asked.
func TestRestoreAsksNoHostLocalGrantsRestoreAsBefore(t *testing.T) {
	s := openStore(t)
	p := awakePool(t, "p", 3, "m1", "m2", "m3")
	const heldClient = 5252
	const heldDir = "/holders/local-held"
	before := brokerOn(t, s, nil)
	dead, deadCall := grantTo(t, before, p, "a", deadPID)
	live, liveCall := grantTo(t, before, p, "b", livePID)
	heldReq := request("c", p, 1)
	heldReq.ClientPID = heldClient
	heldReq.Holder = heldDir
	heldCall := start(t.Context(), before, heldReq)
	heldCall.next(t)
	held := heldCall.next(t).Grant
	if held == nil {
		t.Fatal("the holder's request got no grant before the restart")
	}
	closeWithBlockedCalls(t, before, deadCall, liveCall, heldCall)

	silent := &silentHost{}
	clients := &pidSet{live: map[int]bool{livePID: true}}
	exits := newExitFakes()
	after := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{otherHost: silent}, Store: s, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), Alive: clients.alive,
		HolderAlive: func(dir string) bool { return dir == heldDir },
		WatchClient: exits.watchClient, WatchHolder: exits.watchHolder, AfterFunc: neverFires,
	})
	t.Cleanup(after.Close)
	if err := after.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if asks := silent.count(); asks != 0 {
		t.Fatalf("Restore asked %s %d times, want none: its grants are all on this host", otherHost, asks)
	}
	rows := storedGrants(t, s)
	kept := make([]string, 0, len(rows))
	for _, row := range rows {
		kept = append(kept, row.ID)
	}
	want := []string{live.ID, held.ID}
	slices.Sort(kept)
	slices.Sort(want)
	if !slices.Equal(kept, want) {
		t.Fatalf("stored grants after Restore = %v, want %v: the dead client's grant ends", kept, want)
	}
	if _, grant := memberOf(t, after, p.Name, dead.Members[0].Name); grant != "" {
		t.Fatalf("%s held by %q after Restore, want it free: its client is dead", dead.Members[0].Name, grant)
	}
	for _, g := range []*Grant{live, held} {
		if _, grant := memberOf(t, after, p.Name, g.Members[0].Name); grant != g.ID {
			t.Fatalf("%s held by %q after Restore, want kept grant %s", g.Members[0].Name, grant, g.ID)
		}
	}
	detached := detachedIDs(after)
	slices.Sort(detached)
	if !slices.Equal(detached, want) {
		t.Fatalf("detached grants = %v, want the kept grants %v waiting for their clients", detached, want)
	}
}

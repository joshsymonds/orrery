package grants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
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

// The holder directories of the restore test: restoreLiveHolder lives on otherHost, and restoreGoneHolder does not.
const (
	restoreGoneHolder = "/holders/gone"
	restoreLiveHolder = "/holders/live"
)

// restoreHost is the processes of otherHost as the restore test sees them: a HostProcesses that counts its calls. alive
// holds the client pids that live there, and held the holder directories that live. Each call sends on asks before it
// answers, so a test that receives from asks knows the call is under way.
type restoreHost struct {
	mu    sync.Mutex
	calls int
	alive map[int]bool
	held  map[string]bool
	asks  chan struct{}
}

// ProcessAlive answers from alive, and counts the call.
func (h *restoreHost) ProcessAlive(_ context.Context, pid int, _ int64) (bool, error) {
	h.mu.Lock()
	h.calls++
	answer := h.alive[pid]
	h.mu.Unlock()
	h.asks <- struct{}{}
	return answer, nil
}

// HolderAlive answers from held, and counts the call.
func (h *restoreHost) HolderAlive(_ context.Context, dir string) (bool, error) {
	h.mu.Lock()
	h.calls++
	answer := h.held[dir]
	h.mu.Unlock()
	h.asks <- struct{}{}
	return answer, nil
}

// count returns how many calls the host has been made.
func (h *restoreHost) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// restoreClock is the broker's AfterFunc in the restore test. Each poll a watch arms, a wait of remotePoll, is sent on
// armed, and the test fires it, so no poll waits on time. No other timer of the broker fires.
type restoreClock struct {
	armed chan *restoreArm
}

// restoreArm is one armed poll: the function it runs once the test fires it, and whether it has run or been stopped.
type restoreArm struct {
	run  func()
	mu   sync.Mutex
	done bool
}

// afterFunc arms a poll that runs f when the test fires it, and returns the stop that ends it, as time.Timer's Stop does.
func (c *restoreClock) afterFunc(d time.Duration, f func()) func() bool {
	arm := &restoreArm{run: f}
	if d == remotePoll {
		c.armed <- arm
	}
	return arm.stop
}

// fire runs the poll's function, unless the poll has run or been stopped.
func (a *restoreArm) fire() {
	a.mu.Lock()
	if a.done {
		a.mu.Unlock()
		return
	}
	a.done = true
	a.mu.Unlock()
	a.run()
}

// stop ends the poll, and reports whether it did before the poll ran.
func (a *restoreArm) stop() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	pending := !a.done
	a.done = true
	return pending
}

// awaitArms receives n polls from clock, in the order the watches armed them, and returns them.
func awaitArms(t *testing.T, clock *restoreClock, n int) []*restoreArm {
	t.Helper()
	armed := make([]*restoreArm, 0, n)
	for len(armed) < n {
		select {
		case arm := <-clock.armed:
			armed = append(armed, arm)
		case <-t.Context().Done():
			t.Fatalf("%d of %d polls armed before the test ended", len(armed), n)
		}
	}
	return armed
}

// awaitAsks receives n host calls from host, each as it begins.
func awaitAsks(t *testing.T, host *restoreHost, n int) {
	t.Helper()
	for i := range n {
		select {
		case <-host.asks:
		case <-t.Context().Done():
			t.Fatalf("%d of %d host calls made before the test ended", i, n)
		}
	}
}

// hostMemberGrant returns the grant holding member of pool on host, empty when the member is free.
func hostMemberGrant(b *Broker, host, pool, member string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	use, ok := b.pools[poolKey{host: host, name: pool}]
	if !ok {
		return ""
	}
	mr, ok := use.members[member]
	if !ok {
		return ""
	}
	return mr.grant
}

// detachedIDs returns the ids of the grants b keeps detached, in order. It takes b's lock, so it returns only once the
// decisions made under that lock have ended.
func detachedIDs(b *Broker) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.detached))
}

// watchedDetached reports whether b keeps grant id detached, and whether its exit watch runs.
func watchedDetached(b *Broker, id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.detached[id]
	return ok && entry.watchStop != nil
}

// TestRestoreAsksNoHost checks that a restart asks no other host before it serves. Nine grants of otherHost, whose
// clients each state that they run on otherHost, are stored: the first has a client and a holder that are gone, the
// second a client that is gone and a holder that lives, and the other seven clients that live. Restore makes no host
// call, and each grant comes back held on its member, detached and watched. Then the test fires the watches' first
// polls, and the host answers: the first grant ends, its member going to the request that waits for it, and the second
// is kept.
func TestRestoreAsksNoHost(t *testing.T) {
	s := openStore(t)
	specs := []struct {
		pid    int
		holder string
	}{
		{pid: 7001, holder: restoreGoneHolder},
		{pid: 7002, holder: restoreLiveHolder},
		{pid: 7003}, {pid: 7004}, {pid: 7005}, {pid: 7006}, {pid: 7007}, {pid: 7008}, {pid: 7009},
	}
	// Each grant has a watch of its client, and a grant that names a holder has a watch of its holder too. Each
	// watch asks its host about its one thing, so each arms one poll.
	watches := len(specs)
	for _, spec := range specs {
		if spec.holder != "" {
			watches++
		}
	}
	names := make([]string, 0, len(specs))
	for i := range specs {
		names = append(names, fmt.Sprintf("m%d", i+1))
	}
	def := onHost(awakePool(t, "p", len(specs), names...), otherHost)
	defsJSON, err := encodePools([]pools.Pool{def})
	if err != nil {
		t.Fatalf("encode pools: %v", err)
	}
	rows := make([]store.GrantRow, 0, len(specs))
	for i, spec := range specs {
		row := store.GrantRow{
			ID: fmt.Sprintf("g%d", i+1), Project: "a", Holder: spec.holder, Host: otherHost, ClientHost: otherHost,
			ClientPID: spec.pid, Pools: defsJSON,
			Members: []store.GrantMember{{Host: otherHost, Pool: "p", Member: names[i]}},
			Granted: fixedNow(),
		}
		if err := s.AddGrant(t.Context(), row); err != nil {
			t.Fatalf("AddGrant %s: %v", row.ID, err)
		}
		rows = append(rows, row)
	}

	host := &restoreHost{
		alive: map[int]bool{7003: true, 7004: true, 7005: true, 7006: true, 7007: true, 7008: true, 7009: true},
		held:  map[string]bool{restoreLiveHolder: true},
		asks:  make(chan struct{}, 64),
	}
	clock := &restoreClock{armed: make(chan *restoreArm, 64)}
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{otherHost: host}, Store: s, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), AfterFunc: clock.afterFunc,
	})
	t.Cleanup(b.Close)

	var armed []*restoreArm
	t.Run("restore asks no host and brings each grant back held, detached and watched", func(t *testing.T) {
		if err := b.Restore(t.Context()); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		if n := host.count(); n != 0 {
			t.Fatalf("Restore made %d host calls, want none", n)
		}
		armed = awaitArms(t, clock, watches)
		for i, row := range rows {
			if got := hostMemberGrant(b, otherHost, "p", names[i]); got != row.ID {
				t.Fatalf("member %s held by %q after Restore, want grant %s", names[i], got, row.ID)
			}
		}
		all := make([]string, 0, len(rows))
		for _, row := range rows {
			all = append(all, row.ID)
		}
		if got := detachedIDs(b); !slices.Equal(got, all) {
			t.Fatalf("detached grants after Restore = %v, want all of %v", got, all)
		}
		for _, id := range all {
			if !watchedDetached(b, id) {
				t.Fatalf("grant %s is detached but not watched after Restore", id)
			}
		}
	})

	t.Run("the armed polls end the grant whose client and holder are gone and keep the one whose holder lives",
		func(t *testing.T) {
			if len(armed) != watches {
				t.Fatalf("%d polls armed by Restore, want %d", len(armed), watches)
			}
			// The polls are fired under the broker's lock, so no decision can end a grant until every poll has been fired.
			b.mu.Lock()
			for _, arm := range armed {
				arm.fire()
			}
			b.mu.Unlock()
			// The host is asked 11 times in all, once by each watch. Each of the two grants whose client is gone
			// makes 2 calls, its client and its holder. Each of the seven grants whose clients live makes one, its
			// client. Each of the eight watches whose thing the host finds alive then arms its next poll, so once
			// those are armed their answers have been given.
			awaitAsks(t, host, 2+2+7)
			awaitArms(t, clock, len(rows)-1)
			if n := host.count(); n != 2+2+7 {
				t.Fatalf("the polls made %d host calls, want %d", n, 2+2+7)
			}
			// The grant whose client and holder are gone ends, so its member goes to the request waiting for it.
			waiter := start(t.Context(), b, fromHost("waiter", def, otherHost))
			var granted *Grant
			for granted == nil {
				granted = waiter.next(t).Grant
			}
			if want := []Member{{Host: otherHost, Pool: "p", Name: names[0]}}; !slices.Equal(granted.Members, want) {
				t.Fatalf("waiter granted %+v, want %+v, the member of the grant whose client and holder are gone",
					granted.Members, want)
			}
			kept := make([]string, 0, len(rows)-1)
			for _, row := range rows[1:] {
				kept = append(kept, row.ID)
			}
			if got := detachedIDs(b); !slices.Equal(got, kept) {
				t.Fatalf("detached grants after the polls = %v, want %v: g1 ended, the others kept", got, kept)
			}
			stored := storedGrants(t, s)
			firstStored := slices.ContainsFunc(stored, func(r store.GrantRow) bool { return r.ID == rows[0].ID })
			if len(stored) != len(kept)+1 || firstStored {
				t.Fatalf("stored grants after the polls = %d, want the %d kept grants and the waiter's, and not %s",
					len(stored), len(kept), rows[0].ID)
			}
			if got := hostMemberGrant(b, otherHost, "p", names[0]); got != granted.ID {
				t.Fatalf("member %s held by %q after its client and holder are gone, want the waiter's grant %s",
					names[0], got, granted.ID)
			}
			for i := 1; i < len(rows); i++ {
				if got := hostMemberGrant(b, otherHost, "p", names[i]); got != rows[i].ID {
					t.Fatalf("member %s held by %q after the polls, want grant %s", names[i], got, rows[i].ID)
				}
				if !watchedDetached(b, rows[i].ID) {
					t.Fatalf("kept grant %s is not watched after the polls", rows[i].ID)
				}
			}
		})
}

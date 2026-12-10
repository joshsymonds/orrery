package grants

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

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

// TestRestoreAsksNoHost checks that a restart asks no other host before it serves. Nine grants of otherHost are stored:
// the first has a client and a holder that are gone, the second a client that is gone and a holder that lives, and the
// other seven clients that live. Restore makes no host call, and each grant comes back held on its member, detached and
// watched. Then the test fires the watches' first polls, and the host answers: the first grant ends, its member going to
// the request that waits for it, and the second is kept.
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
	// Each grant has one watch, which asks its host about the grant's client and then its holder, so each arms one poll.
	watches := len(specs)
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
			ID: fmt.Sprintf("g%d", i+1), Project: "a", Holder: spec.holder, Host: otherHost, ClientPID: spec.pid,
			Pools: defsJSON, Members: []store.GrantMember{{Host: otherHost, Pool: "p", Member: names[i]}},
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
			// The host is asked 11 times in all. Each of the two grants whose client is gone makes 2 calls, its client and
			// then its holder. Each of the seven grants whose clients live makes one, its client. Each of the eight grants
			// the host keeps then arms its next poll, so once those are armed their decisions have been made.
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

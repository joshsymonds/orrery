package grants

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// gateHost is the host a gate runs on in these tests. Its pool and its holder are on gateHost, and its client is the
// controller's process.
const gateHost = "forge"

// controllerPID is the pid of the controller's process that a gate's grant names as its client.
const controllerPID = 7101

// countingHost is the processes of a host the tests follow. It answers ProcessAlive with alive and HolderAlive with
// held, and records each ask, so a test sees which host the broker asked and about what.
type countingHost struct {
	alive bool
	held  bool

	mu        sync.Mutex
	processes []int
	holders   []string
}

// ProcessAlive records the ask for pid and answers alive.
func (h *countingHost) ProcessAlive(_ context.Context, pid int, _ int64) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.processes = append(h.processes, pid)
	return h.alive, nil
}

// HolderAlive records the ask for dir and answers held.
func (h *countingHost) HolderAlive(_ context.Context, dir string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holders = append(h.holders, dir)
	return h.held, nil
}

// processAsks returns the pids the host was asked about, in order.
func (h *countingHost) processAsks() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.processes)
}

// holderAsks returns the holder directories the host was asked about, in order.
func (h *countingHost) holderAsks() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.holders)
}

// localProcesses is the controller's own processes in these tests. Config.Alive answers whether a pid is in live, and
// records each pid asked about.
type localProcesses struct {
	live map[int]bool

	mu   sync.Mutex
	asks []int
}

// alive records the ask for pid and answers whether pid is live, whatever start it is asked under.
func (p *localProcesses) alive(pid int, _ int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asks = append(p.asks, pid)
	return p.live[pid]
}

// askedAbout reports whether the controller's processes were asked about pid.
func (p *localProcesses) askedAbout(pid int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.asks, pid)
}

// quietClientWatch and quietHolderWatch are the watches the tests give the broker. Neither signals, so a grant is
// checked only when the broker checks it itself.
func quietClientWatch(int, int64) (<-chan struct{}, func()) {
	return make(chan struct{}), func() {}
}

func quietHolderWatch(string) (<-chan struct{}, func()) {
	return make(chan struct{}), func() {}
}

// neverFires is the clock the tests give the broker: an armed timer never fires, so a remote host is polled only
// when the broker asks it.
func neverFires(time.Duration, func()) func() bool {
	return func() bool { return true }
}

// clientConfig returns the configuration of a broker over s that follows hosts. The controller's processes are
// local, and the watches and the clock never fire on their own.
func clientConfig(s *store.Store, local *localProcesses, hosts map[string]HostProcesses) Config {
	return Config{
		Host: testHost, Hosts: hosts, Store: s, Environ: commandEnv(), Now: fixedNow,
		Logger: slog.New(slog.DiscardHandler), Alive: local.alive,
		WatchClient: quietClientWatch, WatchHolder: quietHolderWatch, AfterFunc: neverFires,
	}
}

// pollClock is the clock of the remote watches in these tests. Each wait a watch arms is queued for the test: next takes
// it, and the function next returns fires it, so the watch asks its host.
type pollClock struct {
	waits chan func()
}

// newPollClock returns a pollClock with no wait armed.
func newPollClock() *pollClock {
	return &pollClock{waits: make(chan func(), 64)}
}

// after is the AfterFunc of a broker on the clock: it queues f as a wait for the test to fire. Its stop reports that the
// wait was ended, as a timer's does when it stops before it fires.
func (c *pollClock) after(_ time.Duration, f func()) func() bool {
	c.waits <- f
	return func() bool { return true }
}

// next waits for the next wait a watch arms, and returns the function that fires it.
func (c *pollClock) next() func() {
	return <-c.waits
}

// watchedConfig returns clientConfig(s, local, hosts) with its remote watches polling on clock, which the test fires.
func watchedConfig(s *store.Store, local *localProcesses, hosts map[string]HostProcesses, clock *pollClock) Config {
	cfg := clientConfig(s, local, hosts)
	cfg.AfterFunc = clock.after
	return cfg
}

// askedOnly reports whether asks holds at least one ask and no ask other than want.
func askedOnly(asks []string, want string) bool {
	return len(asks) > 0 && !slices.ContainsFunc(asks, func(ask string) bool { return ask != want })
}

// gateRequest is the request a gate on gateHost queues for one member of def, whose holder is holder.
func gateRequest(def pools.Pool, holder string) Request {
	return Request{
		Project: "gate", Pools: []pools.Pool{def}, Needs: []Need{{Pool: def.Name, Count: 1}},
		ClientPID: controllerPID, Holder: holder, Host: gateHost,
	}
}

// grantAndClose grants req on a broker under cfg, then closes that broker, which leaves the grant stored for the next
// broker to restore.
func grantAndClose(t *testing.T, cfg Config, req Request) {
	t.Helper()
	b := NewBroker(cfg)
	_, c := grantOf(t, b, req)
	b.Close()
	if err := c.finish(t); !errors.Is(err, ErrClosed) {
		t.Fatalf("Acquire after Close = %v, want ErrClosed, which leaves the grant stored", err)
	}
}

// restoreBroker returns a broker under cfg that has restored the grants stored in its store, closed when the test ends.
func restoreBroker(t *testing.T, cfg Config) *Broker {
	t.Helper()
	b := NewBroker(cfg)
	t.Cleanup(b.Close)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return b
}

// detachedIDs returns the ids of the grants b keeps detached, waiting for their client to reclaim them.
func detachedIDs(b *Broker) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.detached))
	for id := range b.detached {
		ids = append(ids, id)
	}
	return ids
}

// TestGrantClientWhereItRunsGateGrantAsksNoProcessOfItsHost restores a gate's grant on gateHost whose client is the
// controller's live process. The gate's client is checked on the controller, so no process ask reaches gateHost, and
// the grant is kept with its client's place stored as the controller's.
func TestGrantClientWhereItRunsGateGrantAsksNoProcessOfItsHost(t *testing.T) {
	s := openStore(t)
	gate := onHost(awakePool(t, "gate", 1, "gate-1"), gateHost)
	host := &countingHost{alive: false, held: false}
	local := &localProcesses{live: map[int]bool{controllerPID: true}}
	hosts := map[string]HostProcesses{gateHost: host}
	grantAndClose(t, clientConfig(s, local, hosts), gateRequest(gate, "/holders/gate-1"))

	restoreBroker(t, clientConfig(s, local, hosts))

	if asks := host.processAsks(); len(asks) != 0 {
		t.Fatalf("process asks reached %s = %v, want none: the gate's client is the controller's", gateHost, asks)
	}
	if asks := host.holderAsks(); len(asks) != 0 {
		t.Fatalf("holder asks reached %s = %v, want none while the controller's client lives", gateHost, asks)
	}
	if !local.askedAbout(controllerPID) {
		t.Fatalf("the controller's client %d was not read on the controller", controllerPID)
	}
	rows := storedGrants(t, s)
	if len(rows) != 1 {
		t.Fatalf("stored grants after Restore = %+v, want the gate's grant kept", rows)
	}
	if !rows[0].ClientPlaced || rows[0].ClientHost != testHost {
		t.Fatalf("stored client host of the gate = %q placed %t, want the controller's %q placed true",
			rows[0].ClientHost, rows[0].ClientPlaced, testHost)
	}
}

// TestGrantClientWhereItRunsDeadControllerClientEndsOnlyWhenHolderIsGone restores a gate's grant whose client, the
// previous orreryd, is dead, as it is at start. Restore asks no host, so the grant is kept, and its watch asks gateHost
// about the holder when the watch's poll fires. Gone, the grant ends, and alive, it stays. Either way the process of the
// client is never asked of gateHost.
func TestGrantClientWhereItRunsDeadControllerClientEndsOnlyWhenHolderIsGone(t *testing.T) {
	const holder = "/holders/gate-1"
	gate := onHost(awakePool(t, "gate", 1, "gate-1"), gateHost)
	t.Run("holder gone ends the grant", func(t *testing.T) {
		s := openStore(t)
		host := &countingHost{alive: false, held: false}
		local := &localProcesses{live: map[int]bool{}}
		hosts := map[string]HostProcesses{gateHost: host}
		clock := newPollClock()
		grantAndClose(t, clientConfig(s, local, hosts), gateRequest(gate, holder))

		b := restoreBroker(t, watchedConfig(s, local, hosts, clock))

		if asks := host.processAsks(); len(asks) != 0 {
			t.Fatalf("process asks reached %s = %v, want none", gateHost, asks)
		}
		if asks := host.holderAsks(); len(asks) != 0 {
			t.Fatalf("holder asks reached %s = %v at Restore, want none: the watch asks", gateHost, asks)
		}
		// A second gate waits for gate-1, which the kept grant holds. It is granted once the grant ends.
		waiter := start(t.Context(), b, Request{
			Project: "gate", Pools: []pools.Pool{gate}, Needs: []Need{{Pool: gate.Name, Count: 1}},
			ClientPID: 7102, Host: gateHost,
		})
		if e := waiter.next(t); e.Position != 1 {
			t.Fatalf("waiter event = %+v, want position 1 while the kept grant holds gate-1", e)
		}
		clock.next()()
		granted := waiter.next(t).Grant
		if granted == nil {
			t.Fatal("waiter got no grant: the holder's gone answer did not end the kept grant")
		}
		if asks := host.processAsks(); len(asks) != 0 {
			t.Fatalf("process asks reached %s = %v, want none", gateHost, asks)
		}
		if !askedOnly(host.holderAsks(), holder) {
			t.Fatalf("holder asks reached %s = %v, want only the gate's holder %s", gateHost, host.holderAsks(), holder)
		}
		if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != granted.ID {
			t.Fatalf("stored grants after the watch = %+v, want only the waiter's grant %s", rows, granted.ID)
		}
	})
	t.Run("holder alive keeps the grant", func(t *testing.T) {
		s := openStore(t)
		host := &countingHost{alive: false, held: true}
		local := &localProcesses{live: map[int]bool{}}
		hosts := map[string]HostProcesses{gateHost: host}
		clock := newPollClock()
		grantAndClose(t, clientConfig(s, local, hosts), gateRequest(gate, holder))

		b := restoreBroker(t, watchedConfig(s, local, hosts, clock))

		if asks := host.holderAsks(); len(asks) != 0 {
			t.Fatalf("holder asks reached %s = %v at Restore, want none: the watch asks", gateHost, asks)
		}
		clock.next()()
		clock.next() // the poll asked the holder, found it alive, and waits again
		if asks := host.processAsks(); len(asks) != 0 {
			t.Fatalf("process asks reached %s = %v, want none", gateHost, asks)
		}
		if !askedOnly(host.holderAsks(), holder) {
			t.Fatalf("holder asks reached %s = %v, want only the gate's holder %s", gateHost, host.holderAsks(), holder)
		}
		if rows := storedGrants(t, s); len(rows) != 1 {
			t.Fatalf("stored grants after the watch = %+v, want the grant kept", rows)
		}
		if ids := detachedIDs(b); len(ids) != 1 {
			t.Fatalf("detached grants = %v, want the kept grant waiting for its client", ids)
		}
	})
}

// TestGrantClientWhereItRunsRemoteCallerIsCheckedOnItsHost restores the grant of a caller on otherHost, whose client
// runs on that host. Restore asks no host: the grant's watch asks otherHost whether the caller lives when its poll
// fires. The client is asked of otherHost's processes, and never read on the controller.
func TestGrantClientWhereItRunsRemoteCallerIsCheckedOnItsHost(t *testing.T) {
	const callerPID = 7202
	builds := awakePool(t, "builds", 1, "m1")
	req := Request{
		Project: "release", Pools: []pools.Pool{builds}, Needs: []Need{{Pool: "builds", Count: 1}},
		ClientPID: callerPID, Host: otherHost, ClientHost: otherHost,
	}
	t.Run("caller gone ends the grant", func(t *testing.T) {
		s := openStore(t)
		caller := &countingHost{alive: false}
		local := &localProcesses{live: map[int]bool{}}
		hosts := map[string]HostProcesses{otherHost: caller}
		clock := newPollClock()
		grantAndClose(t, clientConfig(s, local, hosts), req)
		rows := storedGrants(t, s)
		if len(rows) != 1 || rows[0].ClientHost != otherHost || !rows[0].ClientPlaced {
			t.Fatalf("stored grant = %+v, want its client placed on %s", rows, otherHost)
		}

		b := restoreBroker(t, watchedConfig(s, local, hosts, clock))

		if asks := caller.processAsks(); len(asks) != 0 {
			t.Fatalf("process asks reached %s at Restore = %v, want none: the watch asks", otherHost, asks)
		}
		// A request for the member the kept grant holds is granted once the grant ends.
		waiter := start(t.Context(), b, request("c", builds, 1))
		if e := waiter.next(t); e.Position != 1 {
			t.Fatalf("waiter event = %+v, want position 1 while the kept grant holds m1", e)
		}
		clock.next()()
		granted := waiter.next(t).Grant
		if granted == nil {
			t.Fatal("waiter got no grant: the caller's gone answer did not end the kept grant")
		}
		if asks := caller.processAsks(); len(asks) == 0 || slices.ContainsFunc(asks, func(pid int) bool {
			return pid != callerPID
		}) {
			t.Fatalf("process asks reached %s = %v, want only the caller %d", otherHost, asks, callerPID)
		}
		if local.askedAbout(callerPID) {
			t.Fatalf("the caller %d was read on the controller, want it checked on %s", callerPID, otherHost)
		}
		if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != granted.ID {
			t.Fatalf("stored grants after the watch = %+v, want only the waiter's grant %s", rows, granted.ID)
		}
	})
	t.Run("caller alive keeps the grant", func(t *testing.T) {
		s := openStore(t)
		caller := &countingHost{alive: true}
		local := &localProcesses{live: map[int]bool{}}
		hosts := map[string]HostProcesses{otherHost: caller}
		clock := newPollClock()
		grantAndClose(t, clientConfig(s, local, hosts), req)

		restoreBroker(t, watchedConfig(s, local, hosts, clock))

		clock.next()()
		clock.next() // the poll asked the caller, found it alive, and waits again
		if asks := caller.processAsks(); len(asks) == 0 || slices.ContainsFunc(asks, func(pid int) bool {
			return pid != callerPID
		}) {
			t.Fatalf("process asks reached %s = %v, want only the caller %d", otherHost, asks, callerPID)
		}
		if local.askedAbout(callerPID) {
			t.Fatalf("the caller %d was read on the controller, want it checked on %s", callerPID, otherHost)
		}
		if rows := storedGrants(t, s); len(rows) != 1 {
			t.Fatalf("stored grants after the watch = %+v, want the grant kept", rows)
		}
	})
}

// seedOldFormGrant writes into the store file at path a grant stored before the place was kept: a grant of gateHost
// with a holder and a member, whose client_host is NULL. It is the row a restart found before this change.
func seedOldFormGrant(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	ctx := t.Context()
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host)
		VALUES ('old-form', 'gate', ?, 555, ?, '[]', ?, '/holders/old-gate', ?)`,
		7301, `[{"name":"gate","host":"`+gateHost+`","cap":1,"members":["gate-1"]}]`, fixedNow().Unix(), gateHost,
	); err != nil {
		t.Fatalf("insert old-form grant: %v", err)
	}
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO grant_members (host, member, grant_id, pool, position)
		VALUES (?, 'gate-1', 'old-form', 'gate', 0)`,
		gateHost,
	); err != nil {
		t.Fatalf("insert member of old-form grant: %v", err)
	}
}

// TestGrantClientWhereItRunsOldFormRowReadsItsClientOnController restores a grant stored before the place was kept: its
// host is another host and it names a holder, with no stated place. Its client is read on the controller, which keeps
// it, and no process ask reaches its host.
func TestGrantClientWhereItRunsOldFormRowReadsItsClientOnController(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	seedOldFormGrant(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ClientPlaced {
		t.Fatalf("stored grants = %+v, want the one old-form grant with no stated place", rows)
	}
	host := &countingHost{alive: false, held: false}
	local := &localProcesses{live: map[int]bool{7301: true}}
	hosts := map[string]HostProcesses{gateHost: host}

	b := restoreBroker(t, clientConfig(s, local, hosts))

	if asks := host.processAsks(); len(asks) != 0 {
		t.Fatalf("process asks reached %s = %v, want none: the old-form client is the controller's", gateHost, asks)
	}
	if !local.askedAbout(7301) {
		t.Fatalf("the old-form client 7301 was not read on the controller")
	}
	if ids := detachedIDs(b); !slices.Equal(ids, []string{"old-form"}) {
		t.Fatalf("detached grants = %v, want the old-form grant kept", ids)
	}
}

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Invented names and values only. The controller is spawnController, and spawnRemote is the remote host that the hosts
// file names at spawnRemoteIP. spawnRemote's agent reaches the controller through the relay, as a host's agent does,
// and it runs no agent until a test starts one, so it never takes the Work the start queues for it.
const (
	spawnController = "spawn-controller"
	spawnRemote     = "spawn-remote"
	spawnRemoteIP   = "127.0.0.2"
	spawnPool       = "spawn-pool"
	spawnMember     = "spawn-member"
	spawnClientPID  = 4321
	spawnPane       = "%spawn"
	spawnCwd        = "/spawn/synthetic-cwd"
	spawnStamp      = int64(1_800_000_000)
)

// spawnFixture is orreryd's start over a store the test seeds, with the hosts file that names spawnRemote and a relay
// that spawnRemote's agent dials. Each Work the start refuses is sent to refused, and each Work the fake host answers
// is recorded in record. The grants broker's timers are armed on clock, which fires none of them itself.
type spawnFixture struct {
	getenv  func(string) string
	shell   string
	claude  string
	socket  string
	relay   string
	store   *store.Store
	refused chan string
	record  *spawnRecord
	clock   *spawnClock
	ready   chan struct{}
	notify  string
}

// newSpawnFixture writes the hosts file of the fixture, opens the store that seed fills, and listens for the start's
// READY. The store is opened by the test before the start, so seed's rows are the store's rows when the start restores
// them.
func newSpawnFixture(t *testing.T, seed func(*testing.T, *store.Store)) *spawnFixture {
	t.Helper()
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	home, config := filepath.Join(root, "home"), filepath.Join(root, "config")
	env := map[string]string{
		"XDG_STATE_HOME":      filepath.Join(root, "state"),
		"XDG_CONFIG_HOME":     config,
		"HOME":                home,
		"CLAUDE_CONFIG_DIR":   filepath.Join(home, ".claude"),
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	getenv := func(key string) string { return env[key] }
	writeRoutingFile(t, filepath.Join(config, "orrery", "hosts.toml"), fmt.Sprintf(
		"name = %q\n\n[[hosts]]\nname = %q\naddress = %q\n",
		spawnController, spawnRemote, net.JoinHostPort(spawnRemoteIP, "1"),
	))
	path := mustStorePath(t, getenv)
	st := openPaneStore(t, path)
	seed(t, st)
	ready := make(chan struct{})
	notify := listenReady(t, root, ready)
	return &spawnFixture{
		getenv: getenv, shell: eventWakeShell(t), claude: eventWakeClaude(t),
		socket: filepath.Join(root, "orreryd.sock"), relay: relayFreeAddr(t), store: st,
		refused: make(chan string, 16), record: newSpawnRecord(), clock: newSpawnClock(), ready: ready, notify: notify,
	}
}

// listenReady listens on a notify socket in root, and closes ready once the start sends READY=1 to it. It returns the
// socket's path, which the start's NOTIFY_SOCKET names.
func listenReady(t *testing.T, root string, ready chan struct{}) string {
	t.Helper()
	path := filepath.Join(root, "notify.sock")
	conn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		t.Fatalf("listen for READY on %s: %v", path, err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close the READY socket: %v", err)
		}
	})
	go func() {
		buf := make([]byte, 64)
		for {
			n, _, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			if string(buf[:n]) == "READY=1" {
				close(ready)
				return
			}
		}
	}()
	return path
}

// start runs serve in-process, as orreryd runs its sessions, and returns the function that ends its context and the
// channel serve's error comes on. Its judges run at once, its node timers never fire, and its refusals go to f.refused.
func (f *spawnFixture) start(t *testing.T) (func(), <-chan error) {
	t.Helper()
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", f.shell, "--claude", f.claude,
		"--socket", f.socket, "--host", spawnController, "--judge-delay", "0s",
		"--relay-listen", f.relay, "--fleet-secret", relaySecretFile(t),
	}, f.getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.nodeClock = idleClock{}
	opts.notifySocket = f.notify
	opts.relayWhoIs = routingWhoIs{}
	opts.fleetRuntime = syntheticFleetRuntime(t)
	opts.grantAfter = f.clock.After
	opts.startAwait = func(host, kind string) { f.refused <- host + " " + kind }
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.DiscardHandler), f.getenv) }()
	return cancel, served
}

// awaitReady waits until the start sends READY=1. A start that returns first fails the test.
func (f *spawnFixture) awaitReady(t *testing.T, served <-chan error) {
	t.Helper()
	select {
	case <-f.ready:
	case err := <-served:
		t.Fatalf("serve returned before READY: %v", err)
	}
}

// spawnUnsettled returns the Work the store holds unsettled for spawnRemote.
func spawnUnsettled(t *testing.T, st *store.Store) []store.InboxItem {
	t.Helper()
	items, err := st.UnsettledWork(t.Context(), spawnRemote)
	if err != nil {
		t.Fatalf("read the unsettled work of %s: %v", spawnRemote, err)
	}
	return items
}

// spawnRecord holds the ids of the Works the fake host has answered. changed is signaled, without blocking, each time
// an id is added, so a wait on it sees every answer.
type spawnRecord struct {
	mu       sync.Mutex
	answered map[string]bool
	changed  chan struct{}
}

// newSpawnRecord returns a record that holds no answer.
func newSpawnRecord() *spawnRecord {
	return &spawnRecord{answered: map[string]bool{}, changed: make(chan struct{}, 1)}
}

// note records that the fake host answered the Work of id.
func (r *spawnRecord) note(id string) {
	r.mu.Lock()
	r.answered[id] = true
	r.mu.Unlock()
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// awaitAll waits until the fake host has answered the Work of each of items. It waits on each change of the record, and
// fails nothing: a host that never answers is ended by the test binary's timeout.
func (r *spawnRecord) awaitAll(items []store.InboxItem) {
	for {
		r.mu.Lock()
		done := true
		for _, item := range items {
			if !r.answered[fmt.Sprint(item.ID)] {
				done = false
				break
			}
		}
		r.mu.Unlock()
		if done {
			return
		}
		<-r.changed
	}
}

// spawnClock is the timer of the grants broker. Each timer it is asked to arm is handed to armed, and none fires on its
// own, so a test fires the timer it waits on, once the start has answered READY.
type spawnClock struct {
	armed chan func()
}

// newSpawnClock returns a clock that has armed no timer.
func newSpawnClock() *spawnClock {
	return &spawnClock{armed: make(chan func(), 16)}
}

// After hands fire to armed, and returns the stop of the timer, which never fires.
func (c *spawnClock) After(_ time.Duration, fire func()) func() bool {
	select {
	case c.armed <- fire:
	default:
	}
	return func() bool { return true }
}

// spawnAnswer is the HostWork of the fake host: it answers each Work not ok, and records the id of each Work it
// answers, so no caller of the controller waits on a host that has not really answered.
type spawnAnswer struct {
	record *spawnRecord
}

// Answer records work's id and answers work not ok.
func (a *spawnAnswer) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	a.record.note(work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Ok: false, Detail: "synthetic answer"}
}

// Follow records work's id and answers work not ok, which no test here queues.
func (a *spawnAnswer) Follow(
	_ context.Context, work *fleetv1.Work,
	_ func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
) *fleetv1.Result {
	a.record.note(work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Ok: false, Detail: "synthetic answer"}
}

// spawnBeat is the clock of the fake host's Report. Its first wait ends at once, so the agent sends its first
// heartbeat, and each later wait never ends, so no second heartbeat is sent.
type spawnBeat struct {
	mu    sync.Mutex
	beats int
}

// After returns a channel that the first call's wait ends on at once, and that no later call's wait ends on.
func (b *spawnBeat) After(time.Duration) <-chan time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan time.Time, 1)
	if b.beats == 0 {
		ch <- time.Time{}
	}
	b.beats++
	return ch
}

// startSpawnAgent runs the fake host's agent, spawnRemote's Take and Report, through the relay of f, and returns the
// function that stops it. The agent takes each Work the controller queues for the host and answers it.
func startSpawnAgent(t *testing.T, f *spawnFixture) func() {
	t.Helper()
	cfg := fleetagent.Config{
		Host: spawnRemote, Fleet: relayFleetClient(f.relay, relaySecret, spawnRemoteIP), Panes: idlePanes{},
		Folders:  func() ([]string, []string) { return nil, nil },
		StateDir: t.TempDir(), Clock: idleClock{}, Logger: slog.New(slog.DiscardHandler),
		HostWork: &spawnAnswer{record: f.record},
	}
	// The host is heard by its first heartbeat, which Report sends on its clock, so Report's clock ends its first wait at
	// once and no later one. The controller then takes the host for a host that is not behind, and delivers it the Work.
	report := cfg
	report.Clock = &spawnBeat{}
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 2)
	go func() { errs <- fleetagent.Report(ctx, report) }()
	waittest.Until(t, nil, "the heartbeat of "+spawnRemote+" stored", func() bool {
		_, ok, err := f.store.HostReport(t.Context(), spawnRemote)
		return err == nil && ok
	})
	go func() { errs <- fleetagent.Take(ctx, cfg) }()
	return func() {
		cancel()
		for range 2 {
			if err := <-errs; err != nil {
				t.Errorf("agent %s: %v", spawnRemote, err)
			}
		}
	}
}

// runSpawnStart runs the start over f and checks the Work it queues for spawnRemote. After READY, afterReady runs, and
// before any Take the Work is queued, its host has taken none of it, and the start refused none. Once the fake host's
// agent takes and answers each of it, the fake host has recorded the id of each, its Result settles it, and the start
// ends cleanly.
func runSpawnStart(t *testing.T, f *spawnFixture, afterReady func()) {
	t.Helper()
	cancel, served := f.start(t)
	f.awaitReady(t, served)
	afterReady()

	var queued []store.InboxItem
	waittest.Until(t, nil, "the work of the start queued for "+spawnRemote, func() bool {
		if n := len(f.refused); n != 0 {
			t.Fatalf("the start refused %d host work of %s, want none", n, spawnRemote)
		}
		queued = spawnUnsettled(t, f.store)
		return len(queued) > 0
	})
	for _, item := range queued {
		if !item.Taken.IsZero() {
			t.Fatalf("work %d of %s was taken before any Take, want it queued", item.ID, spawnRemote)
		}
	}

	stop := startSpawnAgent(t, f)
	f.record.awaitAll(queued)
	waittest.Until(t, nil, "the answers of "+spawnRemote+" settled", func() bool {
		unsettled := spawnUnsettled(t, f.store)
		return !slices.ContainsFunc(queued, func(item store.InboxItem) bool {
			return slices.ContainsFunc(unsettled, func(open store.InboxItem) bool { return open.ID == item.ID })
		})
	})
	stop()

	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

// spawnGrantID is the id of the legacy grant that spawnSeedGrant stores.
const spawnGrantID = "spawn-grant"

// spawnQuiet is how long the ruled start is watched after READY for a replay. A replayed start would queue its ask or its
// decision at once, so nothing new in this window is the evidence that none came.
const spawnQuiet = 2 * time.Second

// spawnSeedGrant stores a legacy grant of spawnRemote whose client is a process of spawnRemote. A legacy grant of a host
// is watched by the unruled broker, which asks that host whether the client lives; the ruled start keeps it reserved.
func spawnSeedGrant(t *testing.T, st *store.Store) {
	t.Helper()
	pools := fmt.Sprintf(
		`[{"name":%q,"host":%q,"cap":1,"members":[%q],"wake":["/bin/true"],"wakeLimit":60000000000,`+
			`"status":["/bin/true"],"statusLimit":60000000000,"admit":["/bin/true"],"admitLimit":60000000000}]`,
		spawnPool, spawnRemote, spawnMember,
	)
	row := store.GrantRow{
		ID: spawnGrantID, Project: "spawn-project", Host: spawnRemote, ClientHost: spawnRemote, ClientPlaced: true,
		ClientPID: spawnClientPID, ClientStart: 1, Pools: pools,
		Members: []store.GrantMember{{Host: spawnRemote, Pool: spawnPool, Member: spawnMember}},
		Granted: time.Unix(spawnStamp, 0),
	}
	if err := st.AddGrant(t.Context(), row); err != nil {
		t.Fatalf("add the grant: %v", err)
	}
}

// spawnSeedDone stores a done notice of a pane of spawnRemote, and the host's heartbeat that holds the pane, so the
// notice restores with its judge, which reads the pane's directory through the host's files.
func spawnSeedDone(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	heartbeat := &fleetv1.Heartbeat{Panes: []*fleetv1.HostPane{{
		Pane: &orreryv1.Pane{
			Id: spawnPane, OrreryId: "spawn-pane-id", Session: "spawn-session", Cwd: spawnCwd,
			State: string(protocol.StateDone), Changed: spawnStamp - 10,
		},
	}}}
	raw, err := proto.Marshal(heartbeat)
	if err != nil {
		t.Fatalf("encode the heartbeat of %s: %v", spawnRemote, err)
	}
	if err := st.SaveHeartbeat(
		ctx, spawnRemote, time.Unix(spawnStamp-10, 0), raw, nil, time.Unix(spawnStamp, 0),
	); err != nil {
		t.Fatalf("save the heartbeat of %s: %v", spawnRemote, err)
	}
	transition := daemon.Transition{
		PaneID: spawnPane, Host: spawnRemote, From: protocol.StateWorking, To: protocol.StateDone, Cwd: spawnCwd,
	}
	row := store.NoticeRow{
		ID: 1, Host: spawnRemote, Pane: spawnPane, State: string(protocol.StateDone), Time: spawnStamp,
		Phase: "deciding", SourceKind: paneSourceKind, Source: sourceOf(t, transition),
	}
	if err := st.PutNotice(ctx, row); err != nil {
		t.Fatalf("put the done notice: %v", err)
	}
}

// spawnJournal returns the ruling journal of st as the restore reads it.
func spawnJournal(t *testing.T, st *store.Store) store.FleetRestore {
	t.Helper()
	state, err := st.RestoreFleet(t.Context())
	if err != nil {
		t.Fatalf("read the ruling journal: %v", err)
	}
	return state
}

// TestStartSpawnReachesHostGrantWatch checks a ruled start over a seeded legacy grant of a remote host. The start restores
// the grant before READY, with no remote check on the way: READY comes though spawnRemote runs no agent, the grant is still
// reserved in the journal, and the restore's durable reconcile reason is unacknowledged there. The ruled broker arms no
// grant watch and queues no ask for the host. Through spawnQuiet after READY the journal makes no new decision or claim,
// and the host is asked nothing, so the grant is not replayed.
func TestStartSpawnReachesHostGrantWatch(t *testing.T) {
	f := newSpawnFixture(t, spawnSeedGrant)
	cancel, served := f.start(t)
	f.awaitReady(t, served)
	if n := len(f.refused); n != 0 {
		t.Fatalf("the start refused %d host work of %s before READY, want none", n, spawnRemote)
	}
	if n := len(f.clock.armed); n != 0 {
		t.Fatalf("the ruled start armed %d grant watch timer(s), want none: a ruled grant asks no host", n)
	}
	if items := spawnUnsettled(t, f.store); len(items) != 0 {
		t.Fatalf("%d work of %s queued at READY, want none", len(items), spawnRemote)
	}

	state := spawnJournal(t, f.store)
	if !slices.ContainsFunc(state.Grants, func(row store.GrantRow) bool { return row.ID == spawnGrantID }) {
		t.Fatalf("the journal holds no grant %s at READY: the restore dropped it", spawnGrantID)
	}
	reconcile := slices.ContainsFunc(state.Pending, func(r fleet.Reason) bool {
		return r.Lane == fleet.Distress && r.Cause == "reconcile" && strings.Contains(r.Explanation, "do not replay")
	})
	if !reconcile {
		t.Fatalf("no unacknowledged reconcile reason in the journal at READY: pending %+v", state.Pending)
	}
	if len(state.Decisions) != 0 || len(state.Claims) != 0 || len(state.Finishes) != 0 {
		t.Fatalf("the restore left %d decision(s), %d claim(s) and %d finish(es), want none: nothing is replayed",
			len(state.Decisions), len(state.Claims), len(state.Finishes))
	}

	quiet := time.NewTimer(spawnQuiet)
	defer quiet.Stop()
	select {
	case <-quiet.C:
	case err := <-served:
		t.Fatalf("serve returned during the quiet window: %v", err)
	}
	after := spawnJournal(t, f.store)
	if len(after.Decisions) != 0 || len(after.Claims) != 0 || len(after.Finishes) != 0 {
		t.Fatalf("the journal gained %d decision(s), %d claim(s) and %d finish(es) after READY, want none",
			len(after.Decisions), len(after.Claims), len(after.Finishes))
	}
	if !slices.ContainsFunc(after.Grants, func(row store.GrantRow) bool { return row.ID == spawnGrantID }) {
		t.Fatalf("grant %s left the journal after READY: it is still reserved", spawnGrantID)
	}
	if items := spawnUnsettled(t, f.store); len(items) != 0 {
		t.Fatalf("%d work of %s queued after READY, want none: the grant was replayed", len(items), spawnRemote)
	}

	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

// TestStartSpawnReachesHostRouterNotice checks that a done notice of a remote pane, which the router restores in the
// start, asks its judge's file read of the pane's host. That read is queued for the host after READY and before any
// Take. It is not refused, and it completes once the host's agent takes and answers it.
func TestStartSpawnReachesHostRouterNotice(t *testing.T) {
	f := newSpawnFixture(t, spawnSeedDone)
	runSpawnStart(t, f, func() {})
}

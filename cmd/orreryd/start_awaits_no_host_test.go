package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/daemon"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Invented names and values only. The controller is nohostController, and nohostRemote is the remote host that the hosts
// file names at nohostRemoteIP. Its node never takes, so no Take of it is ever opened: every await of it that the start
// makes would wait forever if the start waited on it.
const (
	nohostController = "nohost-controller"
	nohostRemote     = "nohost-remote"
	nohostRemoteIP   = "127.0.0.3"
	nohostDir        = "/await/synthetic-dir"
	nohostStamp      = int64(1_800_000_000)
	nohostPane       = "%await"
	nohostDevice     = "nohost-device"
	nohostLogin      = "nohost-login"
	// nohostHangGuard ends a start that never signals READY. A passing run never reaches it.
	nohostHangGuard = 3 * time.Minute
)

// nohostFixture is orreryd's start over a store the test seeds, with the hosts file that names nohostRemote. Each await the
// Keeper refuses under the start context is counted in refused.
type nohostFixture struct {
	getenv func(string) string
	shell  string
	claude string
	socket string
	relay  string
	notify string
	ready  chan struct{}
	clock  *nohostClock

	mu      sync.Mutex
	refused []string
}

// newNohostFixture writes the hosts file of the fixture, opens the store that seed fills, and listens for the start's
// READY. The store is opened by the test before the start, so seed's rows are the rows the start restores.
func newNohostFixture(t *testing.T, seed func(*testing.T, *store.Store)) *nohostFixture {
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
		nohostController, nohostRemote, net.JoinHostPort(nohostRemoteIP, "1"),
	))
	st := openPaneStore(t, mustStorePath(t, getenv))
	seed(t, st)
	ready := make(chan struct{})
	notify := listenReady(t, root, ready)
	return &nohostFixture{
		getenv: getenv, shell: testShell(t), claude: testClaude(t),
		socket: filepath.Join(root, "orreryd.sock"), relay: relayFreeAddr(t), notify: notify, ready: ready,
		clock: &nohostClock{},
	}
}

// nohostClock is the clock of the nodes and holders that the start makes. Its timers do not fire until the test releases
// them, once it has checked the start: a wait that a timer bounds then ends, as it does on a clock that has run out. So
// shutdown is not held by a host that never answers, and nothing before the release is timed.
type nohostClock struct {
	mu       sync.Mutex
	released bool
	timers   []chan time.Time
}

// After returns a channel that receives once release has been called. A timer made after release receives at once.
func (c *nohostClock) After(time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if c.released {
		ch <- time.Time{}
		return ch
	}
	c.timers = append(c.timers, ch)
	return ch
}

// release fires every timer the clock has made, and each one made after it.
func (c *nohostClock) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.released = true
	for _, ch := range c.timers {
		ch <- time.Time{}
	}
	c.timers = nil
}

// refuse records one await the Keeper refused under the start context, as host and kind.
func (f *nohostFixture) refuse(host, kind string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused = append(f.refused, host+" "+kind)
}

// refusals returns the awaits the Keeper refused under the start context so far.
func (f *nohostFixture) refusals() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.refused...)
}

// start runs serve in-process, as orreryd runs its sessions, and returns the function that ends its context and the
// channel serve's error comes on. Its node timers never fire, and its refusals are counted by refuse.
func (f *nohostFixture) start(t *testing.T) (func(), <-chan error) {
	t.Helper()
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", f.shell, "--claude", f.claude,
		"--socket", f.socket, "--host", nohostController, "--judge-delay", "0s",
		"--relay-listen", f.relay, "--fleet-secret", relaySecretFile(t),
	}, f.getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.nodeClock = f.clock
	opts.notifySocket = f.notify
	opts.relayWhoIs = routingWhoIs{}
	opts.startAwait = f.refuse
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.DiscardHandler), f.getenv) }()
	return cancel, served
}

// nohostReady waits until the start sends READY=1. A start that returns first fails the test, and so does a start that
// never signals READY before the hang guard.
func (f *nohostFixture) nohostReady(t *testing.T, served <-chan error) {
	t.Helper()
	select {
	case <-f.ready:
	case err := <-served:
		t.Fatalf("serve returned before READY: %v", err)
	case <-time.After(nohostHangGuard):
		t.Fatalf("serve did not signal READY within %s", nohostHangGuard)
	}
}

// Invented ids of the rows nohostSeedEveryKind stores.
const (
	nohostEngineRemote     = "nohost-engine-remote"
	nohostEngineSecond     = "nohost-engine-second"
	nohostMessageSay       = "nohost-message-say"
	nohostMessageSaySecond = "nohost-message-say-second"
)

// nohostSeedEveryKind stores one row of each kind the start restores: working engine rows on the remote host, pending
// client messages, and a done notice of a remote pane.
func nohostSeedEveryKind(t *testing.T, st *store.Store) {
	t.Helper()
	nohostSeedSessions(t, st)
	nohostSeedMessages(t, st)
	nohostSeedDone(t, st)
}

// nohostSeedSessions stores two working sessions of the remote host.
func nohostSeedSessions(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: nohostEngineRemote, Dir: nohostDir, State: "working", Host: nohostRemote},
		store.EngineAdd{ID: nohostEngineSecond, Dir: nohostDir, State: "working", Host: nohostRemote},
	}, time.Unix(nohostStamp, 0)); err != nil {
		t.Fatalf("add the working engine rows on %s: %v", nohostRemote, err)
	}
}

// nohostSeedMessages stores two pending client messages of the device, one to each session of the remote host. Neither is told to the device.
func nohostSeedMessages(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := st.RegisterDevice(
		t.Context(),
		nohostDevice,
		nohostLogin,
		"web",
		"laptop",
		time.Unix(nohostStamp, 0),
	); err != nil {
		t.Fatalf("register device %s: %v", nohostDevice, err)
	}
	messages := []store.ClientMessage{
		{ID: nohostMessageSay, DeviceSeq: 1, Target: "session:" + nohostEngineRemote},
		{ID: nohostMessageSaySecond, DeviceSeq: 2, Target: "session:" + nohostEngineSecond},
	}
	for _, message := range messages {
		message.Device = nohostDevice
		message.Kind = "say"
		message.Body = []byte(`{"say":{"text":"synthetic words"}}`)
		message.Received = nohostStamp
		message.State = "sent"
		message.StateAt = nohostStamp
		message.Queued = true
		if _, _, err := st.StoreClientMessage(t.Context(), message); err != nil {
			t.Fatalf("store message %s: %v", message.ID, err)
		}
	}
}

// nohostSeedDone stores a done notice of a pane of nohostRemote, and the host's heartbeat that holds the pane, so the notice
// restores with its judge, which reads the pane's directory through the host's files.
func nohostSeedDone(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	heartbeat := &fleetv1.Heartbeat{Panes: []*fleetv1.HostPane{{
		Pane: &orreryv1.Pane{
			Id: nohostPane, OrreryId: "nohost-pane-id", Session: "nohost-session", Cwd: nohostDir,
			State: string(protocol.StateDone), Changed: nohostStamp - 10,
		},
	}}}
	raw, err := proto.Marshal(heartbeat)
	if err != nil {
		t.Fatalf("encode the heartbeat of %s: %v", nohostRemote, err)
	}
	if err := st.SaveHeartbeat(
		ctx, nohostRemote, time.Unix(nohostStamp-10, 0), raw, nil, time.Unix(nohostStamp, 0),
	); err != nil {
		t.Fatalf("save the heartbeat of %s: %v", nohostRemote, err)
	}
	transition := daemon.Transition{
		PaneID: nohostPane, Host: nohostRemote, From: protocol.StateWorking, To: protocol.StateDone, Cwd: nohostDir,
	}
	row := store.NoticeRow{
		ID: 1, Host: nohostRemote, Pane: nohostPane, State: string(protocol.StateDone), Time: nohostStamp,
		Phase: "deciding", SourceKind: paneSourceKind, Source: sourceOf(t, transition),
	}
	if err := st.PutNotice(ctx, row); err != nil {
		t.Fatalf("put the done notice: %v", err)
	}
}

// TestStartAwaitsNoHostReadyWithEveryRestorableKind checks that orreryd's start signals READY with every restorable kind
// stored and a remote host whose node never takes, and that the start awaits no host on the way: the Keeper refuses none
// of the awaits the start makes under its context.
func TestStartAwaitsNoHostReadyWithEveryRestorableKind(t *testing.T) {
	f := newNohostFixture(t, nohostSeedEveryKind)
	cancel, served := f.start(t)
	f.nohostReady(t, served)
	if got := f.refusals(); len(got) != 0 {
		t.Fatalf("the start awaited %d host(s) under its context before READY, want none: %v", len(got), got)
	}
	// The waits that the clock bounds end now, so shutdown is not held by a host that never answers.
	f.clock.release()
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

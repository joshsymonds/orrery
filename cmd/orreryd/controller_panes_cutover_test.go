package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/deskstream"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// cutoverEnv returns the getenv of a serve whose HOME is home, with state and config directories of the test's own.
func cutoverEnv(t *testing.T, home string) func(string) string {
	t.Helper()
	env := map[string]string{
		"HOME":            home,
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	return func(key string) string { return env[key] }
}

// deskWatch opens a WatchDesk stream on the session socket beside socket, which is how a desk reaches the desk hub. The
// stream ends with the test's context. Its first line is the hello, which the hub sends once the stream subscribes.
func deskWatch(t *testing.T, socket string) *connect.ServerStreamForClient[fleetv1.WatchDeskResponse] {
	t.Helper()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", protocol.SessionSocketPath(socket))
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	client := fleetv1connect.NewFleetClient(&http.Client{Transport: transport}, "http://fleet.invalid")
	stream, err := client.WatchDesk(t.Context(), connect.NewRequest(&fleetv1.WatchDeskRequest{}))
	if err != nil {
		t.Fatalf("WatchDesk: %v", err)
	}
	return stream
}

// cutoverServe runs serve with HOME set to home, on a daemon socket of the test's own, until the test ends. It waits until
// the session socket listens, and returns the daemon socket path serve was given. The test fails when serve returns an
// error.
func cutoverServe(t *testing.T, home string) string {
	t.Helper()
	return cutoverServeEnv(t, cutoverEnv(t, home), "")
}

// cutoverServeEnv runs serve as cutoverServe does, with getenv as its environment, and with host as the machine's host
// name in place of os.Hostname when it is not "".
func cutoverServeEnv(t *testing.T, getenv func(string) string, host string) string {
	t.Helper()
	pgtest.Seed(t, mustStorePath(t, getenv))
	socket := filepath.Join(t.TempDir(), "orreryd.sock")
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", "/bin/sh",
		"--socket", socket,
	}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.host = host
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.DiscardHandler), getenv) }()
	ended, result := waittest.Closed(served)
	t.Cleanup(func() {
		cancel()
		if err := <-result; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	waittest.Until(t, ended, "the session socket listens", func() bool { return sessionSocketUp(socket) })
	return socket
}

// sessionSocketUp reports whether the session socket beside socket accepts a connection.
func sessionSocketUp(socket string) bool {
	conn, err := net.Dial("unix", protocol.SessionSocketPath(socket))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// TestControllerRunsNodeSocketsNotBound checks that serve binds the session socket and neither the daemon socket nor
// the notices socket beside it: the controller's machine reaches orreryd through its node, and the desks through the
// node's notices socket.
func TestControllerRunsNodeSocketsNotBound(t *testing.T) {
	t.Parallel()
	socket := cutoverServe(t, t.TempDir())

	for _, path := range []string{socket, deskstream.SocketPath(socket)} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("socket %s: lstat = %v, want no socket: the controller's node owns it", path, err)
		}
	}
	conn, err := net.Dial("unix", protocol.SessionSocketPath(socket))
	if err != nil {
		t.Fatalf("dial the session socket: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Errorf("close the session socket: %v", err)
	}
}

// TestControllerPanesThroughNodeNoLocalTmux checks that serve runs no pane watch of its own, so no pane of the
// controller's machine reaches the router except through its node's reports. serve makes no session registry under HOME,
// and the node's report of a waiting pane, given to the Keeper under the controller's name, reaches the router as that
// pane's notice.
func TestControllerPanesThroughNodeNoLocalTmux(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cutoverServe(t, home)
	if _, err := os.Lstat(filepath.Join(home, ".claude", "sessions")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("session registry under HOME: lstat = %v, want none: serve runs no pane watch", err)
	}

	ctx := t.Context()
	f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
	f.subscribe()
	hub := noticeHostRelay(f)
	noHosts := func(string) string { return "" }
	keeper, err := newHostKeeper(ctx, f.store, hub, f.clock.Now, slog.New(slog.DiscardHandler), noHosts)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}

	if _, err := keeper.Report(ctx, noticeHostController, waitingPaneReport(noticeHostController)); err != nil {
		t.Fatalf("Report of the controller's node: %v", err)
	}
	hub.router.Wait()
	key := notice.Key{Pane: noticeHostPane, Host: noticeHostController}
	f.clock.check(t,
		[]route.Line{viewLine(key, noticeHostStart, route.Inbox, reasonRaised)},
		[]deskstream.Notice{waitingDesk(noticeHostController)})
	ids := f.openAlertIDs(store.NoticeHistoryKey(key))
	if len(ids) != 1 {
		t.Fatalf("open alerts of the controller's pane = %v, want one", ids)
	}
	f.wantQueuedOnce(ids[0])
	wantPublished(t, f, waitingPush(noticeHostController))
}

// TestPaneNoticesEveryHostOnePath checks that a pane transition to done, reported by the controller's node and by another
// host, each reaches the router through the one path, keyed by its host: each runs its own closure check, each keeps its
// own done view, which holds its notice, and a seen mark of one host's pane ends that host's notice alone.
func TestPaneNoticesEveryHostOnePath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
	f.subscribe()
	hub := noticeHostRelay(f)
	caller := &closureCaller{reply: json.RawMessage(closureReply)}
	writer := &closureWriter{}
	var verdicts verdictStore = writer
	hub.closures = closurejudge.New(caller, nil)
	hub.verdicts.Store(&verdicts)
	hosts := []string{noticeHostController, noticeHostA}
	files := map[string]*everyHostFiles{}
	routing := hostexec.Map{}
	for _, host := range hosts {
		files[host] = &everyHostFiles{}
		routing[host] = files[host]
	}
	hub.hostFiles.set(routing)

	for _, host := range hosts {
		event := remoteEvent(host, protocol.StateWorking, protocol.StateDone)
		event.Pane.Fields.Changed = closureChanged
		event.Transition.Transcript = everyHostPath
		event.Transition.LastMessage = closureFinal
		event.Transition.Viewed = true
		hub.observeRemote(ctx, host, event)
	}
	hub.closing.Wait()
	hub.router.Wait()

	for _, host := range hosts {
		if got := files[host].readPaths(); len(got) != 1 || got[0] != everyHostPath {
			t.Errorf("transcript reads through %s's files = %q, want its transcript once", host, got)
		}
	}
	sessions := map[string]int{}
	for _, write := range writer.writes {
		sessions[write.verdict.Session]++
	}
	for _, host := range hosts {
		if n := sessions["synthetic-id-"+host]; n != 1 {
			t.Errorf("closure verdicts stored under %s's pane = %d, want 1", host, n)
		}
	}
	wantDesk(t, f.clock)
	f.wantPublishes()
	if got := f.clock.activeTimers(route.WatchRecheck); got != len(hosts) {
		t.Fatalf("watch rechecks waiting = %d, want %d: each host's done is held by its view", got, len(hosts))
	}

	hub.router.Seen(ctx, notice.Key{Pane: noticeHostPane, Host: noticeHostController}, f.clock.Now().Unix())
	hub.router.Wait()
	if got := f.clock.activeTimers(route.WatchRecheck); got != 1 {
		t.Errorf("watch rechecks waiting after the controller's seen = %d, want 1: %s's done alone", got, noticeHostA)
	}
}

// TestControllerPanesThroughNodeTidyWaitsForSessions checks that the tidy takes no tick, so runs no store prune, until
// the start has succeeded. A stored engine session past the retention cutoff survives a tick offered while reconcile is
// held, and the first tick after the sessions have started prunes it, since no engine session is live. The test waits
// only on signals: reconcile's hold, the READY=1 that follows the start, and the tidy's takes of its ticks.
func TestControllerPanesThroughNodeTidyWaitsForSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	getenv := cutoverEnv(t, t.TempDir())
	storePath, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, storePath)
	// The session's only event is from 2023, which is past the retention cutoff of any tidy the test runs.
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "engine-stale", Dir: "/work", State: "idle"},
	}, time.Unix(1_700_000_000, 0)); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	notify := filepath.Join(t.TempDir(), "notify.sock")
	ready, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: notify, Net: "unixgram"})
	if err != nil {
		t.Fatalf("listen notify socket: %v", err)
	}
	t.Cleanup(func() {
		if err := ready.Close(); err != nil {
			t.Errorf("close notify socket: %v", err)
		}
	})

	socket := filepath.Join(t.TempDir(), "orreryd.sock")
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", "/bin/sh",
		"--socket", socket,
	}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.notifySocket = notify
	ticks := make(chan time.Time)
	opts.tidyTicks = ticks
	held := make(chan struct{})
	release := make(chan struct{})
	opts.holdReconcile = func(serveCtx context.Context) {
		close(held)
		select {
		case <-release:
		case <-serveCtx.Done():
		}
	}

	serveCtx, cancel := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() { served <- serve(serveCtx, opts, slog.New(slog.DiscardHandler), getenv) }()
	ended, result := waittest.Closed(served)
	t.Cleanup(func() {
		cancel()
		if err := <-result; err != nil {
			t.Errorf("serve: %v", err)
		}
	})

	select {
	case <-held:
	case <-ended:
		t.Fatal("serve returned before reconcile was held")
	}
	// The tidy must not take a tick while reconcile is held, and the stored session must still be there.
	select {
	case ticks <- time.Time{}:
		t.Fatal("the tidy took a tick while reconcile was held, before the sessions had started")
	default:
	}
	if _, err := st.EngineSession(ctx, "engine-stale"); err != nil {
		t.Fatalf("engine session while reconcile is held: %v", err)
	}

	close(release)
	readied := make(chan error, 1)
	go func() {
		_, _, err := ready.ReadFromUnix(make([]byte, 64))
		readied <- err
	}()
	select {
	case err := <-readied:
		if err != nil {
			t.Fatalf("read READY=1: %v", err)
		}
	case <-ended:
		t.Fatal("serve returned before READY=1")
	}
	if _, err := st.EngineSession(ctx, "engine-stale"); err != nil {
		t.Fatalf("engine session after the start, before any tick: %v", err)
	}

	// The tidy takes a tick only after it has pruned for the one before, so the second send returns once the first
	// tick's prune has run.
	ticks <- time.Time{}
	ticks <- time.Time{}
	if _, err := st.EngineSession(ctx, "engine-stale"); !errors.Is(err, store.ErrNoEngineSession) {
		t.Fatalf("engine session after a tick: err = %v, want it pruned: no engine session is live", err)
	}
}

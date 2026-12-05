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

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/deskstream"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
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
	getenv := cutoverEnv(t, home)
	socket := filepath.Join(t.TempDir(), "orreryd.sock")
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", "/bin/sh",
		"--socket", socket,
	}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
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
	sinks := newPaneSinks(noticeHostStart, true)
	sender := &recordSender{}
	notices := notice.New(noticeHostController, sender, sinks.Now, slog.New(slog.DiscardHandler))
	hub := newNoticeHostRelay(t, sinks, notices)
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	noHosts := func(string) string { return "" }
	keeper, err := newHostKeeper(ctx, st, hub, sinks.Now, slog.New(slog.DiscardHandler), noHosts)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}

	if _, err := keeper.Report(ctx, noticeHostController, waitingPaneReport(noticeHostController)); err != nil {
		t.Fatalf("Report of the controller's node: %v", err)
	}
	hub.router.Wait()
	wantDesk(t, sinks, waitingDesk(noticeHostController))
	if got := sinks.activeTimers(route.Escalation); got != 1 {
		t.Errorf("escalations waiting = %d, want 1: the controller's pane notice is held", got)
	}
}

// TestPaneNoticesEveryHostOnePath checks that a pane transition to done, reported by the controller's node and by another
// host, each reaches the router through the one path, keyed by its host: each runs its own closure check, each keeps its
// own done view, which holds its notice, and a seen mark of one host's pane ends that host's notice alone.
func TestPaneNoticesEveryHostOnePath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sinks := newPaneSinks(noticeHostStart, true)
	sender := &recordSender{}
	notices := notice.New(noticeHostController, sender, sinks.Now, slog.New(slog.DiscardHandler))
	hub := newNoticeHostRelay(t, sinks, notices)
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
	wantDesk(t, sinks)
	if got := sinks.activeTimers(route.WatchRecheck); got != len(hosts) {
		t.Fatalf("watch rechecks waiting = %d, want %d: each host's done is held by its view", got, len(hosts))
	}

	hub.router.Seen(ctx, notice.Key{Pane: noticeHostPane, Host: noticeHostController}, sinks.Now().Unix())
	hub.router.Wait()
	if got := sinks.activeTimers(route.WatchRecheck); got != 1 {
		t.Errorf("watch rechecks waiting after the controller's seen = %d, want 1: %s's done alone", got, noticeHostA)
	}
}

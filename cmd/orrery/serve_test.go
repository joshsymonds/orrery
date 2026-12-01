package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/exectest"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/tmuxtest"
	"github.com/joshsymonds/orrery/internal/webui"
)

const (
	serveTestLogin = "user@example.test"
	serveTestEvent = "orrery-1"
)

// serveLoginTransport sends each request with the login and client headers the guard requires.
type serveLoginTransport struct {
	base http.RoundTripper
}

// RoundTrip sends a copy of req with the guard headers set.
func (t serveLoginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(server.HeaderLogin, serveTestLogin)
	clone.Header.Set(server.HeaderClient, "synthetic-client")
	return t.base.RoundTrip(clone)
}

// TestServeEndsOpenStreamAtShutdown runs the serve loop on an ephemeral loopback listener over a store that holds
// events. A Watch stream opened after the cursor receives its first message. Canceling the serve context must end
// the stream with Unavailable, and the serve loop must return nil well within serveShutdownTimeout.
func TestServeEndsOpenStreamAtShutdown(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, dbPath)
	writer, err := store.Open(ctx, dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})
	at := time.Unix(1_700_000_000, 0)
	if err := writer.SyncServer(ctx, "", "-L a", []store.Pane{{ID: serveTestEvent, Pane: "%1"}}, at); err != nil {
		t.Fatalf("SyncServer: %v", err)
	}
	busy := store.Pane{ID: serveTestEvent, Pane: "%1", Fields: store.Fields{State: "busy"}}
	if err := writer.SyncPane(ctx, "-L a", busy, at); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}

	tmux, err := tmuxctl.New(tmuxctl.Server{Name: "orrery-serve-test-unstarted"})
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	pushStore, err := push.NewStore(filepath.Join(t.TempDir(), "push.json"), []string{push.DefaultPushHost})
	if err != nil {
		t.Fatalf("push.NewStore: %v", err)
	}
	shutdown := make(chan struct{})
	handler, err := server.New(server.Config{
		Logins:   []string{serveTestLogin},
		Tmux:     tmux,
		Push:     pushStore,
		Sessions: store.NewReader(dbPath),
		Shutdown: shutdown,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}

	serveCtx, cancelServe := context.WithCancel(ctx)
	serveDone := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = serveUntilDone(serveCtx, ln, handler, shutdown)
		close(serveDone)
	}()
	t.Cleanup(func() {
		cancelServe()
		<-serveDone
	})

	events := orreryv1connect.NewEventsClient(&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}},
		"http://"+ln.Addr().String())
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream, err := events.Watch(streamCtx, connect.NewRequest(&orreryv1.WatchRequest{After: 0}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	first := make(chan struct{}, 1)
	streamDone := make(chan error, 1)
	go func() {
		signaled := false
		for stream.Receive() {
			if !signaled {
				first <- struct{}{}
				signaled = true
			}
		}
		streamDone <- stream.Err()
	}()
	<-first

	cancelServe()
	<-serveDone
	if serveErr != nil {
		t.Fatalf("serve returned %v, want nil", serveErr)
	}

	err = <-streamDone
	if got := connect.CodeOf(err); got != connect.CodeUnavailable {
		t.Fatalf("stream ended with code %v (%v), want %v", got, err, connect.CodeUnavailable)
	}
}

// servePickerHandler serves the API for the tmux client tmux with picker as its Picker, behind the guard headers the
// test transport sends, and returns the server's URL.
func servePickerHandler(t *testing.T, tmux *tmuxctl.Client, picker func() (open.Config, error)) string {
	t.Helper()
	pushStore, err := push.NewStore(filepath.Join(t.TempDir(), "push.json"), []string{push.DefaultPushHost})
	if err != nil {
		t.Fatalf("push.NewStore: %v", err)
	}
	handler, err := server.New(server.Config{
		Logins: []string{serveTestLogin},
		Tmux:   tmux,
		Push:   pushStore,
		Picker: picker,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// writeServeFakeBinary installs an executable named name in dir.
func writeServeFakeBinary(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	exectest.WriteFile(t, path, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	return path
}

// TestBarePathServeAskAnswersMissingClaude runs serve's picker with nothing on PATH. server.New accepts the picker,
// and an ask through the guard answers 502 with a body naming the missing claude.
func TestBarePathServeAskAnswersMissingClaude(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	tmux, err := tmuxctl.New(tmuxctl.Server{Name: "orrery-serve-test-unstarted"})
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	getenv := func(key string) string { return map[string]string{"HOME": t.TempDir()}[key] }
	baseURL := servePickerHandler(t, tmux, servePickerConfig(tmux, getenv))

	picker := orreryv1connect.NewPickerClient(
		&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}}, baseURL)
	ctx := t.Context()
	_, err = picker.Ask(ctx, connect.NewRequest(&orreryv1.AskRequest{Text: "example"}))
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("Picker.Ask code = %v, want unavailable (err %v)", connect.CodeOf(err), err)
	}
	if !strings.Contains(err.Error(), "claude") {
		t.Fatalf("Picker.Ask error = %v, want it to name claude", err)
	}
}

// TestBarePathServeConfigResolvesClaude runs serve's picker with only a fake claude on PATH. The config carries
// claude's absolute path, serve's tmux client, the reader of orreryd's store, and the default root $HOME/Personal.
func TestBarePathServeConfigResolvesClaude(t *testing.T) {
	bin := t.TempDir()
	claude := writeServeFakeBinary(t, bin, "claude")
	t.Setenv("PATH", bin)
	home := t.TempDir()
	tmux, err := tmuxctl.New(tmuxctl.Server{Name: "orrery-serve-test-unstarted"})
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	getenv := func(key string) string { return map[string]string{"HOME": home}[key] }

	cfg, err := servePickerConfig(tmux, getenv)()
	if err != nil {
		t.Fatalf("picker: %v", err)
	}
	if cfg.Claude != claude {
		t.Errorf("Claude = %q, want %q", cfg.Claude, claude)
	}
	if cfg.Tmux != tmux {
		t.Errorf("Tmux is not serve's tmux client")
	}
	if cfg.Store == nil {
		t.Errorf("Store is nil, want the reader of orreryd's store")
	}
	if want := filepath.Join(home, "Personal"); cfg.Root != want {
		t.Errorf("Root = %q, want %q", cfg.Root, want)
	}
}

// TestServeAnswersPageAtRoot runs orrery serve through runServe on a free loopback port. GET / with the allowed login
// and no client header answers the embedded page, with the page's CSP and nosniff headers, and the page's bytes.
func TestServeAnswersPageAtRoot(t *testing.T) {
	state := t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	opts := globals{server: tmuxctl.Server{Name: "orrery-serve-test-unstarted"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, addr := serveStart(ctx, t, opts, getenv, "--allow-login", serveTestLogin)

	var resp *http.Response
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for resp == nil {
		select {
		case err := <-done:
			t.Fatalf("runServe returned before serving: %v", err)
		case <-ticker.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set(server.HeaderLogin, serveTestLogin)
		if next, err := http.DefaultClient.Do(req); err == nil {
			resp = next
		}
	}
	body, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Errorf("close body: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /: status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'self'; frame-ancestors 'none'" {
		t.Fatalf("GET /: Content-Security-Policy = %q, want the page CSP", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("GET /: X-Content-Type-Options = %q, want nosniff", got)
	}
	want, err := fs.ReadFile(webui.FS(), "index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	if string(body) != string(want) {
		t.Fatalf("GET /: body = %q, want the embedded index.html %q", body, want)
	}

	cancel()
	err = <-done
	if err != nil {
		t.Fatalf("runServe returned %v, want nil", err)
	}
}

// TestServeReportsInputToDaemon runs orrery serve through runServe with a daemon socket a test listener holds. A
// Presence.Report through the login guard sends one input report to the daemon, dated at the serve clock's now.
func TestServeReportsInputToDaemon(t *testing.T) {
	daemon, ln := listenDaemon(t)
	got := receiveFrame(ln)
	state := t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	opts := globals{server: tmuxctl.Server{Name: "orrery-serve-test-unstarted"}, daemonSocket: daemon}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, addr := serveStart(ctx, t, opts, getenv, "--allow-login", serveTestLogin)

	presence := orreryv1connect.NewPresenceClient(
		&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}}, "http://"+addr)
	var before, after int64
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for after == 0 {
		select {
		case err := <-done:
			t.Fatalf("runServe returned before serving: %v", err)
		case <-ticker.C:
		}
		callCtx := ctx
		before = time.Now().Unix()
		_, err := presence.Report(callCtx, connect.NewRequest(&orreryv1.PresenceReportRequest{}))
		if err == nil {
			after = time.Now().Unix()
		}
	}

	result := <-got
	if result.err != nil {
		t.Fatalf("read frame: %v", result.err)
	}
	if result.frame.Input < before || result.frame.Input > after {
		t.Fatalf("frame Input = %d, want a unix second in [%d, %d]", result.frame.Input, before, after)
	}
	want := protocol.HookFrame{Input: result.frame.Input}
	if !reflect.DeepEqual(result.frame, want) {
		t.Fatalf("frame = %+v, want only Input set", result.frame)
	}

	cancel()
	err := <-done
	if err != nil {
		t.Fatalf("runServe returned %v, want nil", err)
	}
}

// TestServeReportsViewingKeyWithInput runs orrery serve through runServe with a daemon socket a test listener holds.
// One Presence.Report that names the pane the page views sends one input report that carries that pane. serveStart
// returns once serve listens, so the test makes that one call and no poll. The test does not read the wall clock: the
// input time is the serve clock's now, which the server and orreryd tests pin on a synthetic clock, so here it is only
// checked to be dated.
func TestServeReportsViewingKeyWithInput(t *testing.T) {
	daemon, ln := listenDaemon(t)
	got := receiveFrame(ln)
	state := t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	opts := globals{server: tmuxctl.Server{Name: "orrery-serve-test-unstarted"}, daemonSocket: daemon}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, addr := serveStart(ctx, t, opts, getenv, "--allow-login", serveTestLogin)

	presence := orreryv1connect.NewPresenceClient(
		&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}}, "http://"+addr)
	req := &orreryv1.PresenceReportRequest{
		Viewing: &orreryv1.PresenceReportRequest_ViewingPane{ViewingPane: servePane},
	}
	if _, err := presence.Report(ctx, connect.NewRequest(req)); err != nil {
		t.Fatalf("Presence.Report: %v", err)
	}

	result := <-got
	if result.err != nil {
		t.Fatalf("read frame: %v", result.err)
	}
	if result.frame.Input <= 0 {
		t.Fatalf("frame Input = %d, want the serve clock's unix second", result.frame.Input)
	}
	want := protocol.HookFrame{Input: result.frame.Input, View: protocol.ViewKey{Pane: servePane}}
	if !reflect.DeepEqual(result.frame, want) {
		t.Fatalf("frame = %+v, want %+v", result.frame, want)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runServe returned %v, want nil", err)
	}
}

// serveTestRead is the synthetic read time, in unix seconds, the read reporter tests send.
const serveTestRead int64 = 1_700_000_001

// serveTestInput is the synthetic input time, in unix seconds, the input reporter tests send.
const serveTestInput int64 = 1_700_000_002

// servePane is the synthetic pane the read reporter tests name.
const servePane = "%7"

// requireNoQueuedConn fails the test when a connection is queued on ln. A reporter returns after its write, so a second
// connection it made would already be queued: one accept that does not wait finds it, and no time passes for it.
func requireNoQueuedConn(t *testing.T, ln *net.UnixListener, want string) {
	t.Helper()
	raw, err := ln.SyscallConn()
	if err != nil {
		t.Fatalf("raw daemon listener: %v", err)
	}
	var acceptErr error
	if err := raw.Control(func(fd uintptr) {
		var conn int
		conn, _, acceptErr = unix.Accept4(int(fd), unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC)
		if acceptErr == nil {
			_ = unix.Close(conn)
		}
	}); err != nil {
		t.Fatalf("control daemon listener: %v", err)
	}
	if acceptErr == nil {
		t.Fatalf("daemon received a second connection, want exactly one %s", want)
	}
	if !errors.Is(acceptErr, unix.EAGAIN) {
		t.Fatalf("accept on the daemon listener: %v", acceptErr)
	}
}

// serveReceived is one frame a test daemon read, or the error that stopped the read.
type serveReceived struct {
	frame protocol.HookFrame
	err   error
}

// serveNoEnv is a getenv that sets nothing, so no daemon socket resolves from the environment.
func serveNoEnv(string) string { return "" }

// listenDaemon listens on a fresh unix socket that stands in for orreryd, and returns its path and listener.
func listenDaemon(t *testing.T) (string, *net.UnixListener) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatalf("listen %s: %v", path, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return path, ln
}

// receiveFrame accepts one connection on ln and reads its frame in the background. The result arrives on the
// returned channel.
func receiveFrame(ln net.Listener) <-chan serveReceived {
	got := make(chan serveReceived, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			got <- serveReceived{err: err}
			return
		}
		defer func() { _ = conn.Close() }()
		frame, err := protocol.ReadFrame(conn)
		got <- serveReceived{frame: frame, err: err}
	}()
	return got
}

// TestReadReporterSendsOneReadReport runs the reporter against a daemon socket a test listener holds. It sends one
// read report that names the pane and the read time, and no second connection follows.
func TestReadReporterSendsOneReadReport(t *testing.T) {
	path, ln := listenDaemon(t)
	got := receiveFrame(ln)

	report := readReporter(path, serveNoEnv)
	if report == nil {
		t.Fatal("readReporter returned nil for a resolvable socket, want a reporter")
	}
	report(servePane, serveTestRead)

	result := <-got
	if result.err != nil {
		t.Fatalf("read frame: %v", result.err)
	}
	want := protocol.HookFrame{TmuxPane: servePane, Read: serveTestRead}
	if !reflect.DeepEqual(result.frame, want) {
		t.Fatalf("frame = %+v, want %+v", result.frame, want)
	}

	requireNoQueuedConn(t, ln, "read report")
}

// TestReadReporterNilWithoutSocket leaves the reporter nil when neither the flag nor the environment names a socket.
func TestReadReporterNilWithoutSocket(t *testing.T) {
	if report := readReporter("", serveNoEnv); report != nil {
		t.Fatal("readReporter returned a reporter with no daemon socket, want nil")
	}
}

// TestReadReporterFailureWritesStderr points the reporter at a socket whose directory is a regular file. The dial fails
// for a reason other than absence, so the reporter returns normally and writes the error to the writer readReporter
// gives standard error.
func TestReadReporterFailureWritesStderr(t *testing.T) {
	// A regular file in place of the socket's directory makes the dial fail with ENOTDIR.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	capturePath := filepath.Join(t.TempDir(), "stderr")
	capture, err := os.Create(capturePath)
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	t.Cleanup(func() {
		if err := capture.Close(); err != nil {
			t.Errorf("close stderr capture: %v", err)
		}
	})
	report := readReporterTo(filepath.Join(blocker, "orreryd.sock"), serveNoEnv, capture)
	if report == nil {
		t.Fatal("readReporterTo returned nil for a resolvable socket, want a reporter")
	}

	report(servePane, serveTestRead)

	out, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	const prefix = "orrery serve: report read: "
	if !strings.HasPrefix(string(out), prefix) || !strings.HasSuffix(string(out), "\n") {
		t.Fatalf("stderr = %q, want one line starting %q", out, prefix)
	}
}

// TestInputReporterSendsOneInputReport runs the reporter against a daemon socket a test listener holds. It sends one
// input report that names the input time and no pane, and no second connection follows.
func TestInputReporterSendsOneInputReport(t *testing.T) {
	path, ln := listenDaemon(t)
	got := receiveFrame(ln)

	report := inputReporter(path, serveNoEnv)
	if report == nil {
		t.Fatal("inputReporter returned nil for a resolvable socket, want a reporter")
	}
	report(serveTestInput, protocol.ViewKey{})

	result := <-got
	if result.err != nil {
		t.Fatalf("read frame: %v", result.err)
	}
	want := protocol.HookFrame{Input: serveTestInput}
	if !reflect.DeepEqual(result.frame, want) {
		t.Fatalf("frame = %+v, want %+v", result.frame, want)
	}

	requireNoQueuedConn(t, ln, "input report")
}

// TestInputReporterNilWithoutSocket leaves the reporter nil when neither the flag nor the environment names a socket.
func TestInputReporterNilWithoutSocket(t *testing.T) {
	if report := inputReporter("", serveNoEnv); report != nil {
		t.Fatal("inputReporter returned a reporter with no daemon socket, want nil")
	}
}

// TestInputReporterFailureWritesStderr points the reporter at a socket whose directory is a regular file. The dial fails
// for a reason other than absence, so the reporter returns normally and writes the error to the writer inputReporter
// gives standard error.
func TestInputReporterFailureWritesStderr(t *testing.T) {
	// A regular file in place of the socket's directory makes the dial fail with ENOTDIR.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	capturePath := filepath.Join(t.TempDir(), "stderr")
	capture, err := os.Create(capturePath)
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	t.Cleanup(func() {
		if err := capture.Close(); err != nil {
			t.Errorf("close stderr capture: %v", err)
		}
	})
	report := inputReporterTo(filepath.Join(blocker, "orreryd.sock"), serveNoEnv, capture)
	if report == nil {
		t.Fatal("inputReporterTo returned nil for a resolvable socket, want a reporter")
	}

	report(serveTestInput, protocol.ViewKey{})

	out, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	const prefix = "orrery serve: report input: "
	if !strings.HasPrefix(string(out), prefix) || !strings.HasSuffix(string(out), "\n") {
		t.Fatalf("stderr = %q, want one line starting %q", out, prefix)
	}
}

// serveNewTmux returns a unique private tmux server and kills it at cleanup.
func serveNewTmux(t *testing.T) tmuxctl.Server {
	t.Helper()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random server name: %v", err)
	}
	tmuxServer := tmuxctl.Server{Name: fmt.Sprintf("orrery-serve-read-%d-%x", os.Getpid(), suffix)}
	t.Cleanup(func() {
		if err := tmuxtest.Stop(t, tmuxServer); err != nil {
			t.Errorf("kill-server: %v", err)
		}
	})
	return tmuxServer
}

// serveStartPane starts a detached session on tmuxServer and returns the ID of its one pane.
func serveStartPane(t *testing.T, tmuxServer tmuxctl.Server) string {
	t.Helper()
	client, err := tmuxctl.New(tmuxServer)
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	if _, err := client.Run(t.Context(), "-f", "/dev/null", "new-session", "-d", "-s", "serve",
		"-c", t.TempDir(), "sleep 300"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	out, err := client.Run(t.Context(), "list-panes", "-t", "serve", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes: %v", err)
	}
	return strings.TrimSpace(out)
}

// TestServeReportsPaneReadToDaemon runs orrery serve through runServe against a live tmux pane and a test daemon
// socket. A Panes.Screen read of the pane answers the phone and sends one read report naming the pane and the time of
// the read.
func TestServeReportsPaneReadToDaemon(t *testing.T) {
	// tmux prints the list-panes field separator as "_" without a UTF-8 locale, as in the nix build sandbox, and
	// serve's pane check then fails. The tmux server and clients this test starts inherit this locale.
	t.Setenv("LC_ALL", "C.UTF-8")
	tmuxServer := serveNewTmux(t)
	pane := serveStartPane(t, tmuxServer)
	daemonSocket, daemon := listenDaemon(t)
	got := receiveFrame(daemon)

	state := t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	opts := globals{server: tmuxServer, daemonSocket: daemonSocket}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, addr := serveStart(ctx, t, opts, getenv, "--allow-login", serveTestLogin)

	panes := orreryv1connect.NewPanesClient(
		&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}}, "http://"+addr)
	screen := connect.NewRequest(&orreryv1.ScreenRequest{Pane: pane})
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	before := time.Now().Unix()
	for {
		_, err := panes.Screen(ctx, screen)
		if err == nil {
			break
		}
		select {
		case serveErr := <-done:
			t.Fatalf("runServe returned before serving: %v", serveErr)
		case <-ticker.C:
		}
	}
	after := time.Now().Unix()

	result := <-got
	if result.err != nil {
		t.Fatalf("read frame: %v", result.err)
	}
	if result.frame.TmuxPane != pane {
		t.Fatalf("read report pane = %q, want %q", result.frame.TmuxPane, pane)
	}
	if result.frame.Read < before || result.frame.Read > after {
		t.Fatalf("read report time = %d, want within [%d, %d]", result.frame.Read, before, after)
	}

	cancel()
	err := <-done
	if err != nil {
		t.Fatalf("runServe returned %v, want nil", err)
	}
}

// servePools is an in-process orreryd Pools for the serve test. Each call records its name and member, and Status
// answers with status.
type servePools struct {
	enginev1connect.UnimplementedPoolsHandler

	status *enginev1.PoolsStatusResponse
	mu     sync.Mutex
	calls  []string
}

// record appends call to the calls the fake has received.
func (f *servePools) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// received returns the calls the fake has received, in order.
func (f *servePools) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Status implements enginev1connect.PoolsHandler.
func (f *servePools) Status(
	_ context.Context,
	_ *connect.Request[enginev1.PoolsStatusRequest],
) (*connect.Response[enginev1.PoolsStatusResponse], error) {
	f.record("Status")
	return connect.NewResponse(f.status), nil
}

// Hold implements enginev1connect.PoolsHandler.
func (f *servePools) Hold(
	_ context.Context,
	req *connect.Request[enginev1.PoolsHoldRequest],
) (*connect.Response[enginev1.PoolsHoldResponse], error) {
	f.record("Hold " + req.Msg.GetMember())
	return connect.NewResponse(&enginev1.PoolsHoldResponse{}), nil
}

// Free implements enginev1connect.PoolsHandler.
func (f *servePools) Free(
	_ context.Context,
	req *connect.Request[enginev1.PoolsFreeRequest],
) (*connect.Response[enginev1.PoolsFreeResponse], error) {
	f.record("Free " + req.Msg.GetMember())
	return connect.NewResponse(&enginev1.PoolsFreeResponse{}), nil
}

// serveNotices is a fake orreryd Notices. It records the key of each Seen and answers each with no fields. Watch comes
// from the embedded UnimplementedNoticesHandler, since serve's forwarding test does not open it.
type serveNotices struct {
	enginev1connect.UnimplementedNoticesHandler
	mu   sync.Mutex
	seen []*enginev1.NoticeKey
}

// Seen implements enginev1connect.NoticesHandler.
func (f *serveNotices) Seen(
	_ context.Context,
	req *connect.Request[enginev1.NoticesSeenRequest],
) (*connect.Response[enginev1.NoticesSeenResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, req.Msg.GetKey())
	return connect.NewResponse(&enginev1.NoticesSeenResponse{}), nil
}

// keys returns the keys the fake has received, in order.
func (f *serveNotices) keys() []*enginev1.NoticeKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

// serveSessionSocket serves the handlers register mounts on the session socket beside a daemon socket in a temporary
// directory. It returns the daemon socket path that `--socket` names. The server is closed at cleanup.
func serveSessionSocket(t *testing.T, register func(mux *http.ServeMux)) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.Listen("unix", protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	mux := http.NewServeMux()
	register(mux)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close session server: %v", err)
		}
	})
	return daemon
}

// serveFakePools serves fake as Pools on the session socket beside a daemon socket in a temporary directory. It
// returns the daemon socket path that `--socket` names.
func serveFakePools(t *testing.T, fake *servePools) string {
	t.Helper()
	return serveSessionSocket(t, func(mux *http.ServeMux) {
		path, handler := enginev1connect.NewPoolsHandler(fake)
		mux.Handle(path, handler)
	})
}

// serveFakeNotices serves fake as Notices on the session socket beside a daemon socket in a temporary directory. It
// returns the daemon socket path that `--socket` names.
func serveFakeNotices(t *testing.T, fake *serveNotices) string {
	t.Helper()
	return serveSessionSocket(t, func(mux *http.ServeMux) {
		path, handler := enginev1connect.NewNoticesHandler(fake)
		mux.Handle(path, handler)
	})
}

// serveLines is runServe's stderr: it keeps what serve writes and wakes a waiter on each write.
type serveLines struct {
	mu    sync.Mutex
	buf   strings.Builder
	wrote chan struct{}
}

// Write appends p and wakes a waiter.
func (l *serveLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	n, err := l.buf.Write(p)
	l.mu.Unlock()
	select {
	case l.wrote <- struct{}{}:
	default:
	}
	return n, err
}

// addr returns the address on the line that starts with prefix, if serve has written it.
func (l *serveLines) addr(prefix string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for line := range strings.SplitSeq(l.buf.String(), "\n") {
		if addr, ok := strings.CutPrefix(line, prefix); ok {
			return addr, true
		}
	}
	return "", false
}

// serveStart runs runServe with ctx, opts and getenv on its own goroutine, on --listen 127.0.0.1:0 and then args, so
// serve binds a port of its own choosing. It returns the channel runServe's result arrives on and the address serve
// bound (see serveStartLines).
func serveStart(ctx context.Context, t *testing.T, opts globals, getenv func(string) string,
	args ...string) (<-chan error, string) {
	t.Helper()
	done, addr, _ := serveStartLines(ctx, t, opts, getenv, false, args)
	return done, addr
}

// serveStartWithMetrics is serveStart with --metrics-listen 127.0.0.1:0 too, and returns the metrics address serve
// bound as well.
func serveStartWithMetrics(ctx context.Context, t *testing.T, opts globals, getenv func(string) string,
	args ...string) (<-chan error, string, string) {
	t.Helper()
	return serveStartLines(ctx, t, opts, getenv, true, args)
}

// serveStartLines starts runServe as serveStart does, with --metrics-listen 127.0.0.1:0 when metrics is set, and
// waits until serve has written the addresses it bound: its API line comes last. A test that picks a free port and
// passes it on races any other process that binds the port meanwhile. The wait has no deadline of its own, and fails
// at once when runServe returns first.
func serveStartLines(ctx context.Context, t *testing.T, opts globals, getenv func(string) string, metrics bool,
	args []string) (<-chan error, string, string) {
	t.Helper()
	argv := []string{"--listen", "127.0.0.1:0"}
	if metrics {
		argv = append(argv, "--metrics-listen", "127.0.0.1:0")
	}
	argv = append(argv, args...)
	lines := &serveLines{wrote: make(chan struct{}, 1)}
	done := make(chan error, 1)
	go func() { done <- runServe(ctx, opts, argv, getenv, lines) }()
	for {
		if addr, ok := lines.addr(serveListeningPrefix); ok {
			metricsAddr, _ := lines.addr(serveMetricsListeningPrefix)
			return done, addr, metricsAddr
		}
		select {
		case err := <-done:
			t.Fatalf("runServe returned before it wrote its listening line: %v", err)
		case <-lines.wrote:
		}
	}
}

// TestServeForwardsPools runs serve through runServe with --socket naming a daemon socket whose session socket serves a
// fake orreryd Pools. A phone's Pools.Status, Hold and Free through the guard reach that Pools, and Status answers with
// the pools and holds the Pools returns.
func TestServeForwardsPools(t *testing.T) {
	fake := &servePools{status: &enginev1.PoolsStatusResponse{
		Pools: []*enginev1.PoolStatus{{
			Name:    "builds",
			Cap:     2,
			Members: []*enginev1.PoolMemberStatus{{Name: "builds-1", State: "awake"}},
		}},
		Holds: []*enginev1.PoolHold{{Member: "builds-2", Since: 1_700_000_000}},
	}}
	daemon := serveFakePools(t, fake)
	state := t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	opts := globals{server: tmuxctl.Server{Name: "orrery-serve-test-unstarted"}, daemonSocket: daemon}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, addr := serveStart(ctx, t, opts, getenv, "--allow-login", serveTestLogin)

	pools := orreryv1connect.NewPoolsClient(
		&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}}, "http://"+addr)
	callCtx := ctx
	status, err := pools.Status(callCtx, connect.NewRequest(&orreryv1.PoolsStatusRequest{}))
	if err != nil {
		t.Fatalf("Pools.Status: %v", err)
	}
	if _, err := pools.Hold(callCtx, connect.NewRequest(&orreryv1.PoolsHoldRequest{Member: "builds-1"})); err != nil {
		t.Fatalf("Pools.Hold: %v", err)
	}
	if _, err := pools.Free(callCtx, connect.NewRequest(&orreryv1.PoolsFreeRequest{Member: "builds-1"})); err != nil {
		t.Fatalf("Pools.Free: %v", err)
	}

	want := &orreryv1.PoolsStatusResponse{
		Pools: []*orreryv1.PoolStatus{{
			Name:    "builds",
			Cap:     2,
			Members: []*orreryv1.PoolMemberStatus{{Name: "builds-1", State: "awake"}},
		}},
		Holds: []*orreryv1.PoolHold{{Member: "builds-2", Since: 1_700_000_000}},
	}
	if !proto.Equal(status.Msg, want) {
		t.Errorf("Pools.Status = %v, want %v", status.Msg, want)
	}
	wantCalls := []string{"Status", "Hold builds-1", "Free builds-1"}
	if got := fake.received(); !slices.Equal(got, wantCalls) {
		t.Errorf("orreryd received %q, want %q", got, wantCalls)
	}

	cancel()
	err = <-done
	if err != nil {
		t.Fatalf("runServe returned %v, want nil", err)
	}
}

// TestServeForwardsNoticeSeen runs serve through runServe with --socket naming a daemon socket whose session socket
// serves a fake orreryd Notices. A phone's Notices.Seen through the guard reaches that Notices with the key.
func TestServeForwardsNoticeSeen(t *testing.T) {
	t.Parallel()
	fake := &serveNotices{}
	daemon := serveFakeNotices(t, fake)
	state := t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	opts := globals{server: tmuxctl.Server{Name: "orrery-serve-test-unstarted"}, daemonSocket: daemon}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, addr := serveStart(ctx, t, opts, getenv, "--allow-login", serveTestLogin)

	notices := orreryv1connect.NewNoticesClient(
		&http.Client{Transport: serveLoginTransport{base: http.DefaultTransport}}, "http://"+addr)
	callCtx := ctx
	if _, err := notices.Seen(callCtx, connect.NewRequest(&orreryv1.NoticesSeenRequest{
		Key: &orreryv1.NoticeKey{Pane: "%7"},
	})); err != nil {
		t.Fatalf("Notices.Seen: %v", err)
	}
	wantKey := &enginev1.NoticeKey{Pane: "%7"}
	if got := fake.keys(); len(got) != 1 || !proto.Equal(got[0], wantKey) {
		t.Errorf("orreryd received keys %v, want [%v]", got, wantKey)
	}

	cancel()
	err := <-done
	if err != nil {
		t.Fatalf("runServe returned %v, want nil", err)
	}
}

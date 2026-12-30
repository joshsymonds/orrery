package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/exectest"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	fleetv1connect "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	vadav1connect "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/hook"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/tmuxctl"
)

// controllerReadAt and controllerInputAt are the unix seconds of the read and input reports that the forwarding test
// writes to the daemon socket.
const (
	controllerReadAt  = 1764800000
	controllerInputAt = 1764800100
	// controllerSeenAt is the unix seconds of the seen mark that the MarkSeen test stores on the controller's pane.
	controllerSeenAt = 1764800050
)

// controllerKeeper is the controller's keeper in the controller-form tests. Its Report is nodeReportKeeper's, which
// hands each report, with its host, to reports. Take records the host of the first Take on taken, which closes once it
// is recorded, and holds the stream open until ctx ends.
type controllerKeeper struct {
	*nodeReportKeeper
	once     sync.Once
	taken    chan struct{}
	takeHost string
}

// Take records host as the host of the first Take, and then holds the stream open until ctx ends.
func (k *controllerKeeper) Take(ctx context.Context, host string, _ func(*fleetv1.TakeResponse) error) error {
	k.once.Do(func() {
		k.takeHost = host
		close(k.taken)
	})
	<-ctx.Done()
	return nil
}

// controllerRead is one read report that the controller's report sink records.
type controllerRead struct {
	pane string
	host string
	read int64
}

// controllerInput is one input report that the controller's report sink records.
type controllerInput struct {
	host  string
	input int64
	view  protocol.ViewKey
}

// controllerSink is the report sink of the controller-form tests, which the controller's Fleet service records each
// read and each input on, as the ReportRead and ReportInput RPCs do. Read and Input hand each report to reads and
// inputs.
type controllerSink struct {
	reads  chan controllerRead
	inputs chan controllerInput
}

// Read hands the read of key's pane, by key's host, at read to reads.
func (s *controllerSink) Read(_ context.Context, key notice.Key, read int64) {
	s.reads <- controllerRead{pane: key.Pane, host: key.Host, read: read}
}

// Input hands the input by host at input, with view, to inputs.
func (s *controllerSink) Input(_ context.Context, host string, input int64, view protocol.ViewKey) {
	s.inputs <- controllerInput{host: host, input: input, view: view}
}

// controllerRun is a vada node in the controller form that startControllerNode started. daemonSocket is the daemon
// socket the node binds. clock times its heartbeats, and served closes once vada node has returned.
type controllerRun struct {
	daemonSocket string
	clock        *nodeReportClock
	served       <-chan struct{}
}

// startControllerSessions serves the controller's session socket at path as the controller's own sessions.sock is
// served: enginehost.ServeWith over keeper and sink, with CallerHost set to the controller's name, so each call names
// the controller's host. It runs until the test ends.
func startControllerSessions(t *testing.T, path string, keeper *controllerKeeper, sink *controllerSink) {
	t.Helper()
	ln, err := enginehost.Listen(path)
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	// The server outlives t.Context, which is cancelled before the cleanups run, so that the node can still call it
	// until the node's own cleanup has stopped it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	served := make(chan error, 1)
	go func() {
		served <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{
			Fleet:      &enginehost.Fleet{Reports: sink, Keeper: keeper},
			CallerHost: nodeAgentController,
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve the session socket: %v", err)
		}
	})
}

// startControllerNode runs vada node in the controller form, as the node of nodeAgentController. Its --session-socket
// is the session socket that startControllerSessions serves over keeper and sink, and its daemon socket is one of
// its own under a directory of the test's. It returns once the node's Take is open at that session socket, and the
// node runs until the test ends. Its clock is the test's, and its reports read no file of the machine.
func startControllerNode(t *testing.T, keeper *controllerKeeper, sink *controllerSink) controllerRun {
	t.Helper()
	root := shortStateDir(t)
	sessionSocket := filepath.Join(root, "controller", "sessions.sock")
	startControllerSessions(t, sessionSocket, keeper, sink)
	cfg, err := parseNode([]string{"--controller", nodeAgentController, "--session-socket", sessionSocket})
	if err != nil {
		t.Fatalf("parseNode: %v", err)
	}
	daemonSocket := filepath.Join(root, "node", "vadad.sock")
	cfg.daemonSocket = daemonSocket
	cfg.server = nodeTestTmux(t)
	cfg.serveSessions = true
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4), waits: make(chan time.Duration, 8)}
	cfg.seams = nodeSeams{
		stateDir: t.TempDir(),
		clock:    clock,
		build:    nodeAgentBuild,
		now:      func() time.Time { return time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC) },
		rootFS:   fstest.MapFS{},
	}
	getenv := envFrom(map[string]string{"HOME": t.TempDir(), "SHELL": nodeAgentLookPath(t, "sh")})
	// The node's log is registered before the node's cleanup, so it runs after the node has stopped.
	logs := newNodeAgentLog(t)
	// The node outlives t.Context, which is cancelled before the cleanups run, so that a cleanup can still stop it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	var serveErr error
	served := make(chan struct{})
	go func() {
		defer close(served)
		serveErr = serveNode(ctx, cfg, logs, getenv)
	}()
	t.Cleanup(func() {
		cancel()
		<-served
		if serveErr != nil {
			t.Errorf("vada node: %v", serveErr)
		}
	})
	select {
	case <-keeper.taken:
	case <-served:
		t.Fatalf("vada node returned before its Take opened: %v", serveErr)
	}
	return controllerRun{daemonSocket: daemonSocket, clock: clock, served: served}
}

// newControllerFakes returns the keeper and the report sink that the controller-form tests serve.
func newControllerFakes() (*controllerKeeper, *controllerSink) {
	keeper := &controllerKeeper{
		nodeReportKeeper: &nodeReportKeeper{reports: make(chan nodeReport, 16)},
		taken:            make(chan struct{}),
	}
	sink := &controllerSink{reads: make(chan controllerRead, 4), inputs: make(chan controllerInput, 4)}
	return keeper, sink
}

// TestControllerRunsNodeFormFlags checks the flags of the controller form. --session-socket takes an absolute path, and
// it takes neither --relay nor --secret-file, each of which is refused as a usage error that names the flag. Without
// --session-socket, --relay and --secret-file are required, and the usage error for a missing --relay names both flags.
func TestControllerRunsNodeFormFlags(t *testing.T) {
	t.Parallel()
	socket := filepath.Join(t.TempDir(), "sessions.sock")
	// parseNode reads no secret file, so the path needs no file behind it.
	secret := filepath.Join(t.TempDir(), "fleet-secret")
	cases := []struct {
		name string
		args []string
		// names are the texts that the usage error must contain. Nil means parseNode accepts the args.
		names []string
	}{
		{
			name: "controller form",
			args: []string{"--controller", nodeAgentController, "--session-socket", socket},
		},
		{
			name:  "relative session socket",
			args:  []string{"--controller", nodeAgentController, "--session-socket", "sessions.sock"},
			names: []string{"--session-socket"},
		},
		{
			name:  "relay with session socket",
			args:  []string{"--controller", nodeAgentController, "--session-socket", socket, "--relay", nodeAgentRelay},
			names: []string{"--relay", "dials the session socket directly"},
		},
		{
			name:  "secret file with session socket",
			args:  []string{"--controller", nodeAgentController, "--session-socket", socket, "--secret-file", secret},
			names: []string{"--secret-file", "dials the session socket directly"},
		},
		{
			name:  "no relay and no session socket",
			args:  []string{"--controller", nodeAgentController, "--secret-file", secret},
			names: []string{"--relay", "--session-socket"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := parseNode(tc.args)
			if tc.names == nil {
				if err != nil {
					t.Fatalf("parseNode: %v", err)
				}
				if cfg.sessionSocket != socket || cfg.relay != "" || cfg.secretFile != "" {
					t.Errorf("parseNode = session socket %q, relay %q, secret file %q; "+
						"want %q and no relay or secret file",
						cfg.sessionSocket, cfg.relay, cfg.secretFile, socket)
				}
				return
			}
			var usage usageError
			if !errors.As(err, &usage) {
				t.Fatalf("parseNode error = %v, want a usage error", err)
			}
			for _, name := range tc.names {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("error = %q, want it to contain %q", err, name)
				}
			}
		})
	}
}

// TestControllerRunsNodeFormSockets runs a controller-form node and checks the sockets it binds. It binds the daemon
// socket and the notices.sock beside it, and binds no sessions.sock beside them, since it dials the session socket it
// was given and serves none of its own. Its Take opens at that session socket, which is the only address its calls
// dial, as it has no relay.
func TestControllerRunsNodeFormSockets(t *testing.T) {
	t.Parallel()
	keeper, sink := newControllerFakes()
	node := startControllerNode(t, keeper, sink)
	for _, path := range []string{node.daemonSocket, deskstream.SocketPath(node.daemonSocket)} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Type() != fs.ModeSocket {
			t.Errorf("%s is %v, want a socket", path, info.Mode().Type())
		}
	}
	if _, err := os.Stat(protocol.SessionSocketPath(node.daemonSocket)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat the sessions.sock beside the daemon socket: err = %v, want it absent", err)
	}
	if keeper.takeHost != nodeAgentController {
		t.Errorf("take arrived as host %q, want %q", keeper.takeHost, nodeAgentController)
	}
}

// TestControllerRunsNodeFormAdmitted checks that the calls of a controller-form node are admitted as its controller's
// host. Its Take and its heartbeat Report reach the session socket that enginehost serves with CallerHost set to the
// controller's name, and the keeper sees that name as the caller's host of each.
func TestControllerRunsNodeFormAdmitted(t *testing.T) {
	t.Parallel()
	keeper, sink := newControllerFakes()
	node := startControllerNode(t, keeper, sink)
	if keeper.takeHost != nodeAgentController {
		t.Fatalf("take arrived as host %q, want %q", keeper.takeHost, nodeAgentController)
	}
	var next nodeTimer
	select {
	case next = <-node.clock.timers:
	case <-node.served:
		t.Fatal("vada node returned before its heartbeat timer")
	}
	next.fire <- time.Time{}
	for {
		select {
		case got := <-keeper.reports:
			if got.req.GetHeartbeat() == nil {
				continue
			}
			if got.host != nodeAgentController {
				t.Fatalf("heartbeat arrived as host %q, want %q", got.host, nodeAgentController)
			}
			return
		case <-node.served:
			t.Fatal("vada node returned while the test waited for its heartbeat")
		}
	}
}

// writeReadFrame writes one read report of pane, read at the unix seconds read, to the daemon socket at path, as the
// phone's read report does. It fails the test when the socket cannot take the frame.
func writeReadFrame(t *testing.T, path, pane string, read int64) {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("report read: dial the daemon socket: %v", err)
	}
	writeErr := protocol.WriteFrame(conn, protocol.HookFrame{TmuxPane: pane, Read: read})
	if closeErr := conn.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		t.Fatalf("report read: %v", writeErr)
	}
}

// TestControllerRunsNodeFormForwardsReports writes a read report and an input report to the daemon socket of a
// controller-form node. The controller's Fleet service records each on its report sink, which is the fake Fleet's
// ReportRead and ReportInput: the read with its pane, read time and host, and the input with its time and view key.
func TestControllerRunsNodeFormForwardsReports(t *testing.T) {
	t.Parallel()
	keeper, sink := newControllerFakes()
	node := startControllerNode(t, keeper, sink)
	writeReadFrame(t, node.daemonSocket, "%7", controllerReadAt)
	select {
	case got := <-sink.reads:
		if got.pane != "%7" || got.host != nodeAgentController || got.read != controllerReadAt {
			t.Errorf("read = pane %q, host %q, at %d; want pane %q, host %q, at %d",
				got.pane, got.host, got.read, "%7", nodeAgentController, controllerReadAt)
		}
	case <-node.served:
		t.Fatal("vada node returned while the test waited for the read report")
	}
	view := protocol.ViewKey{Pane: "%7"}
	if err := hook.ReportInput(node.daemonSocket, controllerInputAt, view); err != nil {
		t.Fatalf("report input: %v", err)
	}
	select {
	case got := <-sink.inputs:
		if got.host != nodeAgentController || got.input != controllerInputAt || got.view != view {
			t.Errorf("input = by %q at %d, view %+v; want by %q at %d, view %+v",
				got.host, got.input, got.view, nodeAgentController, controllerInputAt, view)
		}
	case <-node.served:
		t.Fatal("vada node returned while the test waited for the input report")
	}
}

// TestControllerPanesThroughNodeMarkSeenReachesFleetOnce marks a pane of the controller's node seen through the node's
// Panes handler, which serve's MarkSeen of a controller pane reaches as a Work. The mark must reach the controller's
// Fleet.ReportSeen with the pane and the seen time. The report leaves the handler on a goroutine of its own, so the test
// waits for it on the channel the fake Fleet records it on. The exact count of reports per MarkSeen is asserted where
// the handler is served over its reporter (TestPanesMarkSeenReportsStoredTime).
func TestControllerPanesThroughNodeMarkSeenReachesFleetOnce(t *testing.T) {
	server, pane := nodeAgentTmux(t)
	socket := tmuxSocketPath(t, server)
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte("#!/bin/sh\nexit 0\n"), 0o700)
	logs := newNodeAgentLog(t)
	fleet := seenFleet{seen: make(chan *fleetv1.ReportSeenRequest, 4)}
	cfg := nodeConfig{server: tmuxctl.Server{Socket: socket}}
	cfg.seams = nodeSeams{now: seenTime, viewer: seenViewer}
	getenv := envFrom(map[string]string{"HOME": t.TempDir()})
	local := localSockets{fleet: fleet, logger: logs.logger()}
	host, err := nodePanes(t.Context(), cfg, claude, logs.logger(), getenv, local)
	if err != nil {
		t.Fatalf("nodePanes: %v", err)
	}
	panes := httptest.NewServer(host.Handler())
	t.Cleanup(panes.Close)
	client := vadav1connect.NewPanesClient(panes.Client(), panes.URL)
	tmux, err := tmuxctl.New(server)
	if err != nil {
		t.Fatal(err)
	}
	const owner = "synthetic-owner"
	if err = tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, owner); err != nil {
		t.Fatal(err)
	}
	readUpTo := int64(controllerSeenAt)
	for _, expected := range []string{"", owner} {
		if _, err = client.MarkSeen(t.Context(), connect.NewRequest(&vadav1.MarkSeenRequest{
			Pane: pane, ReadUpTo: &readUpTo, ExpectedSession: expected,
		})); err != nil {
			t.Fatalf("Panes.MarkSeen: %v", err)
		}
		want := &fleetv1.ReportSeenRequest{Pane: pane, Seen: controllerSeenAt, ExpectedSession: expected}
		if got := <-fleet.seen; !proto.Equal(got, want) {
			t.Errorf("ReportSeen got %v, want %v", got, want)
		}
	}
}

// TestControllerPanesThroughNodeDeskThroughWatchDesk serves the controller's desk on its session socket, and requires that
// a desk watching that socket through Fleet.WatchDesk get the controller's hello line and then its notice line, as a desk
// gets another host's notices.
func TestControllerPanesThroughNodeDeskThroughWatchDesk(t *testing.T) {
	t.Parallel()
	hub := deskstream.NewHub(nodeAgentController, nil)
	path := filepath.Join(shortStateDir(t), "sessions.sock")
	ln, err := enginehost.Listen(path)
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	// The server outlives t.Context, which is cancelled before the cleanups run, so that the watch can end first.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	served := make(chan error, 1)
	go func() {
		served <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{
			Fleet:      &enginehost.Fleet{Desk: hub},
			CallerHost: nodeAgentController,
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve the session socket: %v", err)
		}
	})
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", path)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	client := fleetv1connect.NewFleetClient(&http.Client{Transport: transport}, "http://fleet.invalid")
	stream, err := client.WatchDesk(t.Context(), connect.NewRequest(&fleetv1.WatchDeskRequest{}))
	if err != nil {
		t.Fatalf("WatchDesk: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("no hello line: %v", stream.Err())
	}
	wantHello := &fleetv1.WatchDeskResponse{
		LineKind: fleetv1.DeskLineKind_DESK_LINE_KIND_HELLO,
		Host:     nodeAgentController,
	}
	if !proto.Equal(stream.Msg(), wantHello) {
		t.Errorf("hello line = %v, want %v", stream.Msg(), wantHello)
	}

	hub.Post(deskstream.Notice{State: "waiting", Title: "Vada · s:1", Body: "Which branch?", Quiet: true})
	if !stream.Receive() {
		t.Fatalf("no notice line: %v", stream.Err())
	}
	wantNotice := &fleetv1.WatchDeskResponse{
		LineKind:    fleetv1.DeskLineKind_DESK_LINE_KIND_NOTICE,
		Host:        nodeAgentController,
		NoticeState: fleetv1.NoticeState_NOTICE_STATE_WAITING,
		Title:       "Vada · s:1",
		Body:        "Which branch?",
		Quiet:       true,
	}
	if !proto.Equal(stream.Msg(), wantNotice) {
		t.Errorf("notice line = %v, want %v", stream.Msg(), wantNotice)
	}
}

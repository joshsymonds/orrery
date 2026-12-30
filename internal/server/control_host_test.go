package server_test

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/fleetagent"
	enginev1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	enginev1connect "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	fleetv1connect "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/holderhost"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/waittest"
)

// startRootedHost runs the host loop of routingHost for rig until the test ends. It is rig.startHost, except that the
// host's folder checks admit a folder under roots, which each check_folder Work of a start resolves against.
func startRootedHost(t *testing.T, rig *paneWorkRig, roots ...string) {
	t.Helper()
	_, handler := server.HostPanesHandler(server.HostPanesConfig{
		Tmux: newTmuxClient(t), Host: routingHost, NewTimer: neverTimer,
	})
	cfg := fleetagent.Config{
		Host: routingHost,
		Fleet: fleetv1connect.NewFleetClient(
			&http.Client{Transport: hostTransport{base: http.DefaultTransport, host: routingHost}}, rig.url,
		),
		Panes:    routingPanes{handler: handler},
		Roots:    roots,
		StateDir: t.TempDir(),
		Clock:    quietClock{},
		Logger:   slog.New(slog.DiscardHandler),
	}
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holderhost.NewLocal(holderhost.LocalConfig{StateDir: cfg.StateDir}),
		StateDir: cfg.StateDir, Roots: roots,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.HostWork = agent
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("take of %s: %v", routingHost, err)
		}
	})
}

// rigStartHandler returns the guarded handler of a Start test over the controller routingController. Its Fleet is the
// Hosts client of rig, and its hosts.toml host is routingHost, so a start on that host is one call of the host's inbox.
// Its home is home and its engine is engine.
func rigStartHandler(
	t *testing.T,
	home string,
	engine enginev1connect.EngineClient,
	rig *paneWorkRig,
) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:   []string{allowedLogin},
		Tmux:     newTmuxClient(t),
		Push:     newPushStore(t),
		Engine:   engine,
		Home:     home,
		HostName: routingController,
		Hosts:    []string{routingHost},
		Fleet:    rig.fleet,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// startOnHost sends a Start of dir on host through control, with the request fields the start tests do not vary.
func startOnHost(
	t *testing.T,
	control vadav1connect.ControlClient,
	host, dir string,
) (*connect.Response[vadav1.StartResponse], error) {
	t.Helper()
	return control.Start(t.Context(), connect.NewRequest(&vadav1.StartRequest{
		Host: host, Dir: dir, Prompt: "synthetic prompt",
	}))
}

// assertOnlyStart fails unless fake recorded exactly one Start, which names host and dir, and the start answered with
// fakeStartedID.
func assertOnlyStart(
	t *testing.T,
	fake *fakeEngine,
	resp *connect.Response[vadav1.StartResponse],
	host, dir string,
) {
	t.Helper()
	if got := resp.Msg.GetId(); got != fakeStartedID {
		t.Fatalf("Start answered id %q, want %q", got, fakeStartedID)
	}
	calls := fake.recorded()
	if len(calls) != 1 {
		t.Fatalf("engine recorded %d calls, want one Start", len(calls))
	}
	start, ok := calls[0].(*enginev1.StartRequest)
	if !ok {
		t.Fatalf("engine recorded %T, want *enginev1.StartRequest", calls[0])
	}
	if start.GetHost() != host || start.GetDir() != dir {
		t.Fatalf("engine started host %q dir %q, want host %q dir %q", start.GetHost(), start.GetDir(), host, dir)
	}
}

// makeHostFolder creates the directory dir, and fails the test when it cannot.
func makeHostFolder(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

// TestPublicHostsStartOnHost starts a session on host b in a folder under b's root, reached through a symlink, so the
// start must forward the resolved folder that b's check answers, not the path it was sent.
func TestPublicHostsStartOnHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	makeHostFolder(t, project)
	link := filepath.Join(root, "link")
	if err := os.Symlink(project, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	rig := newPaneWorkRig(t)
	startRootedHost(t, rig, root)
	rig.awaitHost(t)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeDaemon(t, fake), rig))

	resp, err := startOnHost(t, control, routingHost, link)
	if err != nil {
		t.Fatalf("Start on %s: %v", routingHost, err)
	}
	assertOnlyStart(t, fake, resp, routingHost, resolvedPath(t, project))
}

// TestPublicHostsStartWithoutHost leaves admission to the daemon even when the default is unset.
func TestPublicHostsStartWithoutHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, defaultHost string }{
		{"unset", ""},
		{"remote", routingHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			dir := filepath.Join(t.TempDir(), "remote-only")
			fake := &fakeEngine{}
			handler, err := server.New(server.Config{
				Logins:      []string{allowedLogin},
				Tmux:        newTmuxClient(t),
				Push:        newPushStore(t),
				Engine:      newFakeDaemon(t, fake),
				Home:        home,
				HostName:    routingController,
				Hosts:       []string{routingHost},
				DefaultHost: tc.defaultHost,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			resp, err := startOnHost(t, controlClient(t, handler), "", dir)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			assertOnlyStart(t, fake, resp, tc.defaultHost, "")
			start, ok := fake.recorded()[0].(*enginev1.StartRequest)
			if !ok || !start.PageDefault || start.PageDir != dir {
				t.Fatal(start)
			}
		})
	}
}

// TestPublicHostsStartFolderOnlyOnHost starts a session on host b in a folder that exists only under b's root. The
// folder is not under the controller's home, so the start is admitted by b's check alone.
func TestPublicHostsStartFolderOnlyOnHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	makeHostFolder(t, project)
	rig := newPaneWorkRig(t)
	startRootedHost(t, rig, root)
	rig.awaitHost(t)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeDaemon(t, fake), rig))

	resp, err := startOnHost(t, control, routingHost, project)
	if err != nil {
		t.Fatalf("Start on %s: %v", routingHost, err)
	}
	assertOnlyStart(t, fake, resp, routingHost, resolvedPath(t, project))
}

// TestPublicHostsStartRefusesFolderAbsentOnHost starts a session on host b in a folder that b's root does not hold. b's
// check refuses it, so the start answers invalid_argument and forwards nothing.
func TestPublicHostsStartRefusesFolderAbsentOnHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	rig := newPaneWorkRig(t)
	startRootedHost(t, rig, root)
	rig.awaitHost(t)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeDaemon(t, fake), rig))

	_, err := startOnHost(t, control, routingHost, missing)
	assertConnectError(t, err, connect.CodeInvalidArgument,
		"session directory must be an existing directory under the host's root")
	if calls := fake.recorded(); len(calls) != 0 {
		t.Fatalf("engine recorded %d calls for a refused start, want none", len(calls))
	}
}

// TestPublicHostsStartUnknownHost starts a session on a host that no hosts.toml host names. The start answers
// invalid_argument naming the host, and forwards nothing.
func TestPublicHostsStartUnknownHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	makeHostFolder(t, project)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeDaemon(t, fake), newPaneWorkRig(t)))

	_, err := startOnHost(t, control, "c", project)
	assertConnectError(t, err, connect.CodeInvalidArgument, "unknown host c")
	if calls := fake.recorded(); len(calls) != 0 {
		t.Fatalf("engine recorded %d calls for an unknown host, want none", len(calls))
	}
}

// TestPublicHostsStartUnreachableHost starts a session on host b, which holds no open Take and has never been heard. Its check
// cannot run, so the start waits on b: it is not answered, and it forwards nothing, until the caller leaves. The check is
// queued for b while the start waits, and when the caller leaves, the start answers with the caller's cancellation.
func TestPublicHostsStartUnreachableHost(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "project")
	makeHostFolder(t, dir)
	fake := &fakeEngine{}
	rig := newPaneWorkRig(t)
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeDaemon(t, fake), rig))

	startCtx, leave := context.WithCancel(t.Context())
	answers := make(chan error, 1)
	go func() {
		_, err := control.Start(startCtx, connect.NewRequest(&vadav1.StartRequest{
			Host: routingHost, Dir: dir, Prompt: "synthetic prompt",
		}))
		answers <- err
	}()
	// The check must be queued in the host's inbox before the caller leaves. The loop reads the inbox once per signal of a
	// queued item, and it ends once the check is queued, or fails at the first answer or at the guard.
	guard, stop := waittest.Guard(t)
	defer stop()
	kinds := rig.inboxKinds(t, routingHost)
	for kinds["check_folder"] == 0 {
		select {
		case err := <-answers:
			t.Fatalf("Start answered %v before its caller left, want it to wait on host %s", err, routingHost)
		case <-rig.queued:
		case <-guard:
			t.Fatalf("Start on %s queued %v in the inbox, want its check_folder queued before the caller leaves",
				routingHost, kinds)
		}
		kinds = rig.inboxKinds(t, routingHost)
	}
	leave()
	if code := connect.CodeOf(<-answers); code != connect.CodeCanceled {
		t.Fatalf("Start answered with code %v, want canceled once its caller left", code)
	}
	if calls := fake.recorded(); len(calls) != 0 {
		t.Fatalf("engine recorded %d calls for an unreachable host, want none", len(calls))
	}
}

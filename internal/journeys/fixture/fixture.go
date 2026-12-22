// Package fixture starts one private Orrery world inside the isolated journey child: a fresh migrated controller store,
// a synthetic Git checkout with a private bare origin, and the real orreryd, controller node and serve running as peers
// under one supervisor. It refuses to start anywhere but inside the child the journey runner's sandbox prepares.
package fixture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetctl"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The world's fixed layout inside the child. bubblewrap provides the runtime directory, the binaries, the tool PATH and
// childVar. The fixture owns everything under workDir. For a fleet it also creates the members' runtime directories
// and serves the tailnet package's LocalAPI substitute at tailscaled's socket path, which answers the WhoIs the relay
// and the node agents ask of tailscaled.
const (
	nodeName    = "node"
	privateFile = 0o600
	childVar    = "ORRERY_JOURNEY_CHILD"
	workDir     = "/work"
	homeDir     = "/work/home"
	runtimeDir  = "/run/user"
	shellPath   = "/bin/bash"
	cliPath     = "/bin/orrery"
	daemonPath  = "/bin/orreryd"
	ownerLogin  = "owner@example.invalid"
	serviceAddr = "127.0.0.1:18181"
	serviceURL  = "http://" + serviceAddr
	// controllerName is the synthetic controller orreryd, its node and serve all name.
	controllerName = "controller"
	// serveListening starts the line serve writes to stderr once its API listener is bound.
	serveListening = "orrery serve: listening on "
)

// errNotChild refuses a start outside the isolated child, before anything is recorded, created or launched.
var errNotChild = errors.New("fixture: not inside the isolated journey child")

// World is one running private Orrery installation. Its processes belong to it until Close.
type World struct {
	// URL is serve's public API.
	URL string
	// Repo is the synthetic checkout under the world's HOME. Its origin is a private bare repository beside it.
	Repo     string
	sup      *supervisor
	fleet    *fleet
	stopTime func() error
}

// Start builds and starts a world, recording each process's start, readiness and exit on rec. It returns once orreryd
// has notified readiness and serve is listening. A start that fails stops whatever it had started.
func Start(ctx context.Context, rec journeys.Recorder) (*World, error) {
	return start(ctx, rec, os.Getenv)
}

// Close keeps the local node available while the controller drains its steps.
// It fails when any of the processes exited before Close, exited uncleanly or
// had to be killed once ctx ended. A forced close records the first process it killed as a cleanup event, so the
// failure names that process.
func (w *World) Close(ctx context.Context) error {
	// The supervisor closes in reverse order. A restart may have moved either process.
	for i, p := range w.sup.procs {
		if p.name == nodeName {
			copy(w.sup.procs[1:i+1], w.sup.procs[:i])
			w.sup.procs[0] = p
			break
		}
	}
	err := errors.Join(w.sup.close(ctx), w.fleet.close())
	if w.stopTime != nil {
		err = errors.Join(err, w.stopTime())
	}
	return err
}

func start(ctx context.Context, rec journeys.Recorder, getenv func(string) string) (*World, error) {
	return startWith(ctx, rec, getenv, options{})
}

// StartProject commits a controlled synthetic project before the controller or node sees the repository.
func StartProject(ctx context.Context, rec journeys.Recorder, files map[string]string) (*World, error) {
	return startWith(ctx, rec, os.Getenv, options{files: files})
}

type options struct {
	fleet      *fleet
	files      map[string]string
	controller *clock.Driver
}

// StartControlled gives only the controller the scenario clock. The worker node reports independently.
func StartControlled(ctx context.Context, rec journeys.Recorder, d *clock.Driver) (*World, error) {
	if d == nil {
		return nil, errors.New("missing controller clock")
	}
	return startWith(ctx, rec, os.Getenv, options{controller: d})
}

func startWith(
	ctx context.Context,
	rec journeys.Recorder,
	getenv func(string) string,
	opts options,
) (*World, error) {
	f, files := opts.fleet, opts.files
	if err := checkChild(getenv); err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, errors.New("fixture: no recorder")
	}
	env := processEnv(os.Environ())
	worldEnv := envLookup(env)
	runDir := filepath.Join(workDir, "fixture")
	if err := prepareStore(ctx, runDir, worldEnv, f != nil); err != nil {
		return nil, err
	}
	repo, _, err := initRepo(ctx, homeDir, env, files)
	if err != nil {
		return nil, err
	}
	launches, err := prepareLaunches(ctx, env, f)
	if err != nil {
		return nil, err
	}
	// A node sends its first health report at the first heartbeat. Drive
	// that interval before the owner begins, then follow normal elapsed time.
	if opts.controller != nil {
		launches[0].env = append(launches[0].env, opts.controller.Env())
	}
	var driver *clock.Driver
	if files != nil || f != nil {
		driver, err = clock.NewDriver(runDir, time.Now())
		if err != nil {
			return nil, fmt.Errorf("node clock: %w", err)
		}
		launches[1].env = append(launches[1].env, driver.Env())
	}
	sup, err := startAll(ctx, rec, runDir, launches)
	if err != nil {
		return nil, err
	}
	w := &World{URL: serviceURL, Repo: repo, sup: sup, fleet: f}
	if driver != nil {
		reported := func(ctx context.Context) error {
			path, pathErr := store.Path(worldEnv)
			if pathErr != nil {
				return fmt.Errorf("controller store: %w", pathErr)
			}
			return hostReported(ctx, path, controllerName)
		}
		if advanceErr := w.firstHeartbeat(ctx, rec, driver, reported); advanceErr != nil {
			return nil, errors.Join(advanceErr, w.Close(ctx))
		}
	}
	return w, nil
}

// firstHeartbeat drives the node's first heartbeat and returns once reported confirms the health it sent. The broker
// reads a host with no health as unread, so a gate that came before the report would wake the host Warden with nothing
// wrong. The node arms its next heartbeat only once it has finished sending this one, however long a loaded machine
// takes. It logs a failed send and carries on, so reported checks what the controller holds.
func (w *World) firstHeartbeat(
	ctx context.Context,
	rec journeys.Recorder,
	driver *clock.Driver,
	reported func(context.Context) error,
) error {
	const nextHeartbeat = 2
	var err error
	if err = driver.AwaitWaitOf(ctx, fleetctl.HeartbeatInterval); err == nil {
		err = driver.Advance(fleetctl.HeartbeatInterval)
	}
	if err == nil {
		err = driver.AwaitWaitsOf(ctx, fleetctl.HeartbeatInterval, nextHeartbeat)
	}
	if err == nil {
		err = reported(ctx)
	}
	if err != nil {
		return fmt.Errorf("first heartbeat: %w", err)
	}
	rec.Emit(
		journeys.Event{
			Source:  nodeName,
			Name:    "heartbeat",
			Kind:    journeys.Barrier,
			Logical: new(fleetctl.HeartbeatInterval),
		},
	)
	follow, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- driver.Follow(follow) }()
	w.stopTime = func() error { cancel(); return <-done }
	return nil
}

// checkChild accepts only the environment bubblewrap sets for the child after clearing the launcher's.
func checkChild(getenv func(string) string) error {
	for _, want := range []struct{ key, value string }{
		{childVar, "1"}, {"HOME", homeDir}, {"XDG_RUNTIME_DIR", runtimeDir}, {"SHELL", shellPath},
	} {
		if got := getenv(want.key); got != want.value {
			return fmt.Errorf("%w: %s is %q", errNotChild, want.key, got)
		}
	}
	return nil
}

// processEnv is the complete environment of the world's processes: its layout and the sandbox's tool PATH. Nothing
// else is inherited, so no credential, personal config or state, socket, proxy or tmux of the launcher reaches them.
func processEnv(environ []string) []string {
	return []string{
		"HOME=" + homeDir,
		"GOMAXPROCS=3", "GORACE=atexit_sleep_ms=0",
		"XDG_RUNTIME_DIR=" + runtimeDir,
		"SHELL=" + shellPath,
		"PATH=" + envValue(environ, "PATH"),
	}
}

// daemonArgs runs orreryd as the synthetic controller's session host.
func daemonArgs() []string {
	return []string{"--sessions", "--session-shell", shellPath, "--host", controllerName}
}

// nodeArgs runs the controller's own node, which dials orreryd's sessions.sock directly and reports the folders of the
// world's HOME, where the synthetic checkout is.
func nodeArgs() []string {
	return []string{nodeName, "--controller", controllerName, "--session-socket", sessionSocket(), "--root", homeDir}
}

// serveArgs runs serve on the world's URL, admitting only the synthetic owner.
func serveArgs() []string {
	return []string{"serve", "--listen", serviceAddr, "--allow-login", ownerLogin}
}

// sessionSocket is the sessions.sock orreryd binds beside the daemon socket protocol.SocketPath derives from the world's
// XDG_RUNTIME_DIR, with no --socket flag or ORRERY_SOCKET. TestLaunchesFormOneSyntheticController holds the two equal.
func sessionSocket() string {
	return protocol.SessionSocketPath(filepath.Join(runtimeDir, "orrery", "orreryd.sock"))
}

// writeHosts names the synthetic controller in the world's hosts file, so serve, which has no --host, names the same
// controller as orreryd and the node instead of the sandbox's host name.
func writeHosts(getenv func(string) string, remote bool) error {
	path, err := hosts.Path(getenv)
	if err != nil {
		return fmt.Errorf("fixture: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("fixture: create config directory: %w", err)
	}
	data := fmt.Appendf(nil, "name = %q\n", controllerName)
	if remote {
		for _, worker := range workers() {
			data = fmt.Appendf(data, "[[hosts]]\nname = %q\naddress = \"%s:1\"\n", worker.name, worker.ip)
		}
	}
	return writeNew(path, data)
}

// writeNew writes data to a private file that must not exist yet.
func writeNew(path string, data []byte) error {
	return writePrivate(path, data, privateFile)
}
func writePrivate(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("fixture: create %s: %w", path, err)
	}
	if _, err = f.Write(data); err != nil {
		err = fmt.Errorf("fixture: write %s: %w", path, err)
	}
	return errors.Join(err, f.Close())
}

// envValue returns key's first value in environ, as getenv reads it.
func envValue(environ []string, key string) string {
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// envLookup reads environ as getenv.
func envLookup(environ []string) func(string) string {
	return func(key string) string { return envValue(environ, key) }
}

func prepareLaunches(ctx context.Context, env []string, f *fleet) ([]launch, error) {
	// The node has no readiness signal of its own. It starts once orreryd's sessions.sock is served, and journeys that
	// need it wait for its report through the product.
	launches := []launch{
		{name: "daemon", path: daemonPath, args: daemonArgs(), ready: readiness{notify: true}},
		{name: nodeName, path: cliPath, args: nodeArgs()},
		{name: "serve", path: cliPath, args: serveArgs(), ready: readiness{line: serveListening}},
	}
	for i := range launches {
		launches[i].dir, launches[i].env = homeDir, env
	}
	if f != nil {
		members, fleetErr := f.prepare(ctx, env)
		if fleetErr != nil {
			return nil, fleetErr
		}
		launches[0].args = append(launches[0].args, "--relay-listen", relay, "--fleet-secret", membershipFile)
		launches[2].args = append(launches[2].args, "--fleet-secret", membershipFile)
		launches = append(launches, members...)
	}
	return launches, nil
}

func prepareStore(ctx context.Context, runDir string, worldEnv func(string) string, fleetEnabled bool) error {
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("fixture: create home: %w", err)
	}
	if err := os.Mkdir(runDir, 0o700); err != nil {
		return fmt.Errorf("fixture: create a fresh run directory: %w", err)
	}
	storePath, err := store.Path(worldEnv)
	if err != nil {
		return fmt.Errorf("fixture: %w", err)
	}
	if storeErr := provisionStore(ctx, storePath); storeErr != nil {
		return storeErr
	}
	return writeHosts(worldEnv, fleetEnabled)
}

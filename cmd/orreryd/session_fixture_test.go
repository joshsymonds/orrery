package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/holdertest"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestMain builds orrery once for the package, because the sessions these tests launch run under orrery holder.
func TestMain(m *testing.M) {
	os.Exit(holdertest.Main(m))
}

// sessionHistoryLimit bounds the events a read of a session's history returns.
const sessionHistoryLimit = 10_000

// shortStateRoot creates a state directory whose path is short enough for a holder's socket. A t.TempDir path carries
// the test name and can exceed sun_path's limit. The caller removes the directory.
func shortStateRoot() (string, error) {
	root, err := os.MkdirTemp("", "wake")
	if err != nil {
		return "", fmt.Errorf("create short state directory: %w", err)
	}
	return root, nil
}

// openSessionStorePath opens a store of the test's own under a short state directory, and returns it with the
// getenv that names the directory and the store's path.
func openSessionStorePath(t *testing.T) (*store.Store, func(string) string, string) {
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
	env := map[string]string{"XDG_STATE_HOME": root, "XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	return openPaneStore(t, path), getenv, path
}

// testClaude returns the absolute path of the engine host's fake claude, the script the sessions here run as
// claude.
func testClaude(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "internal", "enginehost", "testdata", "fakeclaude.sh"))
	if err != nil {
		t.Fatalf("absolute fake claude path: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stat fake claude: %v", err)
	}
	return path
}

// testShell returns the absolute path of sh, the login shell the sessions here start under.
func testShell(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	return sh
}

// awaitHistory waits until the stored history of session id satisfies ok. A read that fails counts as not yet, since
// the writers of the store may hold it.
func awaitHistory(t *testing.T, path, id, what string, ok func(store.EngineHistory) bool) {
	t.Helper()
	waittest.Until(t, nil, what, func() bool {
		history, err := store.NewReader(path).EngineHistory(t.Context(), id, 0, sessionHistoryLimit)
		return err == nil && ok(history)
	})
}

// awaitTurnDone waits until the stored state of session id is done, which is once its turn has ended.
func awaitTurnDone(t *testing.T, path, id string) {
	t.Helper()
	awaitHistory(t, path, id, fmt.Sprintf("session %s is done", id), func(h store.EngineHistory) bool {
		return h.State == string(protocol.StateDone)
	})
}

// wiringHost is the invented name of the host whose sessions these fixtures run.
const wiringHost = "synthetic-host"

// wiringEnv returns a getenv over a fresh state and config directory, and the store path it resolves to.
func wiringEnv(t *testing.T) (func(string) string, string) {
	t.Helper()
	env := map[string]string{
		"XDG_STATE_HOME":  wiringStateDir(t),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	return getenv, path
}

// wiringStateDir returns a fresh state directory for a sessions host, removed when the test ends, after the cleanups
// registered later, such as the store's close. A removal that fails, because something still writes in the directory
// after the host has stopped, fails the test with what is left there and the stacks of the goroutines then running, so
// that the writer can be named.
func wiringStateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("make state dir: %v", err)
	}
	t.Cleanup(func() {
		removeErr := os.RemoveAll(dir)
		if removeErr == nil {
			return
		}
		var left []string
		_ = filepath.WalkDir(dir, func(path string, _ fs.DirEntry, _ error) error {
			left = append(left, path)
			return nil
		})
		stacks := make([]byte, 1<<20)
		n := runtime.Stack(stacks, true)
		t.Errorf("remove state dir %s: %v; still there: %q; goroutines:\n%s", dir, removeErr, left, stacks[:n])
	})
	return dir
}

// wiringOptions returns options whose daemon socket is in a fresh directory, so the engine socket beside it is too.
func wiringOptions(t *testing.T) options {
	t.Helper()
	return options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
	}
}

// startSessionsHost starts a --sessions host over st that routes its notices to router. It returns the host and the path
// of its session socket.
func startSessionsHost(
	t *testing.T,
	st *store.Store,
	getenv func(string) string,
	router enginehost.Router,
) (*sessionHost, string) {
	t.Helper()
	opts := options{
		socket: filepath.Join(t.TempDir(), "orreryd.sock"),
	}
	opts.fleet = controllerNodeFleet(t, st, wiringHost, opts, getenv)
	host, err := startSessions(
		t.Context(), opts, wiringHost, st, router, slog.New(slog.DiscardHandler), getenv,
	)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	return host, protocol.SessionSocketPath(opts.socket)
}

// openTempStore opens a store of the test's own, which closes when the test ends.
func openTempStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return st
}

// recordingRouter is the router a test hands startSessions. It keeps the notices and the seen reports it is given. The
// loops that route call it from their own goroutines, so both are guarded by a lock. moved holds one pending
// signal, sent after each is kept, so a test waits for the next one.
type recordingRouter struct {
	mu      sync.Mutex
	notices []route.Notice
	seens   []notice.Key
	moved   chan struct{}
}

// newRecordingRouter returns an empty recordingRouter.
func newRecordingRouter() *recordingRouter {
	return &recordingRouter{moved: make(chan struct{}, 1)}
}

// Notify keeps n.
func (r *recordingRouter) Notify(_ context.Context, n route.Notice) {
	r.mu.Lock()
	r.notices = append(r.notices, n)
	r.mu.Unlock()
	r.signal()
}

// Changed does nothing: these tests read no pane changes.
func (r *recordingRouter) Changed(notice.Key) {}

// Seen keeps the key of the notice that ended.
func (r *recordingRouter) Seen(_ context.Context, key notice.Key, _ int64) {
	r.mu.Lock()
	r.seens = append(r.seens, key)
	r.mu.Unlock()
	r.signal()
}

// signal leaves one pending signal on moved, unless one is already pending.
func (r *recordingRouter) signal() {
	select {
	case r.moved <- struct{}{}:
	default:
	}
}

// received returns a copy of the notices kept so far.
func (r *recordingRouter) received() []route.Notice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]route.Notice(nil), r.notices...)
}

// openSessionStore opens a new store in fresh XDG directories. It returns the store and the environment that names it.
// The state directory is a short one, since a session's holder socket lies under it and a socket path has a length limit.
func openSessionStore(t *testing.T) (*store.Store, func(string) string) {
	t.Helper()
	st, getenv, _ := openSessionStorePath(t)
	return st, getenv
}

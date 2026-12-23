package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// upgradeHost is the invented host name of the controller, which --host names and the store stamps on the rows the
// controller runs.
const upgradeHost = "synthetic-upgrade-host"

// upgradePrompt is the prompt of the session in flight across the upgrade. The fake claude streams a turn it never
// finishes, so the session works until the test stops it.
const upgradePrompt = "STALL the session in flight across the upgrade"

// upgradeEnv sets the environment of the test's controller: a state directory, a config directory that holds no hosts
// file, and the home and claude directories. It returns the getenv that names them, and the root that holds them, which
// is removed when the test ends.
func upgradeEnv(t *testing.T) (func(string) string, string) {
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
	home := filepath.Join(root, "home")
	env := map[string]string{
		"XDG_STATE_HOME":      filepath.Join(root, "state"),
		"XDG_CONFIG_HOME":     filepath.Join(root, "config"),
		"HOME":                home,
		"CLAUDE_CONFIG_DIR":   filepath.Join(home, ".claude"),
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	return func(key string) string { return env[key] }, root
}

// upgradeSystemdRun is the fake systemd-run the controller's holders run under, as --holder-scope names it. It skips
// the scope's own arguments up to --unit and the unit's name, and runs the holder's argument vector in place. So each
// holder is a process of its own that survives the controller's shutdown, as a holder in a user scope does.
const upgradeSystemdRun = "#!/bin/sh\nwhile [ \"$1\" != \"--unit\" ]; do shift; done\nshift 2\nexec \"$@\"\n"

// upgradeSystemctl is the fake systemctl beside upgradeSystemdRun. Its stop exits with the status of a unit that is not
// loaded, since the fake systemd-run loads no scope, so the holders' scope stops are no errors.
const upgradeSystemctl = "#!/bin/sh\nexit 5\n"

// upgradeScope writes the fake systemd-run and systemctl under root, and returns the absolute path of the systemd-run,
// which the controller's --holder-scope names.
func upgradeScope(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "scope")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("make scope directory: %v", err)
	}
	for name, text := range map[string]string{"systemd-run": upgradeSystemdRun, "systemctl": upgradeSystemctl} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	return filepath.Join(dir, "systemd-run")
}

// openUpgradeStore opens the store at path, and returns it with the func that closes it, which may be called more than
// once. The test's cleanup closes it too, if it is still open.
func openUpgradeStore(t *testing.T, path string) (*store.Store, func() error) {
	t.Helper()
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	closeOnce := sync.OnceValue(st.Close)
	t.Cleanup(func() {
		if err := closeOnce(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return st, closeOnce
}

// upgradeController is one orreryd --sessions of the test's controller over the store.
type upgradeController struct {
	host     *sessionHost
	stop     func() error
	stopNode func()
}

// startUpgradeController starts the controller over st, with the flags of an orreryd whose hosts file names no host,
// and its socket under root. Its holders run under the fake systemd-run at scope, as an orreryd run under
// --holder-scope has them, so its shutdown detaches each session rather than stopping it. The node agent of the
// controller's machine, agent, takes the controller's Works over st, as the machine's one node does across an upgrade.
// Its stop ends it, once, and the test's cleanup ends it too if it still runs. Its stopNode ends the node's Take on st.
func startUpgradeController(
	t *testing.T, getenv func(string) string, st *store.Store, root, scope string, agent *node.Agent,
) *upgradeController {
	t.Helper()
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", testShell(t), "--claude", testClaude(t),
		"--socket", filepath.Join(root, "orreryd.sock"), "--host", upgradeHost, "--holder-scope", scope,
	}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.orrery = upgradeHost
	c := &upgradeController{}
	keeper := newTestKeeper(st, []string{upgradeHost}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, upgradeHost)
	c.stopNode = runAgentOn(t, keeper, upgradeHost, agent)
	opts.fleet = &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper}
	host, err := startSessions(t.Context(), opts, upgradeHost, st, &recordingRouter{},
		slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	c.host = host
	c.stop = sync.OnceValue(host.stop)
	t.Cleanup(func() {
		if err := c.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return c
}

// upgradeHolderSessions returns the sessions whose holders lie under the controller's state directory stateDir.
func upgradeHolderSessions(t *testing.T, stateDir string) []string {
	t.Helper()
	local := holderhost.NewLocal(holderhost.LocalConfig{StateDir: stateDir})
	ids, err := local.Sessions(t.Context())
	if err != nil {
		t.Fatalf("list holders under %s: %v", stateDir, err)
	}
	return ids
}

// TestUpgradeKeepsLocalWork runs a session on the controller's own host across an upgrade. The controller stops, and
// restarts under the upgraded orreryd over the same store and state directory, whose hosts file names no host. The session
// is re-adopted on the controller's host under the holder it had, and a new session then runs there too.
func TestUpgradeKeepsLocalWork(t *testing.T) {
	getenv, root := upgradeEnv(t)
	path := mustStorePath(t, getenv)
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	storetest.Seed(t, path)
	scope := upgradeScope(t, root)
	ctx := t.Context()

	st, closeStore := openUpgradeStore(t, path)
	// One node serves both controllers, as the controller's machine runs one node across an upgrade: its holders lie under
	// the state directory, and its Take is on whichever Keeper the store of the running orreryd gives it.
	agent := newNodeAgent(t, testShell(t), testClaude(t), scope, getenv)
	before := startUpgradeController(t, getenv, st, root, scope, agent)
	id, err := before.host.manager.Start(ctx, enginehost.StartRequest{Dir: t.TempDir(), Prompt: upgradePrompt})
	if err != nil {
		t.Fatalf("start a session before the upgrade: %v", err)
	}
	requireUpgradeSession(t, st, stateDir, id)
	holderBefore := upgradeHolder(t, getenv, id)
	if err := before.stop(); err != nil {
		t.Fatalf("stop controller before the upgrade: %v", err)
	}
	before.stopNode()
	if err := closeStore(); err != nil {
		t.Fatalf("close store before the upgrade: %v", err)
	}

	// The upgraded orreryd starts over the same store and state directory, with no hosts file, so the only host is the
	// controller's own.
	st, _ = openUpgradeStore(t, path)
	after := startUpgradeController(t, getenv, st, root, scope, agent)
	waittest.Until(t, nil, "session "+id+" live after the upgrade", func() bool {
		return slices.Contains(after.host.manager.Live(), id)
	})
	requireUpgradeSession(t, st, stateDir, id)
	if got := upgradeHolder(t, getenv, id); got != holderBefore {
		t.Errorf("holder of session %s after the upgrade is process %d, want the one it had, %d", id, got, holderBefore)
	}

	next, err := after.host.manager.Start(ctx, enginehost.StartRequest{Dir: t.TempDir(), Prompt: upgradePrompt})
	if err != nil {
		t.Fatalf("start a session after the upgrade: %v", err)
	}
	requireUpgradeSession(t, st, stateDir, next)
	for _, session := range []string{id, next} {
		if err := after.host.manager.Stop(ctx, session); err != nil {
			t.Errorf("stop session %s: %v", session, err)
		}
	}
}

// requireUpgradeSession fails the test unless session id is stored as working on the controller's host, and its holder
// lies under the controller's state directory stateDir.
func requireUpgradeSession(t *testing.T, st *store.Store, stateDir, id string) {
	t.Helper()
	row, err := st.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read engine row of session %s: %v", id, err)
	}
	if row.Host != upgradeHost || row.State != string(protocol.StateWorking) {
		t.Errorf("session %s is stored on host %q in state %q, want host %q working", id, row.Host, row.State, upgradeHost)
	}
	if !slices.Contains(upgradeHolderSessions(t, stateDir), id) {
		t.Errorf("the controller's state directory holds no holder of session %s", id)
	}
}

// upgradeHolder returns the pid of the holder of session id under the state directory getenv names.
func upgradeHolder(t *testing.T, getenv func(string) string, id string) int {
	t.Helper()
	holders, err := holder.HoldersDir(getenv)
	if err != nil {
		t.Fatalf("holders directory: %v", err)
	}
	dir, err := holder.SessionDir(holders, id)
	if err != nil {
		t.Fatalf("holder directory of session %s: %v", id, err)
	}
	pids, err := holder.ReadPids(dir)
	if err != nil {
		t.Fatalf("read the pids of the holder of session %s: %v", id, err)
	}
	return pids.Holder
}

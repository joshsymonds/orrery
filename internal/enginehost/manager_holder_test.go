package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/holdertest"
	"github.com/joshsymonds/orrery/internal/store"
)

// fakeSystemdRunPath returns the absolute path of the test's fake systemd-run, with a fake systemctl beside it.
func fakeSystemdRunPath(t *testing.T) string {
	t.Helper()
	return holdertest.FakeScope(t)
}

// scopeArgs returns the arguments that put a holder in its own user scope named unit, before the holder's argv.
func scopeArgs(unit string) []string {
	return []string{
		"--user", "--scope", "--collect", "--expand-environment=no", "-p", "OOMPolicy=continue",
		"--unit", unit,
	}
}

// shortRoot creates a temporary directory whose path is short enough for a socket path. A t.TempDir path carries the
// test name and can exceed sun_path's limit. The caller removes the root.
func shortRoot() (string, error) {
	root, err := os.MkdirTemp("", "hold")
	if err != nil {
		return "", fmt.Errorf("create short root: %w", err)
	}
	return root, nil
}

// holderRoot returns a short temporary state directory for the holders of a test. When the test ends, every holder
// still running under the root is stopped (stopHoldersAt), and then the root is removed. The cleanup is registered
// here, before any manager the test makes over the root registers its Close, so it runs after that Close, which
// detaches a session under a scope or on another host and leaves its holder running.
func holderRoot(t *testing.T) string {
	t.Helper()
	root, err := shortRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		stopHoldersAt(t, root)
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	return root
}

// stopHolders registers the stop of every holder still running under each state dir in roots when the test ends
// (stopHoldersAt). A test registers it before the manager or host whose Close leaves holders running there, so it runs
// after that Close.
func stopHolders(t *testing.T, roots ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, root := range roots {
			stopHoldersAt(t, root)
		}
	})
}

// stopHoldersAt stops the holder of each session directory under root's holders directory and empties it, as
// holder.Clear does. A holder detaches from the test binary, so one left running outlives the test run. A root with no
// holders directory holds none.
func stopHoldersAt(t *testing.T, root string) {
	t.Helper()
	dirs, err := os.ReadDir(filepath.Join(root, "holders"))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.Errorf("list the holders under %s: %v", root, err)
		return
	}
	ctx := context.WithoutCancel(t.Context())
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		if err := holder.Clear(ctx, filepath.Join(root, "holders", dir.Name())); err != nil {
			t.Errorf("stop the holder in %s: %v", dir.Name(), err)
		}
	}
}

// holderDir returns the directory of the holder of session id under the state dir root.
func holderDir(t *testing.T, root, id string) string {
	t.Helper()
	dir, err := holder.SessionDir(filepath.Join(root, "holders"), id)
	if err != nil {
		t.Fatalf("holder dir of session %s: %v", id, err)
	}
	return dir
}

// holderSocket returns the socket of the holder of session id under the state dir root.
func holderSocket(t *testing.T, root, id string) string {
	t.Helper()
	sock, err := holder.SocketPath(holderDir(t, root, id))
	if err != nil {
		t.Fatalf("holder socket of session %s: %v", id, err)
	}
	return sock
}

// closeAndClear closes m, then stops the holder of session id under root if one still runs, and empties its directory.
// Close detaches sessions under a scope, so a test ends the holders it leaves running this way. Closing first means no
// live session's process removes the holder directory while it is cleared.
func closeAndClear(t *testing.T, m *Manager, root, id string) {
	t.Helper()
	m.Close()
	ctx := context.WithoutCancel(t.Context())
	if err := holder.Clear(ctx, holderDir(t, root, id)); err != nil {
		t.Errorf("clear holder of session %s: %v", id, err)
	}
}

// newHolderManager returns a manager like newTestManager whose sessions run their holders under scope
// with state dir stateDir. Its environment is a PATH, a HOME of its own, and environ.
func newHolderManager(t *testing.T, scope, stateDir string, environ ...string) (*Manager, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := newHostedManager(t, Config{
		Shell:       sh,
		Claude:      fakeClaudePath(t),
		Environ:     append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, environ...),
		Writer:      writer,
		Now:         fixedClock,
		Store:       s,
		HolderScope: scope,
		StateDir:    stateDir,
	})
	t.Cleanup(m.Close)
	return m, path
}

// recordedArgs returns the arguments the fake systemd-run recorded in path, one per line.
func recordedArgs(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the fake systemd-run's record: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestStartWithHolderScopeRunsSessionUnderScopedHolder(t *testing.T) {
	t.Parallel()
	root := holderRoot(t)
	record := filepath.Join(t.TempDir(), "argv")
	m, path := newHolderManager(t, fakeSystemdRunPath(t), root, "FAKE_SYSTEMD_RUN_ARGS="+record)
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { closeAndClear(t, m, root, id) })
	waitHistory(t, engineOf(m), path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})

	orrery, err := exec.LookPath("orrery")
	if err != nil {
		t.Fatalf("find orrery: %v", err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	child, err := session.Command(session.Config{
		Shell:          sh,
		Claude:         fakeClaudePath(t),
		Dir:            dir,
		PermissionMode: holderhost.PermissionMode,
		Name:           id,
		Settings: cronSettingsWant(
			"",
			orrery,
		),
		AppendSystemPrompt: activityHint,
		DisallowedTools:    []string{"Skill(goal)"},
	})
	if err != nil {
		t.Fatalf("session command: %v", err)
	}
	got := recordedArgs(t, record)
	units := launchedScopeUnits(t, got, id)
	if len(units) != 1 {
		t.Fatalf("launched scopes %q, want one", units)
	}
	want := append(scopeArgs(units[0]), orrery, "holder", "--session", id, "--state-dir", root, "--", child.Path)
	want = append(want, child.Args...)
	if !slices.Equal(got, want) {
		t.Fatalf("systemd-run argv %q, want %q", got, want)
	}
}

func TestStartWithHolderScopeFailureFailsWithItsReasonAndRunsNoClaude(t *testing.T) {
	t.Parallel()
	const reason = "fake systemd-run refused the scope"
	root := holderRoot(t)
	m, path := newHolderManager(t, fakeSystemdRunPath(t), root, "FAKE_SYSTEMD_RUN_FAIL="+reason)
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	history := waitHistory(t, engineOf(m), path, id, "the failed state", func(h store.EngineHistory) bool {
		return h.State == "failed"
	})
	failure := ""
	for _, fields := range changedFields(t, history) {
		if fields["reason"] != "" {
			failure = fields["reason"]
		}
	}
	if !strings.Contains(failure, reason) {
		t.Fatalf("failed reason %q does not carry systemd-run's reason %q", failure, reason)
	}
	if _, err := os.Stat(filepath.Join(dir, "fakeclaude.pid")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("fake claude ran after systemd-run failed: stat = %v", err)
	}
}

func TestCloseWithHolderScopeLeavesSessionRunning(t *testing.T) {
	t.Parallel()
	root := holderRoot(t)
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	sink := &fakeSink{}
	m := newStateManager(t, s, writer, sink, fakeSystemdRunPath(t), root, nil)
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "STALL"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { closeAndClear(t, m, root, id) })
	waitUntil(
		t,
		engineOf(m),
		"the stalled block's unfinished text",
		func() bool { return countRows(t, path, "engine_text") == 1 },
	)
	pid := fakePID(t, dir)

	m.Close()

	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("fake claude %d is not running after Close: %v", pid, err)
	}
	conn, err := holder.Dial(t.Context(), holderSocket(t, root, id))
	if err != nil {
		t.Fatalf("holder of session %s does not answer hello after Close: %v", id, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close holder connection: %v", err)
	}
	row, err := s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession: %v", err)
	}
	if row.State != "working" || row.Reason != "" {
		t.Fatalf("running session after Close = state %q reason %q, want working with no reason", row.State, row.Reason)
	}
	if n := countRows(t, path, "engine_text"); n != 1 {
		t.Fatalf("unfinished text rows after Close = %d, want 1", n)
	}
	if got := sink.got(); len(got) != 0 {
		t.Fatalf("notices after Close = %+v, want none", got)
	}
}

func TestCloseWithoutHolderScopeEndsSession(t *testing.T) {
	t.Parallel()
	m, path := newHolderManager(t, "", "")
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first reply block and the turn's end", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1") && h.State == "done"
	})
	pid := fakePID(t, dir)

	m.Close()

	requireGone(t, pid)
	if got := historyOf(t, path, id).State; got != "done" {
		t.Fatalf("session state after Close = %q, want done", got)
	}
}

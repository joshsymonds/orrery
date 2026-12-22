package enginehost

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// The calls a closeSilentHost can leave unanswered.
const (
	callWorktreeAdd    = "worktree add"
	callWorktreeRemove = "worktree remove"
	callReadModule     = "read go.mod"
)

// closeSilentHost is the local host, except that it does not answer the calls silent names until answers closes: each
// returns only when its ctx ends. A silent worktree add is carried out, and only its answer is lost. A silent removal or
// read never reaches the host. asked receives the ctx error each silent call arrives with.
type closeSilentHost struct {
	hostexec.Host

	silent  []string
	asked   chan error
	answers chan struct{}
}

func newCloseSilentHost(silent ...string) *closeSilentHost {
	return &closeSilentHost{
		Host: hostexec.NewLocal(), silent: silent, asked: make(chan error, 16), answers: make(chan struct{}),
	}
}

// answer returns nil once the host answers call, and ctx's error when ctx ends first.
func (h *closeSilentHost) answer(ctx context.Context, call string) error {
	for _, silent := range h.silent {
		if silent != call {
			continue
		}
		h.asked <- ctx.Err()
		select {
		case <-h.answers:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (h *closeSilentHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if len(call.Args) < 2 {
		return h.Host.Git(ctx, call)
	}
	switch op := call.Args[0] + " " + call.Args[1]; op {
	case callWorktreeAdd:
		out, err := h.Host.Git(ctx, call)
		return out, errors.Join(err, h.answer(ctx, op))
	case callWorktreeRemove:
		if err := h.answer(ctx, op); err != nil {
			return nil, err
		}
	}
	return h.Host.Git(ctx, call)
}

func (h *closeSilentHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if filepath.Base(path) == "go.mod" {
		if err := h.answer(ctx, callReadModule); err != nil {
			return nil, err
		}
	}
	return h.Host.ReadFile(ctx, path)
}

// oneHost resolves every name to one host.
type oneHost struct{ host hostexec.Host }

func (h oneHost) Host(string) (hostexec.Host, error) { return h.host, nil }

// nodeCheckOn returns a fixture whose checks run on host, and the buffer they log to, which is read after Close.
func nodeCheckOn(t *testing.T, host hostexec.Host) (nodeCheckFixture, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	return nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Hosts = oneHost{host: host}
		cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	}), logs
}

// restarted returns f with the NodeChecks a restarted orreryd has: the same store and directories, on host.
func (f nodeCheckFixture) restarted(t *testing.T, host hostexec.Host) nodeCheckFixture {
	t.Helper()
	ended := make(chan error, 4)
	f.checks = NewNodeChecks(NodeChecksConfig{
		Store: nodeCheckStore{Store: f.st, ended: ended}, Hosts: oneHost{host: host}, Pools: f.pools,
		Environ: f.checks.environ, StateDir: filepath.Dir(f.checks.worktrees), GateStateDir: f.checks.gateStateDir,
	})
	f.ended = ended
	t.Cleanup(f.checks.Close)
	return f
}

// TestNodeChecksCloseEndsTheRemovalOfAnEndedChecksWorktree closes the checks while a host that does not answer is asked
// to remove the worktree of a check whose gate ran. Close returns, the check keeps the exit, output and module it ended
// with, its holder is cleared once that is stored, and the worktree left is logged.
func TestNodeChecksCloseEndsTheRemovalOfAnEndedChecksWorktree(t *testing.T) {
	t.Parallel()
	host := newCloseSilentHost(callWorktreeRemove)
	f, logs := nodeCheckOn(t, host)
	stepGitTestWrite(t, f.repo, "go.mod", "module example.com/synthetic/closed\n")
	check := nodeCheckOf(f.head, 60, "/bin/sh", "-c", "echo out; exit 3")
	if _, err := f.checks.Run(t.Context(), check); err != nil {
		t.Fatalf("Run: %v", err)
	}
	<-host.asked

	f.checks.Close()

	got := nodeCheckStored(t, f.st)
	if got.State != store.NodeEnded || got.Exit != 3 || got.Stdout != "out\n" || got.NotRun != "" ||
		got.Stopped != "" ||
		got.Module != "example.com/synthetic/closed" ||
		got.Grant != "grant-1" {
		t.Errorf("stored check = %+v, want ended under grant-1 with exit 3, its output and its module", got)
	}
	requireDirGone(t, nodeCheckHolderDir(t, f.checks, check))
	worktree := filepath.Join(f.checks.worktrees, nodeCheckID)
	if _, err := os.Lstat(filepath.Join(worktree, ".git")); err != nil {
		t.Errorf("worktree the host never removed: %v, want it left whole", err)
	}
	if text := logs.String(); !strings.Contains(text, "node check cleanup failed") ||
		!strings.Contains(text, worktree) {
		t.Errorf("logs = %q, want the worktree left at %s", text, worktree)
	}
}

// TestNodeChecksRemovalOutlivesItsCaller cancels the caller of a check while its worktree's removal waits for the host.
// The removal goes on, and removes the worktree once the host answers.
func TestNodeChecksRemovalOutlivesItsCaller(t *testing.T) {
	t.Parallel()
	host := newCloseSilentHost(callWorktreeRemove)
	f, _ := nodeCheckOn(t, host)
	caller, callerGoes := context.WithCancel(t.Context())
	defer callerGoes()
	if _, err := f.checks.Run(caller, nodeCheckOf(f.head, 60, "/bin/sh", "-c", "exit 0")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := <-host.asked; err != nil {
		t.Errorf("the removal's ctx = %v, want it live", err)
	}
	callerGoes()
	close(host.answers)
	nodeCheckEnded(t, f.ended)
	if got := nodeCheckStored(t, f.st); got.State != store.NodeEnded || got.Exit != 0 || got.NotRun != "" {
		t.Errorf("stored check = %+v, want ended with exit 0", got)
	}
	if _, err := os.Lstat(filepath.Join(f.checks.worktrees, nodeCheckID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree after the host answered: %v, want it removed", err)
	}
}

// TestNodeChecksCloseLeavesAnUnlaunchedCheckToARestart closes the checks twice on a host that does not answer: while the
// answer to a worktree add is lost, and while a restart clears the worktree that add made. Each Close returns with the
// check still running and no grant asked for, and the restart whose host answers clears the worktree and runs the check
// once.
func TestNodeChecksCloseLeavesAnUnlaunchedCheckToARestart(t *testing.T) {
	t.Parallel()
	host := newCloseSilentHost(callWorktreeAdd, callWorktreeRemove)
	f, _ := nodeCheckOn(t, host)
	ran := filepath.Join(t.TempDir(), "ran")
	check := nodeCheckOf(f.head, 60, "/bin/sh", "-c", "echo ran >> "+ran)
	worktree := filepath.Join(f.checks.worktrees, nodeCheckID)
	left := func(when string) {
		t.Helper()
		if got := nodeCheckStored(t, f.st); got.State != store.NodeRunning || got.Grant != "" || got.NotRun != "" {
			t.Fatalf("stored check after Close %s = %+v, want it running with no grant", when, got)
		}
		if n := len(f.pools.requested()); n != 0 {
			t.Fatalf("grant requests after Close %s = %d, want none", when, n)
		}
		if _, err := os.Lstat(filepath.Join(worktree, ".git")); err != nil {
			t.Fatalf("worktree after Close %s: %v, want the one the host made", when, err)
		}
	}
	if _, err := f.checks.Run(t.Context(), check); err != nil {
		t.Fatalf("Run: %v", err)
	}
	<-host.asked
	f.checks.Close()
	left("during its worktree add")

	host = newCloseSilentHost(callWorktreeRemove)
	f = f.restarted(t, host)
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-host.asked
	f.checks.Close()
	left("during the clear of its worktree")

	f = f.restarted(t, hostexec.NewLocal())
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	nodeCheckEnded(t, f.ended)
	if got := nodeCheckStored(t, f.st); got.State != store.NodeEnded || got.Exit != 0 || got.NotRun != "" {
		t.Errorf("stored check after the restart = %+v, want ended with exit 0", got)
	}
	if n := evidenceReadoptLines(t, ran); n != 1 {
		t.Errorf("the check ran %d times, want once", n)
	}
	if _, err := os.Lstat(worktree); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("worktree after the restart: %v, want it removed", err)
	}
}

// TestNodeChecksCloseEndsTheReadOfAModule closes the checks while a host that does not answer is asked for the go.mod of
// a check's repository. Close returns and the check is left running, so a restart records it with its module.
func TestNodeChecksCloseEndsTheReadOfAModule(t *testing.T) {
	t.Parallel()
	const module = "example.com/synthetic/unread"
	host := newCloseSilentHost(callReadModule)
	f, _ := nodeCheckOn(t, host)
	stepGitTestWrite(t, f.repo, "go.mod", "module "+module+"\n")
	check := nodeCheckOf(f.head, 60, "/bin/sh", "-c", "exit 4")
	if err := f.st.AddNodeCheck(t.Context(), check, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("store AddNodeCheck: %v", err)
	}
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-host.asked
	f.checks.Close()
	if got := nodeCheckStored(t, f.st); got.State != store.NodeRunning {
		t.Fatalf("stored check after Close = %+v, want it running", got)
	}

	f = f.restarted(t, hostexec.NewLocal())
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	nodeCheckEnded(t, f.ended)
	if got := nodeCheckStored(t, f.st); got.State != store.NodeEnded || got.Exit != 4 || got.Module != module {
		t.Errorf("stored check after the restart = %+v, want exit 4 with module %s", got, module)
	}
}

// TestNodeChecksCloseLeavesALiveGateToTheNextRestart detaches a check's gate, then closes a restart whose host does not
// answer it before the gate is taken up. The gate runs on under its holder, and the next restart records its exit, output
// and module under the grant it held, without a second launch or grant.
func TestNodeChecksCloseLeavesALiveGateToTheNextRestart(t *testing.T) {
	t.Parallel()
	const module = "example.com/synthetic/live"
	f := nodeCheckSetup(t)
	stepGitTestWrite(t, f.repo, "go.mod", "module "+module+"\n")
	started := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	check := nodeCheckOf(f.head, 60, nodeCheckReadoptScript(started, release)...)
	if err := f.st.AddNodeCheck(t.Context(), check, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("store AddNodeCheck: %v", err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.checks.drive(ctx, f.repo, check)
	}()
	gateWaitFile(t, started, done)
	cancel(errGateDetach)
	<-done
	granted := len(f.pools.requested())

	host := newCloseSilentHost(callReadModule)
	f = f.restarted(t, host)
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume on the silent host: %v", err)
	}
	<-host.asked
	f.checks.Close()
	if got := nodeCheckStored(t, f.st); got.State != store.NodeRunning || got.Grant != "grant-1" {
		t.Fatalf("stored check after Close = %+v, want it running under grant-1", got)
	}
	if n := len(f.pools.requested()); n != granted {
		t.Fatalf("grant requests after Close = %d, want the %d made before it", n, granted)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	holderDir := nodeCheckHolderDir(t, f.checks, check)
	gateWaitExit(t, holderDir)
	gateWaitLockFree(t, holderDir)
	f = f.restarted(t, hostexec.NewLocal())
	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	nodeCheckEnded(t, f.ended)
	got := nodeCheckStored(t, f.st)
	if got.State != store.NodeEnded || got.Exit != 3 || got.Stdout != "done\n" || got.NotRun != "" ||
		got.Module != module || got.Grant != "grant-1" {
		t.Errorf("stored check = %+v, want exit 3, its output and module %s under grant-1", got, module)
	}
	if n := evidenceReadoptLines(t, started); n != 1 {
		t.Errorf("the gate ran %d times, want once", n)
	}
}

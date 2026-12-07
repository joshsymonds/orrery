package enginehost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// moveTestRoots is a RootLister that lists the roots it holds.
type moveTestRoots []string

// Roots returns the roots that moveTestRoots holds.
func (r moveTestRoots) Roots(context.Context) ([]string, error) {
	return r, nil
}

// rootedGitHost is a rootedHost that runs git only in directories under its roots, as a remote host does. A checkout the
// controller holds at its own path is not found on it, so a ruling that moves a gate there clones the origin under its
// root.
type rootedGitHost struct {
	rootedHost
}

// Git runs git as the local host does, in a directory under the host's roots. Any other directory is refused.
func (h rootedGitHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if err := h.check(call.Dir); err != nil {
		return nil, err
	}
	return h.Host.Git(ctx, call)
}

// moveTestRepo makes an origin with two commits on main, and the controller's checkout of it. It returns the origin, the
// checkout, and the first commit, which is not the checkout's HEAD.
func moveTestRepo(t *testing.T) (string, string, string) {
	t.Helper()
	seed := stepGitTestRepo(t)
	first := stepGitTestRun(t, seed, "rev-parse", "HEAD")
	stepGitTestWrite(t, seed, "NOTES", "second\n")
	stepGitTestRun(t, seed, "add", "NOTES")
	stepGitTestRun(t, seed, "commit", "-q", "-m", "second")
	origin := filepath.Join(t.TempDir(), "origin.git")
	stepGitTestRun(t, seed, "clone", "-q", "--bare", seed, origin)
	checkout := filepath.Join(t.TempDir(), "orrery")
	stepGitTestRun(t, seed, "clone", "-q", origin, checkout)
	return origin, checkout, first
}

// TestExceptionalRunChoicesMoveReadiesRunOnNamedHost: a ruling that moves a gate to host b readies the gate's place
// there. The origin is cloned under b's root, the worktree is added at the revision under the state directory, and its
// Remove removes it.
func TestExceptionalRunChoicesMoveReadiesRunOnNamedHost(t *testing.T) {
	t.Parallel()
	origin, repo, first := moveTestRepo(t)
	rootB := t.TempDir()
	stateDir := filepath.Join(rootB, "state")
	from := hostexec.NewLocal()
	hostB := rootedGitHost{rootedHost{Host: hostexec.NewLocal(), roots: []string{rootB}}}
	hosts := hostexec.Map{"a": from, "b": hostB}
	roots := map[string]hostrepo.RootLister{"b": moveTestRoots{rootB}}

	moved, err := gateMoveReady(t.Context(), hosts, roots, from, "b", repo, first, stateDir)
	if err != nil {
		t.Fatalf("gateMoveReady: %v", err)
	}
	if moved.Name != "b" {
		t.Fatalf("moved to %q, want host b", moved.Name)
	}
	if _, ok := moved.Host.(rootedGitHost); !ok {
		t.Fatalf("the moved host is %T, want host b's rooted host", moved.Host)
	}
	clone := filepath.Join(rootB, filepath.Base(repo))
	if got := stepGitTestRun(t, clone, "remote", "get-url", "origin"); got != origin {
		t.Fatalf("origin of the clone under b's root = %s, want %s", got, origin)
	}
	if dir := filepath.Dir(moved.Dir); dir != filepath.Join(stateDir, gateMovedDirName) {
		t.Fatalf("the worktree is under %s, want %s", dir, filepath.Join(stateDir, gateMovedDirName))
	}
	if got := stepGitTestRun(t, moved.Dir, "rev-parse", "HEAD"); got != first {
		t.Fatalf("the worktree is at %s, want the revision %s", got, first)
	}
	if err = moved.Remove(t.Context()); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, statErr := os.Stat(moved.Dir); !os.IsNotExist(statErr) {
		t.Fatalf("the worktree %s is still there after Remove: %v", moved.Dir, statErr)
	}
	if list := stepGitTestRun(t, clone, "worktree", "list", "--porcelain"); strings.Contains(list, moved.Dir) {
		t.Fatalf("git still lists the removed worktree %s:\n%s", moved.Dir, list)
	}
}

// TestExceptionalRunChoicesMoveToHostWithoutRootsFails: a move to a host that has no roots to hold a checkout under
// fails, and the error names the host.
func TestExceptionalRunChoicesMoveToHostWithoutRootsFails(t *testing.T) {
	t.Parallel()
	_, repo, first := moveTestRepo(t)
	from := hostexec.NewLocal()
	hosts := hostexec.Map{"b": hostexec.NewLocal()}

	_, err := gateMoveReady(t.Context(), hosts, map[string]hostrepo.RootLister{}, from, "b", repo, first, t.TempDir())
	if err == nil {
		t.Fatal("gateMoveReady to a host with no roots succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "host b") || !strings.Contains(err.Error(), "no roots") {
		t.Fatalf("error %q does not name host b and why it failed", err)
	}
}

// TestExceptionalRunChoicesMoveOfferedByGateCallers: the gate of a step's done check, of a node check and of an evidence
// capture each carries a Move, so a ruling that names a host can move any of them there.
func TestExceptionalRunChoicesMoveOfferedByGateCallers(t *testing.T) {
	t.Parallel()
	_, repo, first := moveTestRepo(t)
	from := hostexec.NewLocal()
	hosts := hostexec.Map{"a": from, "b": from}
	roots := map[string]hostrepo.RootLister{"b": moveTestRoots{t.TempDir()}}
	// The step's start is read from a clock that is fixed for the test.
	now := func() time.Time { return time.Unix(0, 0) }

	step := newStepRun(stepRunConfig{
		id: "step-1", host: from, dir: repo, start: first, gate: []string{"/bin/true"}, hosts: hosts, roots: roots,
		stateDir: t.TempDir(), now: now,
	})
	step.roundCommit = first
	checks := NewNodeChecks(NodeChecksConfig{Hosts: hosts, Roots: roots, StateDir: t.TempDir()})
	check := store.NodeCheck{ID: "check-1", Argv: []string{"/bin/true"}, Revision: first, Limit: 1}
	captures := NewCaptures(CapturesConfig{Hosts: hosts, Roots: roots, StateDir: t.TempDir()})
	item := evidence.Item{Capture: []string{"/bin/true"}, Limit: 1}
	worktree := filepath.Join(t.TempDir(), "worktree")

	gates := map[string]gateRun{
		"step's done check": step.doneGateRun(1),
		"node check":        checks.checkGate(from, repo, worktree, check, nil),
		"evidence capture":  captures.captures.on(from).captureRunGate(repo, first, worktree, "capture-1", item, nil),
	}
	for name, gate := range gates {
		if gate.Move == nil {
			t.Errorf("the gate of the %s has no Move, so a ruling cannot move it", name)
		}
	}

	// A step re-adopted after a restart has the Steps' hosts and roots, as a fresh step has, so its done gate moves to a
	// named host too.
	t.Run("re-adopted step's done gate moves to the named host", func(t *testing.T) {
		t.Parallel()
		_, stepRepo, stepFirst := moveTestRepo(t)
		rootB := t.TempDir()
		hostB := rootedGitHost{rootedHost{Host: hostexec.NewLocal(), roots: []string{rootB}}}
		steps := &Steps{
			store:        readoptTurnStore{},
			hosts:        hostexec.Map{"a": from, "b": hostB},
			roots:        map[string]hostrepo.RootLister{"b": moveTestRoots{rootB}},
			gateStateDir: filepath.Join(rootB, "state"),
			now:          now,
		}
		row := store.StepRow{
			ID: "0123456789abcdef0123456789abcdef", Host: "a", Workspace: stepRepo, Revision: stepFirst,
			Gate: []string{"/bin/true"},
		}
		run, err := steps.readoptRun(t.Context(), row)
		if err != nil {
			t.Fatalf("readoptRun of a writing step: %v", err)
		}
		run.roundCommit = stepFirst
		doneGate := run.doneGateRun(1)
		if doneGate.Move == nil {
			t.Fatal("the done gate of a re-adopted step has no Move, so a ruling cannot move it")
		}
		moved, err := doneGate.Move(t.Context(), "b")
		if err != nil {
			t.Fatalf("Move to host b: %v", err)
		}
		if !strings.HasPrefix(moved.Dir, rootB+string(filepath.Separator)) {
			t.Fatalf("the worktree %s is not under host b's root %s", moved.Dir, rootB)
		}
		if err = moved.Remove(t.Context()); err != nil {
			t.Fatalf("Remove: %v", err)
		}
	})
}

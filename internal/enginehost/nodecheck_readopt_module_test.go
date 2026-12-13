package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestNodeCheckReadoptStoresModule detaches the gate of a check in a repository whose go.mod names a module, then lets the
// gate end under its holder. Resume readopts the gate under its stored grant, and ends the check with the gate's exit and
// the module the repository's go.mod names, as a check that drive ran is.
func TestNodeCheckReadoptStoresModule(t *testing.T) {
	t.Parallel()
	const module = "example.com/synthetic/readopt"
	f := nodeCheckSetup(t)
	stepGitTestWrite(t, f.repo, "go.mod", "module "+module+"\n\ngo 1.22\n")
	started := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	check := nodeCheckOf(f.head, 60, nodeCheckReadoptScript(started, release)...)
	if err := f.st.AddNodeCheck(t.Context(), check, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("store AddNodeCheck: %v", err)
	}

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, runErr = f.checks.run(ctx, hostexec.NewLocal(), "", f.repo, &check)
	}()
	gateWaitFile(t, started, done)
	cancel(errGateDetach)
	evidenceCaptureWait(t, done)
	if !errors.Is(runErr, errGateDetach) {
		t.Fatalf("detached run = %v, want errGateDetach", runErr)
	}
	// A restart removes the worktree directory, which readopt re-adds.
	if err := os.RemoveAll(filepath.Join(f.checks.worktrees, nodeCheckID)); err != nil {
		t.Fatalf("remove the worktree directory: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	holderDir := nodeCheckHolderDir(t, f.checks, check)
	gateWaitExit(t, holderDir)
	gateWaitLockFree(t, holderDir)

	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	nodeCheckEnded(t, f.ended)
	got := nodeCheckStored(t, f.st)
	if got.State != store.NodeEnded || got.Exit != 3 || got.TimedOut || got.NotRun != "" {
		t.Fatalf("stored check = %+v, want ended with exit 3", got)
	}
	if got.Module != module {
		t.Fatalf("stored module = %q, want %q", got.Module, module)
	}
}

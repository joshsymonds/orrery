package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// nodeCheckStepID is the id of the step the step check tests run a check of.
const nodeCheckStepID = "4123456789abcdef0123456789abcdef"

// addNodeCheckStep stores a read-only step of no epic whose workspace is repo, the step a test run check belongs to.
func addNodeCheckStep(t *testing.T, st *store.Store, repo string) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: nodeCheckStepID, Dir: repo, State: "working", Kind: store.KindStep},
		store.StepAdd{
			ID: nodeCheckStepID, Agent: "reviewer", Prompt: "review it", Schema: stepLoopSchema, Workspace: repo,
			Revision: "HEAD", DoneValue: "done", ReadOnly: true,
		},
	}, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("add step row: %v", err)
	}
}

// TestNodeChecksStepCheckRunsInItsStepsWorkspace: a check that names a step and no epic runs in a worktree of the
// step's workspace at its revision, on the step's host, in its sandbox, and Await returns it once it has ended.
func TestNodeChecksStepCheckRunsInItsStepsWorkspace(t *testing.T) {
	t.Parallel()
	systemdRun, _, _ := fakeSandbox(t, fakeSandboxScript)
	home := t.TempDir()
	f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Sandbox = systemdRun
		cfg.Environ = append(cfg.Environ, "HOME="+home)
	})
	addNodeCheckStep(t, f.st, f.repo)
	check := store.NodeCheck{
		ID: nodeCheckID, Step: nodeCheckStepID, Path: testRunPath(nodeCheckStepID, 1), Revision: f.head,
		Argv: []string{"sh", "-c", "git rev-parse HEAD; pwd > ran.txt"}, Limit: 60,
	}

	if _, err := f.checks.Run(t.Context(), check); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := f.checks.Await(t.Context(), nodeCheckID)
	if err != nil {
		t.Fatalf("Await: %v", err)
	}
	if got.State != store.NodeEnded || got.NotRun != "" || got.Exit != 0 || got.Stdout != f.head+"\n" {
		t.Fatalf("awaited check = %+v, want ended with exit 0 and the step workspace's commit %s", got, f.head)
	}
	if got.Step != nodeCheckStepID || got.Epic != "" {
		t.Errorf("awaited check step %q epic %q, want the step and no epic", got.Step, got.Epic)
	}
	if _, err = os.Lstat(filepath.Join(f.repo, "ran.txt")); err == nil {
		t.Errorf("ran.txt in the step's workspace, want the check to run in its own worktree")
	}
}

// TestNodeChecksAwaitOfACheckWithNoDriveReturnsItAtOnce: a check that did not run has no drive, so Await returns it as
// it is stored.
func TestNodeChecksAwaitOfACheckWithNoDriveReturnsItAtOnce(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	addNodeCheckStep(t, f.st, f.repo)
	check := store.NodeCheck{
		ID: nodeCheckID, Step: nodeCheckStepID, Path: testRunPath(nodeCheckStepID, 1), Revision: "no-such-ref",
		Argv: []string{"sh", "-c", "true"}, Limit: 60, NotRun: "revision no-such-ref does not resolve",
	}
	if _, err := f.checks.Run(t.Context(), check); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := f.checks.Await(t.Context(), nodeCheckID)
	if err != nil || got.State != store.NodeEnded || got.NotRun != check.NotRun {
		t.Fatalf("Await = %+v, %v, want the ended check that did not run", got, err)
	}
}

// TestNodeChecksAwaitAfterCloseIsRefused: once Close has ended the drives, which leave their checks for a restart,
// Await says so rather than read a check that is left running.
func TestNodeChecksAwaitAfterCloseIsRefused(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	f.checks.Close()
	if _, err := f.checks.Await(t.Context(), nodeCheckID); !errors.Is(err, errNodeChecksClosed) {
		t.Fatalf("Await after Close = %v, want errNodeChecksClosed", err)
	}
}

// TestNodeChecksResumeEndsATestRunOfAnEndedStep: a test run left running by a restart whose step has since ended, as
// a restart ends a gate step with test runs in flight, is not run on, since nothing would read it: Resume ends it as a
// check that did not run, saying why, asks for no grant and leaves no worktree.
func TestNodeChecksResumeEndsATestRunOfAnEndedStep(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	addNodeCheckStep(t, f.st, f.repo)
	ended := []store.EngineOp{store.StepEnd{ID: nodeCheckStepID, End: stepRestartedEnd}}
	if err := f.st.ApplyEngine(t.Context(), ended, time.Unix(1700000001, 0)); err != nil {
		t.Fatalf("end the step: %v", err)
	}
	check := store.NodeCheck{
		ID: nodeCheckID, Step: nodeCheckStepID, Path: testRunPath(nodeCheckStepID, 1), Revision: f.head,
		Argv: []string{"/bin/sh", "-c", "echo ran > ran.txt"}, Limit: 60,
	}
	if err := f.st.AddNodeCheck(t.Context(), check, time.Unix(1700000002, 0)); err != nil {
		t.Fatalf("store AddNodeCheck: %v", err)
	}

	if err := f.checks.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	nodeCheckEnded(t, f.ended)
	got := nodeCheckStored(t, f.st)
	want := "its step " + nodeCheckStepID + " ended engine_restarted before the run finished, so nothing would read it"
	if got.State != store.NodeEnded || got.NotRun != want {
		t.Fatalf("stored check = %+v, want ended not run with %q", got, want)
	}
	if n := len(f.pools.requested()); n != 0 {
		t.Errorf("grant requests = %d, want none for an orphaned test run", n)
	}
	if _, err := os.Lstat(filepath.Join(f.checks.worktrees, nodeCheckID)); err == nil {
		t.Errorf("a worktree is left for the orphaned test run")
	}
}

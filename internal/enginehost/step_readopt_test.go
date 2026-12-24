package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepsRig is a manager and the Steps that start its steps, over one store. The manager's sessions hold their holders
// under root.
type stepsRig struct {
	manager   *Manager
	steps     *Steps
	store     *store.Store
	path      string
	root      string
	worktrees string
	environ   []string
	applier   *crashApplier
	// configure, when set, changes the config of each Steps newRigSteps builds, a restarted one among them.
	configure func(*StepsConfig)
}

// newStepsRig returns a rig whose manager runs steps and whose Steps starts them with no Haiku. Its sessions also run
// under the entries of environ. Its holders are cleared when the test ends.
func newStepsRig(t *testing.T, environ ...string) stepsRig {
	t.Helper()
	s, path := openStore(t)
	root := holderRoot(t)
	t.Cleanup(func() { clearHolderDirs(t, root) })
	applier := &crashApplier{inner: s}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	home := t.TempDir()
	writeStepAgents(t, home)
	rig := stepsRig{
		store: s, path: path, root: root, worktrees: t.TempDir(),
		environ: append([]string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + stepConfigHome(home),
		}, environ...),
		applier: applier,
	}
	rig.manager = newRigManager(t, rig, writer)
	rig.steps = newRigSteps(t, rig, rig.manager, writer, rig.environ, slog.New(slog.DiscardHandler))
	return rig
}

// newRigManager returns a manager over rig's store and state directory that runs steps through rig's environment, with
// writer. Close runs at the end of the test.
func newRigManager(t *testing.T, rig stepsRig, writer *Writer) *Manager {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	m := newHostedManager(t, Config{
		Shell:       sh,
		Claude:      fakeClaudePath(t),
		Environ:     rig.environ,
		Writer:      writer,
		Now:         fixedClock,
		Notifier:    &fakeSink{},
		Store:       rig.store,
		HolderScope: fakeSystemdRunPath(t),
		StateDir:    rig.root,
	})
	t.Cleanup(m.Close)
	return m
}

// newRigSteps returns a Steps over rig's store that starts its steps through sessions and writes through writer, under
// environ, and logs to logger. It is closed at cleanup.
func newRigSteps(
	t *testing.T, rig stepsRig, sessions stepSessions, writer *Writer, environ []string, logger *slog.Logger,
) *Steps {
	t.Helper()
	cfg := StepsConfig{
		Sessions:  sessions,
		Store:     rig.store,
		Writer:    writer,
		Worktrees: rig.worktrees,
		Environ:   environ,
		Logger:    logger,
	}
	if rig.configure != nil {
		rig.configure(&cfg)
	}
	steps := NewSteps(cfg)
	t.Cleanup(steps.Close)
	return steps
}

// crash ends the manager of rig as a crash leaves it: the store refuses every later batch, and the manager's sessions
// detach, leaving their holders running.
func (r stepsRig) crash() {
	r.applier.refuse()
	r.manager.Close()
}

// restart returns the manager and Steps a restart starts over rig's store and directories, with a fresh writer. The
// restarted Steps runs under environ and logs to logger.
func (r stepsRig) restart(t *testing.T, environ []string, logger *slog.Logger) (*Manager, *Steps) {
	t.Helper()
	writer := NewWriter(WriterConfig{Applier: r.store})
	startRun(t, writer)
	m := newRigManager(t, r, writer)
	return m, newRigSteps(t, r, m, writer, environ, logger)
}

// startStalledStep starts a read-only step whose first prompt stalls its turn, so no turn end is stored for it, and
// waits until its unfinished text is stored. It returns the step's id and its worktree.
func (r stepsRig) startStalledStep(t *testing.T) (string, string) {
	t.Helper()
	id := r.startStalled(t, stepStartReadOnly(stepGitTestRepo(t), ""))
	return id, filepath.Join(r.worktrees, id)
}

// startStalled starts start with a first prompt that stalls its turn, and waits until its unfinished text is stored. It
// returns the step's id.
func (r stepsRig) startStalled(t *testing.T, start StepStart) string {
	t.Helper()
	start.Prompt = "STALL"
	id, err := r.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start stalled step: %v", err)
	}
	waitUntil(t, engineOf(r.manager, r.steps), "the stalled block's unfinished text", func() bool {
		return countRows(t, r.path, "engine_text") == 1
	})
	return id
}

// stepsRunOf returns the run of the loop steps runs for id. The test fails if no loop runs it.
func stepsRunOf(t *testing.T, steps *Steps, id string) *stepRun {
	t.Helper()
	steps.mu.Lock()
	defer steps.mu.Unlock()
	run := steps.runs[id]
	if run == nil {
		t.Fatalf("no loop runs step %s", id)
	}
	return run
}

func TestReadoptStepReattachedRunsLoopAndEndsOnItsNextReturn(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t)
	id, wt := rig.startStalledStep(t)
	pid := fakePID(t, wt)

	rig.crash()
	restarted, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
	if err := steps.Readopt(t.Context(), restarted); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	steps.cleanups.Wait()

	requireProcessRunning(t, pid)
	if !restarted.StepLive(id) {
		t.Fatalf("step %s is not live after the restart", id)
	}
	run := stepsRunOf(t, steps, id)
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done"}`)})
	stepStartAwait(t, engineOf(rig.manager, rig.steps, restarted, steps, run), "step "+id+" to end", func() bool {
		row, err := steps.Status(t.Context(), id)
		return err == nil && row.End != ""
	})

	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != stepDefaultDone || row.Status != stepDefaultDone {
		t.Errorf("end = %q status %q, want done done", row.End, row.Status)
	}
	want := []store.StepCheck{{Round: 1, Name: stepLoopSchemaName, OK: true}}
	if !reflect.DeepEqual(row.Checks, want) {
		t.Errorf("checks = %+v, want the next return checked once: %+v", row.Checks, want)
	}
}

// TestReadoptStepCheckoutMovedEndsChecksFailed re-adopts a read-only step, moves its checkout, and returns twice. Each
// return is compared with the before state the step stored at its start, so the first fails its checkout check and is
// sent back, which the stalled session takes and leaves unanswered, and the second, which finds the checkout moved as
// it was, ends the step checks_failed.
func TestReadoptStepCheckoutMovedEndsChecksFailed(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t)
	id, wt := rig.startStalledStep(t)

	rig.crash()
	restarted, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
	if err := steps.Readopt(t.Context(), restarted); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	steps.cleanups.Wait()
	stepGitTestWrite(t, wt, "README", "changed\n")

	run := stepsRunOf(t, steps, id)
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done"}`)})
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done"}`)})
	stepStartAwait(t, engineOf(rig.manager, rig.steps, restarted, steps, run), "step "+id+" to end", func() bool {
		row, err := steps.Status(t.Context(), id)
		return err == nil && row.End != ""
	})

	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if want := stepCheckoutRepeated(2, "changed paths: README"); row.End != stepLoopEndChecksFailed ||
		row.Reason != want {
		t.Fatalf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepLoopEndChecksFailed, want)
	}
	check, ok := stepCheckoutCheckIn(stepLoopRoundChecks(row.Checks, 1))
	if !ok || check.OK || !strings.Contains(check.Detail, "changed paths: README") {
		t.Errorf("checks = %+v, want a failed round 1 checkout check naming README", row.Checks)
	}
}

func TestReadoptStepWhoseHolderIsGoneEndsEngineRestarted(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t)
	id, wt := rig.startStalledStep(t)
	pid := fakePID(t, wt)

	rig.crash()
	ctx := context.WithoutCancel(t.Context())
	if err := holder.Stop(ctx, holderDir(t, rig.root, id)); err != nil {
		t.Fatalf("stop holder of step %s: %v", id, err)
	}
	stepWaitGone(t, pid)

	restarted, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
	if err := steps.Readopt(t.Context(), restarted); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if !restarted.expectsStep(id) {
		t.Fatalf("step %s has no observer registered by Readopt before the manager's Reconcile", id)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	steps.cleanups.Wait()

	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != stepRestartedEnd {
		t.Errorf("end = %q, want %s", row.End, stepRestartedEnd)
	}
	if !stepStartGone(wt) {
		t.Errorf("worktree %s still exists after the restart", wt)
	}
	if restarted.StepLive(id) {
		t.Errorf("step %s is live after the restart, though its holder ended", id)
	}
	requireStepsHeld(t, restarted, 0)
	if restarted.expectsStep(id) {
		t.Errorf("step %s still has an observer after the restart", id)
	}
	requireDirGone(t, holderDir(t, rig.root, id))
}

// turnReadFails is a StepStore whose read of a step's last turn end fails.
type turnReadFails struct {
	StepStore
}

func (turnReadFails) StepTurn(context.Context, string) (store.StepTurnEnd, bool, error) {
	return store.StepTurnEnd{}, false, errors.New("turn end unreadable")
}

func TestReadoptStepThatCannotBeRebuiltEndsEngineRestarted(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t)
	id, wt := rig.startStalledStep(t)
	pid := fakePID(t, wt)

	rig.crash()
	// The restarted Steps cannot read the turn end the run resumes from, so the run cannot be rebuilt.
	var logs bytes.Buffer
	restarted, steps := rig.restart(t, rig.environ, slog.New(slog.NewTextHandler(&logs, nil)))
	steps.store = turnReadFails{StepStore: rig.store}
	if err := steps.Readopt(t.Context(), restarted); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if !strings.Contains(logs.String(), "re-adopt step") {
		t.Errorf("Readopt logged no refusal of step %s: %q", id, logs.String())
	}
	if restarted.expectsStep(id) {
		t.Fatalf("step %s has an observer registered for a run that could not be rebuilt", id)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	steps.cleanups.Wait()

	stepWaitGone(t, pid)
	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != stepRestartedEnd {
		t.Errorf("end = %q, want %s", row.End, stepRestartedEnd)
	}
	if !stepStartGone(wt) {
		t.Errorf("worktree %s still exists after the restart", wt)
	}
	requireStepsHeld(t, restarted, 0)
}

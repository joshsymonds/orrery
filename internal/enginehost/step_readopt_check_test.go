package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// readoptCheckHook is the type of StepsConfig.ReadoptCheck.
type readoptCheckHook = func(ctx context.Context, row store.StepRow) (
	func(context.Context, json.RawMessage) []string, error)

// restartWithReadoptCheck is rig.restart with a Steps whose StepsConfig sets ReadoptCheck to readoptCheck. It is closed
// at cleanup.
func (r stepsRig) restartWithReadoptCheck(
	t *testing.T, environ []string, logger *slog.Logger, readoptCheck readoptCheckHook,
) (*Manager, *Steps) {
	t.Helper()
	writer := NewWriter(WriterConfig{Applier: r.store})
	startRun(t, writer)
	m := newRigManager(t, r, writer)
	steps := NewSteps(StepsConfig{
		Sessions:     m,
		Store:        r.store,
		Writer:       writer,
		Worktrees:    r.worktrees,
		Environ:      environ,
		Logger:       logger,
		Haiku:        r.haiku,
		GateStateDir: r.gateRoot,
		GateScope:    fakeSystemdRunPath(t),
		ReadoptCheck: readoptCheck,
	})
	t.Cleanup(steps.Close)
	return m, steps
}

// askedRows records the rows a ReadoptCheck hook is asked for. The step's loop asks it, so the record is guarded.
type askedRows struct {
	mu   sync.Mutex
	rows []string
}

func (a *askedRows) add(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows = append(a.rows, id)
}

func (a *askedRows) get() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.rows)
}

// TestReadoptStepRestoresReturnCheckAndEndsDoneWithoutJudge checks that a re-adopted step's return check is restored by
// the Steps' ReadoptCheck from its own loop, once, before the step's first return is checked, and not by Readopt: the
// re-adopt asks nothing, so orreryd's start never waits on what the hook reads from a host. The restored check then
// refuses and passes returns, and the step ends done without a judge.
func TestReadoptStepRestoresReturnCheckAndEndsDoneWithoutJudge(t *testing.T) {
	t.Parallel()
	haiku := NewHaiku(HaikuConfig{
		Claude:  haikuWriteFake(t, haikuDir(t), haikuFake{stdout: stepReadoptMetLine}),
		Environ: haikuEnviron(),
	})
	rig := newStepsRig(t, haiku)
	id, wt := rig.startStalledStep(t)
	pid := fakePID(t, wt)
	check := &returnCheckRecorder{}
	asked := &askedRows{}
	hook := func(_ context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
		asked.add(row.ID)
		return check.check, nil
	}

	rig.crash()
	restarted, steps := rig.restartWithReadoptCheck(t, rig.environ, slog.New(slog.DiscardHandler), hook)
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
	if got := asked.get(); len(got) != 0 {
		t.Fatalf("ReadoptCheck was asked for rows %q before any return, want none: the re-adopt asks nothing", got)
	}

	run := stepsRunOf(t, steps, id)
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done","note":"refuse"}`)})
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done","note":"fixed"}`)})
	stepStartAwait(t, engineOf(rig.manager, rig.steps, restarted, steps, run), "step "+id+" to end", func() bool {
		row, err := steps.Status(t.Context(), id)
		return err == nil && row.End != ""
	})

	if got := asked.get(); !reflect.DeepEqual(got, []string{id}) {
		t.Fatalf("ReadoptCheck asked for rows %q, want only step %s, once", got, id)
	}
	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != stepLoopEndDone || row.Status != stepDefaultDone {
		t.Errorf("end = %q status %q, want done done", row.End, row.Status)
	}
	if len(row.Verdicts) != 0 {
		t.Errorf("stored %d verdicts, want none for a step with a return check: %+v", len(row.Verdicts), row.Verdicts)
	}
	wantRefused := store.StepCheck{
		Round: 1, Name: stepLoopReturnName, OK: false, Detail: returnCheckNoFile + "; " + returnCheckNoRequirement,
	}
	refused := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepLoopReturnName)
	if !reflect.DeepEqual(refused, wantRefused) {
		t.Errorf("round 1 return check = %+v, want %+v", refused, wantRefused)
	}
	wantPassed := store.StepCheck{Round: 2, Name: stepLoopReturnName, OK: true}
	passed := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 2), stepLoopReturnName)
	if !reflect.DeepEqual(passed, wantPassed) {
		t.Errorf("round 2 return check = %+v, want %+v", passed, wantPassed)
	}
}

// TestReadoptStepWhoseReturnCheckHookFailsEndsEngineRestarted checks that a step whose return check cannot be restored
// is still re-adopted, live and with its observer registered, since the re-adopt asks the hook nothing, and that its
// first return then ends it engine_restarted with a reason naming the hook's error, its worktree removed and its process
// stopped, as a re-adopt that could not rebuild the run would have ended it.
func TestReadoptStepWhoseReturnCheckHookFailsEndsEngineRestarted(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	id, wt := rig.startStalledStep(t)
	pid := fakePID(t, wt)

	rig.crash()
	hook := func(context.Context, store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
		return nil, errors.New("no return check for this step")
	}
	restarted, steps := rig.restartWithReadoptCheck(t, rig.environ, slog.New(slog.DiscardHandler), hook)
	if err := steps.Readopt(t.Context(), restarted); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if !restarted.expectsStep(id) {
		t.Fatalf("step %s has no observer registered: the re-adopt must not ask the hook", id)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	steps.cleanups.Wait()
	if !restarted.StepLive(id) {
		t.Fatalf("step %s is not live after the restart", id)
	}

	run := stepsRunOf(t, steps, id)
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"done"}`)})
	// ended closes once the end is stored, the session stopped and the worktree removed.
	<-run.ended

	gateWaitGone(t, pid)
	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != stepRestartedEnd {
		t.Errorf("end = %q, want %s", row.End, stepRestartedEnd)
	}
	if !strings.Contains(row.Reason, "no return check for this step") {
		t.Errorf("reason = %q, want it to name the hook's error", row.Reason)
	}
	if !stepStartGone(wt) {
		t.Errorf("worktree %s still exists after the step ended", wt)
	}
}

func TestReadoptStepWithoutHookIsRebuiltAsBefore(t *testing.T) {
	t.Parallel()
	haiku := NewHaiku(HaikuConfig{
		Claude:  haikuWriteFake(t, haikuDir(t), haikuFake{stdout: stepReadoptMetLine}),
		Environ: haikuEnviron(),
	})
	rig := newStepsRig(t, haiku)
	id, wt := rig.startStalledStep(t)
	pid := fakePID(t, wt)

	rig.crash()
	restarted, steps := rig.restartWithReadoptCheck(t, rig.environ, slog.New(slog.DiscardHandler), nil)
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
	if run.returnCheck != nil {
		t.Fatalf("re-adopted run of step %s has a return check, want none", id)
	}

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
	if len(row.Verdicts) != 1 {
		t.Fatalf("stored %d verdicts, want the return judged once: %+v", len(row.Verdicts), row.Verdicts)
	}
	judgeLoopCheckVerdict(t, row.Verdicts[0], 1, "met", "the report is complete", "end")
}

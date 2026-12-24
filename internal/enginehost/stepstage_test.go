package enginehost

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// stepStageRig is a manager and the Steps that start its steps, over one store, on a fake clock that the Steps and its
// writer both read.
type stepStageRig struct {
	stepsRig
	clock *idleClock
}

// newStepStageRig returns a rig whose holders are cleared when the test ends.
func newStepStageRig(t *testing.T) *stepStageRig {
	t.Helper()
	s, path := openStore(t)
	root := holderRoot(t)
	t.Cleanup(func() { clearHolderDirs(t, root) })
	home := t.TempDir()
	writeStepAgents(t, home)
	rig := &stepStageRig{
		stepsRig: stepsRig{
			store: s, path: path, root: root, worktrees: t.TempDir(),
			environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + stepConfigHome(home)},
		},
		clock: newIdleClock(),
	}
	rig.build(t)
	return rig
}

// build starts the manager and the Steps of the rig, with a writer over a new crashApplier of the store that reads the
// rig's clock. The applier becomes the rig's, so a later crash refuses every batch this build's writer stores.
func (r *stepStageRig) build(t *testing.T) {
	t.Helper()
	r.applier = &crashApplier{inner: r.store}
	writer := NewWriter(WriterConfig{Applier: r.applier, Now: r.clock.now})
	startRun(t, writer)
	r.manager = newRigManager(t, r.stepsRig, writer)
	steps := NewSteps(StepsConfig{
		Sessions: r.manager, Store: r.store, Writer: writer, Worktrees: r.worktrees, Environ: r.environ,
		Logger: slog.New(slog.DiscardHandler), Now: r.clock.now,
	})
	t.Cleanup(steps.Close)
	r.steps = steps
}

// restart crashes the rig as a crash leaves it, with its live sessions detached under their holders, and restarts it
// over the store: a new writer, manager and Steps, then Readopt and Reconcile.
func (r *stepStageRig) restart(t *testing.T) {
	t.Helper()
	r.crash()
	r.steps.Close()
	r.build(t)
	if err := r.steps.Readopt(t.Context(), r.manager); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := r.manager.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := r.steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	r.steps.cleanups.Wait()
}

// awaitStepStage waits until the stored row of id holds its loop in stage.
func awaitStepStage(t *testing.T, steps *Steps, id, stage string) {
	t.Helper()
	waitUntil(t, engineOf(steps), "stored stage "+stage, func() bool {
		return stepRowOf(t, steps, id).LoopStage == stage
	})
}

// requireStepStage fails the test unless the stored row of id is in stage, from the clock reading at.
func requireStepStage(t *testing.T, steps *Steps, id, stage string, at time.Time) {
	t.Helper()
	row := stepRowOf(t, steps, id)
	if row.LoopStage != stage || !row.LoopStageFrom.Equal(at) {
		t.Fatalf("stored stage %q from %v, want %q from %v", row.LoopStage, row.LoopStageFrom, stage, at)
	}
}

// stepStageWrite writes contents to path, where the fake claude waits for it.
func stepStageWrite(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// holdRunningTurn holds step id once a turn of it runs.
func (r *stepStageRig) holdRunningTurn(t *testing.T, id string) {
	t.Helper()
	waitUntil(t, engineOf(r.manager, r.steps), "a running turn to hold", func() bool {
		err := r.steps.Hold(t.Context(), id)
		if errors.Is(err, ErrStepNoTurn) {
			return false
		}
		if err != nil {
			t.Fatalf("Hold of the running turn: %v", err)
		}
		return true
	})
	awaitStepStage(t, r.steps, id, store.StepStageHeld)
}

// TestStepStagesSurviveRestart covers R1: one read-only step goes through a usage limit, its resume, a hold and an owner
// resume, on a fake clock, and is restarted at each stage it holds. Each stored stage carries the clock reading of its
// change, both resumes store turn, and every restart keeps the stage and its start.
func TestStepStagesSurviveRestart(t *testing.T) {
	t.Parallel()
	rig := newStepStageRig(t)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")

	// The first turn ends on a usage limit, and the step is stored as limited from there.
	rig.clock.advance(time.Minute)
	limited := rig.clock.now()
	id := startLimitProbe(t, rig.stepsRig, repo, revision, "LIMIT")
	dir := filepath.Join(rig.worktrees, id)
	pid := fakePID(t, dir)
	awaitStepStage(t, rig.steps, id, store.StepStageLimited)
	requireGone(t, pid)
	requireStepStage(t, rig.steps, id, store.StepStageLimited, limited)
	rig.restart(t)
	requireStepStage(t, rig.steps, id, store.StepStageLimited, limited)

	// The owner resumes the limited step. Its resumed turn plays HANG, which streams until an interrupt.
	rig.clock.advance(time.Minute)
	resumed := rig.clock.now()
	stepStageWrite(t, filepath.Join(dir, "fakeclaude.next"), "HANG")
	if err := rig.steps.Resume(t.Context(), id); err != nil {
		t.Fatalf("Resume of the limited step: %v", err)
	}
	requireStepStage(t, rig.steps, id, store.StepStageTurn, resumed)
	rig.clock.advance(time.Minute)
	rig.restart(t)
	requireStepStage(t, rig.steps, id, store.StepStageTurn, resumed)

	// The hold lands while the resumed turn runs, and the held stage starts there.
	// Wait for the peer to consume the HANG instruction before replacing
	// fakeclaude.next with READDONE. A stored prompt can precede that read.
	waitHistory(t, engineOf(rig.manager), rig.path, id, "resumed turn streaming", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake hanging 2")
	})
	held := rig.clock.now()
	rig.holdRunningTurn(t, id)
	requireStepStage(t, rig.steps, id, store.StepStageHeld, held)
	rig.clock.advance(time.Minute)
	rig.restart(t)
	requireStepStage(t, rig.steps, id, store.StepStageHeld, held)

	// The owner resumes the held step. Its resumed turn plays READDONE, which waits for the release. The nudge resumes the
	// step at once when the held turn has already ended, and is kept until that turn's end otherwise, so the turn stage is
	// awaited: either way it starts at one reading, since the clock stays there until the resumed turn's end.
	nudged := rig.clock.now()
	stepStageWrite(t, filepath.Join(dir, "fakeclaude.next"), "READDONE")
	if err := rig.steps.Nudge(t.Context(), id, "owner resumes"); err != nil {
		t.Fatalf("Nudge of the held step: %v", err)
	}
	awaitStepStage(t, rig.steps, id, store.StepStageTurn)
	requireStepStage(t, rig.steps, id, store.StepStageTurn, nudged)
	rig.clock.advance(time.Minute)
	rig.restart(t)
	requireStepStage(t, rig.steps, id, store.StepStageTurn, nudged)

	// The resumed turn ends done.
	stepStageWrite(t, filepath.Join(dir, "fakeclaude.release"), "")
	waitUntil(t, engineOf(rig.manager, rig.steps), "the step to end", func() bool {
		return stepRowOf(t, rig.steps, id).End != ""
	})
	if row := stepRowOf(t, rig.steps, id); row.End != stepLoopEndDone {
		t.Fatalf("End = %q reason %q, want %q", row.End, row.Reason, stepLoopEndDone)
	}
}

// ownerPromptTrigger accepts a batch that stores a prompt the owner sent.
func ownerPromptTrigger(ops []store.EngineOp) bool {
	return slices.ContainsFunc(ops, func(op store.EngineOp) bool {
		prompt, ok := op.(store.EnginePrompt)
		return ok && prompt.Sender == store.PromptSenderOwner
	})
}

// TestStepOwnerResumeCrashBeforeItsPromptCountsNoRound: the owner resumes a held step, and orreryd stops before the
// write that stores the owner's prompt lands. The loop state that resumes the step is stored in that same write, so the
// restart finds the step as the hold left it, and the turn the hold interrupted is no round: no check is stored, the
// round stays zero and the step stays open. Stored apart, ahead of the prompt, the resumed loop state let the restart
// check the interrupted turn as round one.
func TestStepOwnerResumeCrashBeforeItsPromptCountsNoRound(t *testing.T) {
	t.Parallel()
	rig := newStepStageRig(t)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig.stepsRig, repo, revision, "HANG")
	dir := filepath.Join(rig.worktrees, id)
	rig.holdRunningTurn(t, id)

	// A prompt resent after the restart plays HANG, so its turn runs on and no later turn end can be checked.
	stepStageWrite(t, filepath.Join(dir, "fakeclaude.next"), "HANG")
	rig.applier.armOn(ownerPromptTrigger)
	// The refused write never lands, as a crash leaves it, so the nudge waits on it until the restart ends its loop.
	nudged := make(chan error, 1)
	steps := rig.steps
	go func() { nudged <- steps.Nudge(t.Context(), id, "owner resumes") }()
	waitUntil(t, engineOf(rig.manager, rig.steps), "the owner's prompt write to be refused", rig.applier.isRefusing)
	rig.restart(t)
	<-nudged

	// An owner call runs on the loop only once it has taken up the turn end it restored, so the row read after it shows
	// what that turn end did.
	if err := rig.steps.Hold(t.Context(), id); err != nil && !errors.Is(err, ErrStepHeld) &&
		!errors.Is(err, ErrStepNoTurn) {
		t.Fatalf("Hold after the restart: %v", err)
	}
	row := stepRowOf(t, rig.steps, id)
	if row.LoopRound != 0 || len(row.Checks) != 0 || row.End != "" {
		t.Fatalf("after the restart: round %d, checks %+v, end %q; want round 0, no check and the step open",
			row.LoopRound, row.Checks, row.End)
	}
}

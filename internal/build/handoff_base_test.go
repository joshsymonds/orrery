package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errHandoffCut is what a git call returns when a handoffCut loses it.
var errHandoffCut = errors.New("the host went away")

// handoffCut is a Host that loses the first git call lose names, before the call has any effect. Every other call runs.
type handoffCut struct {
	hostexec.Host
	lose func(args []string) bool
	lost bool
}

func (h *handoffCut) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if !h.lost && h.lose(call.Args) {
		h.lost = true
		return nil, errHandoffCut
	}
	return h.Host.Git(ctx, call)
}

// losesAttach names the call that puts a worktree's HEAD on its task branch, the last step before the move is whole.
func losesAttach(args []string) bool {
	return len(args) == 3 && args[0] == "symbolic-ref" && args[1] == headRef
}

// losesFinish names the call that deletes a finished move's wip ref.
func losesFinish(args []string) bool {
	return len(args) == 4 && args[0] == "update-ref" && args[1] == "-d"
}

// handoffGit makes the first move of a worktree over cut, and every other write through the package's functions.
type handoffGit struct {
	packageGit
	cut *handoffCut
}

func (g *handoffGit) MoveTaskWorktree(
	ctx context.Context, _ hostexec.Host, path, wip, epic string, seq int64, to string,
) error {
	return MoveTaskWorktree(ctx, g.cut, path, wip, epic, seq, to)
}

// handoffAttached fails the test unless the worktree at path is on branch, and a commit made there advances it.
func handoffAttached(t *testing.T, path, branch string) {
	t.Helper()
	if got := buildRun(t, path, "rev-parse", "--symbolic-full-name", "HEAD"); got != branch {
		t.Errorf("worktree HEAD is on %s, want %s", got, branch)
	}
	buildRun(t, path, "commit", "-q", "--allow-empty", "-m", "the next writer")
	if tip, head := buildRun(t, path, "rev-parse", branch), buildHead(t, path); tip != head {
		t.Errorf("%s = %s after the next writer's commit, want %s", branch, tip, head)
	}
}

// A move cut once the files are on the new base but before HEAD is on the new branch already reaches the base. The
// next move must still finish it, or the next writer commits where no branch holds the work.
func TestHandoffMoveCutBeforeAttachIsFinished(t *testing.T) {
	t.Parallel()
	w := newMoveWorld(t)
	mine := w.work()
	cut := &handoffCut{Host: hostexec.NewLocal(), lose: losesAttach}
	if err := MoveTaskWorktree(t.Context(), cut, w.path, moveWip, w.epic, 1, w.to); !errors.Is(err, errHandoffCut) {
		t.Fatalf("MoveTaskWorktree = %v, want the move cut", err)
	}
	w.move(w.to)
	w.requireMerged(mine, w.to)
	if got := buildRun(t, w.repo, "for-each-ref", TaskBranchRef(w.epic, 1, 3)); got != "" {
		t.Errorf("finishing the move cut another branch: %s", got)
	}
	handoffAttached(t, w.path, TaskBranchRef(w.epic, 1, 2))
}

// A start cut between adding the worktree and putting it on its branch leaves the same detached checkout.
func TestHandoffAddCutBeforeAttachIsFinished(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	repo := setup.epic.Repository
	identify(t, repo)
	path := filepath.Join(t.TempDir(), "implement")
	cut := &handoffCut{Host: hostexec.NewLocal(), lose: losesAttach}
	if err := AddTaskWorktree(t.Context(), cut, repo, testEpic, 1, path, setup.base); !errors.Is(err, errHandoffCut) {
		t.Fatalf("AddTaskWorktree = %v, want the add cut", err)
	}
	writeFile(t, filepath.Join(path, "draft.go"), "package draft\n")
	if err := AddTaskWorktree(t.Context(), hostexec.NewLocal(), repo, testEpic, 1, path, setup.base); err != nil {
		t.Fatal(err)
	}
	ladderCarryFiles(t, path, map[string]string{"draft.go": "package draft\n"})
	handoffAttached(t, path, TaskBranchRef(testEpic, 1, 1))
}

// A worktree its writer detached at a commit of its own is the writer's choice, and an add leaves it alone.
func TestHandoffAddLeavesAWritersDetachedCommit(t *testing.T) {
	t.Parallel()
	w := newMoveWorld(t)
	buildRun(t, w.path, "checkout", "-q", "--detach")
	w.work()
	head := buildHead(t, w.path)
	if err := AddTaskWorktree(t.Context(), hostexec.NewLocal(), w.repo, w.epic, 1, w.path, w.base); err != nil {
		t.Fatal(err)
	}
	if got := buildRun(t, w.path, "rev-parse", "--symbolic-full-name", "HEAD"); got != headRef {
		t.Errorf("worktree HEAD is on %s, want it still detached", got)
	}
	if got := buildHead(t, w.path); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
}

// A carry whose move took effect before its host went away must not record the old base for a checkout on the new one.
func TestHandoffCarryRecordsTheBaseTheCheckoutIsOn(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func([]string) bool{"attach": losesAttach, "finish": losesFinish} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, worktree := ladderCarryFixture(t, StageImplement, 1)
			ladderCarryWork(t, worktree, "mine.go", "package mine\n")
			ahead := commitOff(t, f.repo, f.base, "other.go", "package other\n")
			ladderCarryStored(f, ahead)
			ladderClimbExecute(f, Action{Kind: ActFail, Reason: "returned blocked: the gate is broken"})
			git := &handoffGit{cut: &handoffCut{Host: hostexec.NewLocal(), lose: lose}}
			runner := f.gitRunner(git)
			ladderNextTryWith(f, runner, writerImplementer)
			if !git.cut.lost {
				t.Fatal("the move was never cut")
			}
			if build := f.task().Build; build.Attempt != 1 || len(f.steps.starts) != 1 {
				t.Errorf("attempt %d on %s with %d starts, want the try to wait for its move",
					build.Attempt, build.Base, len(f.steps.starts))
			}
			runner.pass(f.ctx)
			task := f.task()
			if task.Build.Attempt != 2 || task.Build.Base != ahead || len(task.Versions) != 0 {
				t.Errorf("attempt %d on %s with %d versions, want try 2 on %s with none",
					task.Build.Attempt, task.Build.Base, len(task.Versions), ahead)
			}
			ladderCarryMerged(t, worktree, ahead)
		})
	}
}

// A resume whose move took effect is not a refused move, so it ends no try. The next pass finishes the same move.
func TestHandoffResumeFinishesAMoveThatTookEffect(t *testing.T) {
	t.Parallel()
	f, worktree := ladderCarryFixture(t, StageImplement, 1)
	ladderCarryWork(t, worktree, "mine.go", "package mine\n")
	ahead := commitOff(t, f.repo, f.base, "other.go", "package other\n")
	ladderCarryStored(f, ahead)
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Held: HeldWaiting})
	waiting := f.task()
	view := View{Epic: passEpic, Task: waiting, NewBase: ahead}
	cut := &handoffCut{Host: hostexec.NewLocal(), lose: losesAttach}
	runner := f.gitRunner(&handoffGit{cut: cut})
	if runner.execute(f.ctx, f.epic(), view, decideWait(view)) || !cut.lost {
		t.Errorf("execute = true with the move cut %t, want the resume left to the next pass", cut.lost)
	}
	if got := f.task(); got.Build != waiting.Build || len(got.Rungs) != len(waiting.Rungs) {
		t.Fatalf("a move that took effect ended the try: %+v, tries %+v", got.Build, got.Rungs)
	}
	if !runner.execute(f.ctx, f.epic(), view, decideWait(view)) {
		t.Fatal("execute = false, want the resume written")
	}
	if build := f.task().Build; build.Attempt != 1 || build.Base != ahead || build.Held != "" {
		t.Errorf("build %+v, want try 1 resumed on %s", build, ahead)
	}
	ladderCarryMerged(t, worktree, ahead)
}

// A handoff to another writer moves the kept work onto the integrated base. The collected red belongs to the base it
// ran at, so the next writer starts from a red at the new one.
func TestHandoffCarryRefreshesCollectedEvidence(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t, suppliedPlan())
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	identify(t, f.repo)
	f.runner.pass(f.ctx)
	f.addRun(f.lastRun().id, StageRed, f.base, 1, evidence.VerdictFails)
	f.runner.pass(f.ctx)
	initial := f.task()
	if initial.Red == nil || initial.Red.Revision != f.base {
		t.Fatalf("want the red at %s before the first writer: %+v", f.base, initial.Build)
	}
	worktree := ImplementWorktree(f.stateDir, passEpic, initial)
	ladderCarryWork(t, worktree, "mine.go", "package mine\n")
	f.returnRequest(0, statusNeedsContext, "needs another writer")
	f.runner.pass(f.ctx)
	ahead := commitOff(t, f.repo, f.base, "other.go", "package other\n")
	ladderCarryStored(f, ahead)
	starts := len(f.steps.starts)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{"decision": "rerun", "writer": recoveryProfile}))
	f.runner.pass(f.ctx)

	ladderCarryMerged(t, worktree, ahead)
	if got := f.task(); got.Build.Base != ahead || got.Build.Attempt != 2 || got.Red != nil {
		t.Fatalf("want try 2 on %s without the red of %s, got %+v", ahead, f.base, got.Build)
	}
	if red := f.lastRun(); red.revision != ahead || red.phase != StageRed || len(f.steps.starts) != starts {
		t.Fatalf("want red at %s before the writer, got %+v and %d starts", ahead, red, len(f.steps.starts)-starts)
	}
	if kept, err := f.store.EvidenceRun(f.ctx, initial.Red.ID); err != nil || kept.Revision != f.base {
		t.Errorf("the original red changed: %+v, %v", kept, err)
	}
	f.addRun(f.lastRun().id, StageRed, ahead, 1, evidence.VerdictFails)
	f.runner.pass(f.ctx)
	if got := f.task(); got.Red == nil || got.Red.Revision != ahead || len(f.steps.starts) != starts+1 ||
		f.lastStart().Revision != ahead {
		t.Fatalf("want one writer on the red at %s, got %+v", ahead, got.Build)
	}
}

// A task built on a candidate that was withdrawn still holds the withdrawn work. Its history reaches the older stored
// base, but its checkout is not on it, so no handoff may record that base.
func TestHandoffKeepsWorkOfAWithdrawnCandidateOnItsBase(t *testing.T) {
	t.Parallel()
	bases := map[string]func(f *passFixture) string{
		"the base the candidate was built on": func(f *passFixture) string { return f.base },
		"a base that moved without the candidate": func(f *passFixture) string {
			ahead := commitOff(f.t, f.repo, f.base, "other.go", "package other\n")
			ladderCarryStored(f, ahead)
			return ahead
		},
	}
	for name, settle := range bases {
		for _, waiting := range []bool{false, true} {
			kind := "/next try"
			if waiting {
				kind = "/resume"
			}
			t.Run(name+kind, func(t *testing.T) {
				t.Parallel()
				handoffWithdrawn(t, settle, waiting)
			})
		}
	}
}

func handoffWithdrawn(t *testing.T, settle func(*passFixture) string, waiting bool) {
	t.Helper()
	f, worktree := ladderCarryFixture(t, StageImplement, 1)
	ladderCarryWork(t, worktree, "mine.go", "package mine\n")
	withdrawn := commitOff(t, f.repo, f.base, "withdrawn.go", "package withdrawn\n")
	if err := MoveTaskWorktree(
		f.ctx, hostexec.NewLocal(), worktree, WipRef(passEpic, 1), passEpic, 1, withdrawn,
	); err != nil {
		t.Fatal(err)
	}
	head := buildHead(t, worktree)
	// An earlier refused move left its snapshot behind. The writer has edited the worktree since.
	if _, err := snapshotWorktree(f.ctx, hostexec.NewLocal(), worktree, WipRef(passEpic, 1)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(worktree, "later.go"), "package later\n")
	build := store.TaskBuild{Stage: StageImplement, Base: withdrawn, Attempt: 1}
	stored := settle(f)
	if waiting {
		build.Held = HeldWaiting
		f.setBuild(build)
		view := View{Epic: passEpic, Task: f.task(), NewBase: stored}
		ladderClimbExecuteView(f, view, decideWait(view))
		if got := f.task(); got.Build.Stage != StageOrchestrate || !strings.Contains(got.Build.Failure, withdrawn) ||
			!strings.Contains(
				got.Build.Failure,
				"cannot integrate",
			) || !strings.Contains(got.Build.Failure, "planner") {
			t.Fatalf("want the resume handed to the orchestrator naming %s, got %+v", withdrawn, got.Build)
		}
	} else {
		f.setBuild(build)
		ladderClimbExecute(f, Action{Kind: ActFail, Reason: "returned blocked: the gate is broken"})
	}
	ladderNextTry(f, writerImplementer)

	task := f.task()
	if task.Build.Attempt != 2 || task.Build.Base != withdrawn {
		t.Errorf("attempt %d on %s, want try 2 on %s, the base its checkout holds",
			task.Build.Attempt, task.Build.Base, withdrawn)
	}
	if got := buildHead(t, worktree); got != head {
		t.Errorf("worktree HEAD = %s, want the work left at %s", got, head)
	}
	ref := CarryRef(passEpic, 1, 2)
	for name, want := range map[string]string{"mine.go": "package mine", "later.go": "package later"} {
		if kept := buildRun(t, f.repo, "show", ref+":"+name); kept != want {
			t.Errorf("%s at %s = %q, want the retained edit %q", name, ref, kept, want)
		}
	}
	if len(task.Versions) != 1 || task.Versions[0].Deliverable == nil ||
		!strings.Contains(*task.Versions[0].Deliverable, withdrawn) ||
		!strings.Contains(*task.Versions[0].Deliverable, stored) ||
		!strings.Contains(*task.Versions[0].Deliverable, "cannot integrate") ||
		!strings.Contains(*task.Versions[0].Deliverable, "needs_context") {
		t.Errorf("versions %+v, want the next writer told of %s and %s", task.Versions, withdrawn, stored)
	}
}

func ladderClimbExecuteView(f *passFixture, view View, action Action) {
	f.t.Helper()
	if !f.runner.execute(f.ctx, f.epic(), view, action) {
		f.t.Fatalf("execute(%s) = false, want it written", action.Kind)
	}
}

// A sibling that conflicts with a waiting task's edit integrates while the task waits. The resume must leave both
// commits as they are and hand the conflict to the orchestrator, and its next writer keeps the old base.
func TestHandoffResumeConflictPreservesBothCommits(t *testing.T) {
	t.Parallel()
	f := newWaitFixture(t)
	identify(t, f.repo)
	first := []int64{1}
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	f.commitWork("package thing // mine\n")
	mine := buildHead(t, worktree)
	writeFile(t, filepath.Join(worktree, "draft.go"), "package draft\n")
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{2},
	}))
	f.runner.PassTasks(f.ctx, passEpic, first)
	receipts, starts := f.receipts(), len(f.steps.starts)
	theirs := commitOff(t, f.repo, f.base, "thing.go", "package thing // theirs\n")
	f.integrateTask(2, theirs)
	f.runner.PassTasks(f.ctx, passEpic, first)

	task := f.task()
	if task.Build.Stage != StageOrchestrate || task.Build.Base != f.base ||
		!strings.Contains(task.Build.Failure, theirs) || f.epic().StoredBase != theirs {
		t.Fatalf("want the conflict with %s decided on %s, got %+v", theirs, f.base, task.Build)
	}
	if got := buildHead(t, worktree); got != mine {
		t.Errorf("worktree HEAD = %s, want the retained commit %s", got, mine)
	}
	orchestrator := f.lastStart()
	if len(f.steps.starts) != starts+1 {
		t.Fatalf("%d starts after the conflict, want the orchestrator alone", len(f.steps.starts)-starts)
	}
	f.endOrchestrator(orchestrator.ID, orchReturn(t, map[string]any{"decision": "rerun"}))
	f.runner.PassTasks(f.ctx, passEpic, first)
	task = f.task()
	if task.Build.Attempt != 2 || task.Build.Base != f.base || f.lastStart().Revision != f.base {
		t.Fatalf("want try 2 on %s, got %+v", f.base, task.Build)
	}
	if kept := f.receipts(); !slices.EqualFunc(
		kept,
		receipts,
		func(a, b store.NodeCheck) bool { return a.ID == b.ID },
	) {
		t.Errorf("receipts changed on an unchanged base: %+v", kept)
	}
	ref := CarryRef(passEpic, 1, 2)
	if parent := buildRun(t, f.repo, "rev-parse", ref+"^"); parent != mine {
		t.Errorf("%s builds on %s, want the retained commit %s", ref, parent, mine)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, "draft.go")); err != nil || string(data) != "package draft\n" {
		t.Errorf("draft.go = %q, %v, want the uncommitted edit", data, err)
	}
}

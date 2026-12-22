package build

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stoppingGit makes a worktree's move through the package's functions, then stops the controller, so the move has taken
// effect and no later write of the pass is made.
type stoppingGit struct {
	packageGit
	stop context.CancelFunc
}

func (g stoppingGit) MoveTaskWorktree(
	ctx context.Context, host hostexec.Host, path, wip, epic string, seq int64, to string,
) error {
	defer g.stop()
	return MoveTaskWorktree(ctx, host, path, wip, epic, seq, to)
}

// stopAfterMove passes task 1 until its worktree's move takes effect, and stops there.
func (f *passFixture) stopAfterMove() {
	f.t.Helper()
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	f.gitRunner(stoppingGit{stop: stop}).PassTasks(ctx, passEpic, []int64{1})
	if ctx.Err() == nil {
		f.t.Fatal("the pass moved no worktree")
	}
}

// interruptedFixture is an epic whose task 1 holds a commit, an uncommitted edit and a red collected at the base, and
// whose writer asked for another. Task 3 is the one the planner's pending send_back withdraws.
func interruptedFixture(t *testing.T) (*passFixture, string) {
	t.Helper()
	plan := suppliedPlan()
	for _, file := range []string{"second.go", "third.go"} {
		task := passPlan().Tasks[0]
		task.Title, task.Files = "Build "+file, []string{file}
		plan.Tasks = append(plan.Tasks, task)
	}
	plan.Actions = []store.EpicActionInput{{Kind: store.ActionSendBack, Task: 3, Reason: sendBackReason}}
	f := newPlanFixture(t, plan)
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	identify(t, f.repo)
	first := []int64{1}
	f.runner.PassTasks(f.ctx, passEpic, first)
	f.addRun(f.lastRun().id, StageRed, f.base, 1, evidence.VerdictFails)
	f.runner.PassTasks(f.ctx, passEpic, first)
	worktree := ImplementWorktree(f.stateDir, passEpic, f.task())
	ladderCarryWork(t, worktree, "mine.go", "package mine\n")
	f.returnRequest(0, statusNeedsContext, "needs another writer")
	f.runner.PassTasks(f.ctx, passEpic, first)
	return f, worktree
}

// candidate makes commit the epic's candidate, as a failed batch that composed task 3 does.
func (f *passFixture) candidate(commit string) {
	f.t.Helper()
	f.composeSibling(3, commit, store.BatchEnd{Outcome: "failed", Candidate: commit, Over: f.epic().StoredBase})
	if got := f.epic().Candidate; got != commit {
		f.t.Fatalf("candidate = %q, want %q", got, commit)
	}
}

// decideRerun ends the orchestrator step task 1 is at with a rerun by another writer.
func (f *passFixture) decideRerun() {
	f.t.Helper()
	build := f.task().Build
	id := StepID(unitScope(passEpic, f.task()), 1, StageOrchestrate, build.Attempt, build.Rerun, build.Decisions, 0)
	f.endOrchestrator(id, orchReturn(f.t, map[string]any{"decision": "rerun", "writer": recoveryProfile}))
}

// interruptNextTry stops task 1's next try once its work is on a candidate, then withdraws the candidate, which it
// returns.
func interruptNextTry(f *passFixture) string {
	f.t.Helper()
	withdrawn := commitOff(f.t, f.repo, f.base, "withdrawn.go", "package withdrawn\n")
	f.candidate(withdrawn)
	f.decideRerun()
	f.stopAfterMove()
	f.carryPendingSendBack()
	return withdrawn
}

// interruptResume stops task 1's resume once its work is on a candidate, then withdraws the candidate, and returns it
// with the sibling's base the resume is then due on. The next pass hands the resume to the orchestrator.
func interruptResume(f *passFixture) (string, string) {
	f.t.Helper()
	first := []int64{1}
	f.endOrchestrator(orchID(0, 0), orchReturn(f.t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{2},
	}))
	f.runner.PassTasks(f.ctx, passEpic, first)
	sibling := commitOff(f.t, f.repo, f.base, "second.go", "package second\n")
	f.integrateTask(2, sibling)
	withdrawn := commitOff(f.t, f.repo, sibling, "withdrawn.go", "package withdrawn\n")
	f.candidate(withdrawn)
	f.stopAfterMove()
	f.carryPendingSendBack()
	f.runner.PassTasks(f.ctx, passEpic, first)
	if got := f.task().Build; got.Stage != StageOrchestrate || !strings.Contains(got.Failure, withdrawn) {
		f.t.Fatalf("want the resume handed to the orchestrator naming %s, got %+v", withdrawn, got)
	}
	f.decideRerun()
	return withdrawn, sibling
}

// A carry or a resume put the checkout on a candidate, and the controller stopped before it stored that base. The
// candidate was then withdrawn. The recorded base cannot tell, so the next pass must read which base the checkout is on:
// the withdrawn work goes along with no merge, and no evidence of another revision counts for it.
func TestHandoffInterruptedOnAWithdrawnCandidate(t *testing.T) {
	t.Parallel()
	for name, interrupt := range map[string]func(*passFixture) (withdrawn, target string){
		"next try, back to the recorded base": func(f *passFixture) (string, string) {
			return interruptNextTry(f), f.base
		},
		"next try, onto a sibling's base": func(f *passFixture) (string, string) {
			withdrawn := interruptNextTry(f)
			sibling := commitOff(f.t, f.repo, f.base, "second.go", "package second\n")
			f.integrateTask(2, sibling)
			return withdrawn, sibling
		},
		"resume": interruptResume,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, worktree := interruptedFixture(t)
			withdrawn, target := interrupt(f)
			head := buildHead(t, worktree)
			if build := f.task().Build; build.Base != f.base || f.epic().Candidate != "" {
				t.Fatalf("base %s and candidate %q, want the stop to leave %s and none",
					build.Base, f.epic().Candidate, f.base)
			}
			f.runner.PassTasks(f.ctx, passEpic, []int64{1})

			task := f.task()
			if task.Build.Attempt != 2 || task.Build.Base != withdrawn {
				t.Errorf("attempt %d on %s, want try 2 on %s, the base its checkout holds",
					task.Build.Attempt, task.Build.Base, withdrawn)
			}
			if got := buildHead(t, worktree); got != head {
				t.Errorf("worktree HEAD = %s, want the work left at %s", got, head)
			}
			ladderCarryFiles(t, worktree, map[string]string{"mine.go": "package mine\n", "draft.go": "package draft\n"})
			if red := f.lastRun(); task.Red != nil || red.revision != withdrawn || red.phase != StageRed {
				t.Errorf("red %+v and last run %+v, want a red at %s before the writer", task.Red, red, withdrawn)
			}
			if len(task.Versions) == 0 {
				t.Fatal("the next try stored no version, want its writer told of the withdrawn base")
			}
			told := task.Versions[len(task.Versions)-1].Deliverable
			if told == nil || !strings.Contains(*told, withdrawn) || !strings.Contains(*told, target) {
				t.Errorf("versions %+v, want the next writer told of %s and %s", task.Versions, withdrawn, target)
			}
		})
	}
}

// An orchestrator that keeps the writer reruns the try that is open, which moves nothing. After an interrupted handoff
// the rerun must still record the base the checkout is on.
func TestHandoffInterruptedRerunRecordsTheCheckoutsBase(t *testing.T) {
	t.Parallel()
	f, _ := interruptedFixture(t)
	ahead := commitOff(t, f.repo, f.base, "third.go", "package third\n")
	f.candidate(ahead)
	f.decideRerun()
	f.stopAfterMove()
	next := f.task().Build
	next.Stage, next.Step = StageImplement, ""
	next.Rerun++
	next.Decisions++
	ladderClimbExecute(f, Action{
		Kind: ActDecide, Next: next, Decision: &store.TaskDecision{ID: "T1-request-1", Text: "rerun"},
	})
	if got := f.task(); got.Build.Base != ahead || got.Build.Stage != StageRed || got.Red != nil {
		t.Errorf("build %+v with red %+v, want a red due at %s", got.Build, got.Red, ahead)
	}
}

// A resume that fails the same way twice makes no progress. The orchestrator must decide it: a park in place of the wait
// would start a writer, once released, on a checkout and a base that no move settled.
func TestHandoffResumeThatCannotFinishIsDecided(t *testing.T) {
	t.Parallel()
	f, worktree := ladderCarryFixture(t, StageImplement, 1)
	f.writeRoles(orchAgent)
	ladderCarryWork(t, worktree, "mine.go", "package mine\n")
	ladderCarryStored(f, commitOff(t, f.repo, f.base, "other.go", "package other\n"))
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Held: HeldWaiting})
	gitDir := buildRun(t, worktree, "rev-parse", "--absolute-git-dir")
	writeFile(t, filepath.Join(gitDir, "HEAD"), "unreadable\n")
	f.pass()
	if got := f.task(); got.Build.Held != HeldWaiting || got.Park.Parked() {
		t.Fatalf("after one failure: %+v, want the wait kept", got.Build)
	}
	f.pass()
	got := f.task()
	if got.Build.Stage != StageOrchestrate || got.Build.Held != "" || got.Park.Parked() || got.Build.Base != f.base {
		t.Fatalf("build %+v and park %+v, want the orchestrator to decide", got.Build, got.Park)
	}
	if !strings.Contains(got.Build.Failure, "resume build failed again") {
		t.Errorf("failure %q, want it to name the resume", got.Build.Failure)
	}
}

package interpret

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// turnCommit is the store a test wraps to commit a planner turn's CompleteTurn right after the pass reads the epic and
// before it decides. The commit happens once, on the first read, which is the interleaving review I1 found.
type turnCommit struct {
	Store
	s    *store.Store
	turn int64
	plan store.PlannerTurnResult
	err  error
	done bool
}

// EpicFlow reads the epic's rows through the wrapped store, then commits the turn.
func (c *turnCommit) EpicFlow(ctx context.Context, id string) (store.EpicFlow, error) {
	flow, err := c.Store.EpicFlow(ctx, id)
	c.commitOnce(ctx)
	return flow, err
}

// commitOnce completes the turn with the plan, unless it has been committed already.
func (c *turnCommit) commitOnce(ctx context.Context) {
	if c.done {
		return
	}
	c.done = true
	c.err = c.s.CompleteTurn(ctx, runEpic, c.turn, c.plan, runClock())
}

// TestTurnCommittedAfterEpicReadBuildsItsTasks: a planner turn that completes between the pass's read of the epic and
// its decision leaves its build children running while their tasks are open, and the next pass hands both tasks to the
// builder.
func TestTurnCommittedAfterEpicReadBuildsItsTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	// The built-in epic's cost run prepares at the base and starts its check, so the epic is on a repository that exists
	// and the runners are given the checks.
	repo, base := nodeRepo(t)
	if err := s.CreateEpic(ctx, store.ChangeRow{
		ID: runEpic, Repository: repo, Base: base, Title: "Run the workflow", Phase: runPhase,
		Created: runClock(), Changed: runClock(), Workflow: builtinPin(t),
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	fakes := newNodeFakes(s)
	runWith := func(st Store, planner Planner, builder Builder) *Runner {
		cfg := nodeConfig(st, fakes)
		cfg.Planner, cfg.Builder = planner, builder
		return New(cfg)
	}
	runWith(s, &fakePlanner{known: []string{runEpic}}, &fakeBuilder{}).passSettled(ctx)
	turn, err := s.ClaimTurn(ctx, runEpic, runClock())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	hook := &turnCommit{Store: s, s: s, turn: turn.Seq, plan: runPlan("complete")}
	builder := &fakeBuilder{}
	runner := runWith(hook, &fakePlanner{known: []string{runEpic}}, builder)
	runner.passSettled(ctx)
	if hook.err != nil {
		t.Fatalf("CompleteTurn between the reads: %v", hook.err)
	}
	for _, seq := range []int64{1, 2} {
		path := fmt.Sprintf("plan/build/T%d", seq)
		if run := runAt(t, s, path); run.State != store.NodeRunning {
			t.Errorf("child %s = %+v, want running while its task is open", path, run)
		}
	}

	runner.passSettled(ctx)
	if want := []taskPass{{epic: runEpic, seqs: []int64{1, 2}}}; !reflect.DeepEqual(builder.passes, want) {
		t.Errorf("PassTasks calls = %+v, want %+v", builder.passes, want)
	}
}

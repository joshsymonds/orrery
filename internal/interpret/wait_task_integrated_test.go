package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The epic and the integrate run of the task-integrated wait tests: waitTaskEpic plans one task, T1, and waits for it,
// and waitTaskBatch is the integrate run that claims T1.
const (
	waitTaskEpic  = "orrery-5e6f7a8/wait-task"
	waitTaskBatch = "plan/S1/integrate"
	waitTaskBase  = "1111111111111111111111111111111111111111"
	waitTaskRev   = "2222222222222222222222222222222222222222"
)

// waitTaskOpen returns a migrated store file, and its path, for one test.
func waitTaskOpen(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(context.Background(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s, path
}

// waitTaskSeed writes the standing wait of waitTaskEpic as a planner turn's wait action stores it: seq 1, decided by
// action-1-0, begun at runClock with a check of 30 minutes and a max of 2 hours, whose one condition names task 1. The
// test writes the row through its own connection to the store file, so the wait is exactly the one the test names.
func waitTaskSeed(t *testing.T, path string) {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open the store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the store file: %v", err)
		}
	}()
	start := runClock().Unix()
	if _, err = pgtest.ExecContext(
		t.Context(),
		db,
		`INSERT INTO epic_waits (epic, seq, words, until, decision, start, check_every, max_wait, next_check, deadline, state)
		VALUES ($1, 1, 'main', '[{"task":1}]', 'action-1-0', $2, 1800, 7200, $3, $4, 'standing')`,
		waitTaskEpic,
		start,
		start+1800,
		start+7200,
	); err != nil {
		t.Fatalf("insert the standing wait of %s: %v", waitTaskEpic, err)
	}
}

// waitTaskStore returns a store holding waitTaskEpic, planned to the one task T1, with the standing wait on T1 seeded.
func waitTaskStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, path := waitTaskOpen(t)
	flowWakeCreate(t, s, waitTaskEpic)
	turn, err := s.ClaimTurn(ctx, waitTaskEpic, runClock())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := store.PlannerTurnResult{
		Decisions: []string{}, Tasks: []store.EpicTaskInput{runTask("first", "internal/interpret/runner.go")},
		Outline: "one task", Outcome: "work",
	}
	if err = s.CompleteTurn(ctx, waitTaskEpic, turn.Seq, plan, runClock()); err != nil {
		t.Fatalf("CompleteTurn of turn %d: %v", turn.Seq, err)
	}
	waitTaskSeed(t, path)
	return s
}

// waitTaskTriggers returns the wait triggers of waitTaskEpic, whose ids start with wait, in the order the store lists them.
func waitTaskTriggers(t *testing.T, s *store.Store) []store.EpicTrigger {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), waitTaskEpic)
	if err != nil {
		t.Fatalf("EpicHistory of %s: %v", waitTaskEpic, err)
	}
	var out []store.EpicTrigger
	for _, trigger := range history.Triggers {
		if strings.HasPrefix(trigger.ID, "wait") {
			out = append(out, trigger)
		}
	}
	return out
}

// waitTaskClaim starts the integrate run at waitTaskBatch, accepts T1 and claims it for the run, composing T1 into the
// run's revision. The run is left running, so T1 is claimed but not yet integrated.
func waitTaskClaim(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	if err := s.StartNodes(ctx, waitTaskEpic, []store.NodeRun{{
		Path: waitTaskBatch, ID: "integrate", Node: "integrate", Kind: kindIntegrate, Attempt: 1,
	}}, nil, runClock()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := s.AcceptTask(ctx, waitTaskEpic, 1, store.TaskBuild{}, "reviewed"); err != nil {
		t.Fatalf("AcceptTask: %v", err)
	}
	result := fmt.Sprintf(
		`{"base":"%s","candidate":"%s","composed":[{"task":1,"commit":"%s"}],"leftOut":[]}`,
		waitTaskBase, waitTaskRev, waitTaskRev,
	)
	if err := s.ClaimBatch(ctx, waitTaskEpic, waitTaskBatch, 1, waitTaskRev, "", result, []int64{1}); err != nil {
		t.Fatalf("ClaimBatch: %v", err)
	}
}

// waitTaskEnd ends the integrate run at waitTaskBatch passed, which integrates T1 into the stored base.
func waitTaskEnd(t *testing.T, s *store.Store) {
	t.Helper()
	if err := s.EndBatch(context.Background(), waitTaskEpic, store.BatchEnd{
		Path: waitTaskBatch, Attempt: 1, Outcome: outcomePassed, Candidate: waitTaskRev, Over: waitTaskBase,
	}, nil, runClock()); err != nil {
		t.Fatalf("EndBatch: %v", err)
	}
}

// TestWaitTaskIntegratedWakesPlanner: a standing wait on T1 of its epic wakes the planner once T1 is integrated, and not
// before. While T1 is unclaimed, or claimed by an integrate run that has not ended, the pass wakes nothing. When the run
// ends passed with T1 composed, the pass adds the wait's trigger once, naming T1 as integrated, and a later pass at the
// same sight adds no second trigger.
func TestWaitTaskIntegratedWakesPlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := waitTaskStore(t)
	runner := newRunner(s, &fakePlanner{}, &fakeBuilder{})

	runner.passWaits(ctx)
	if got := waitTaskTriggers(t, s); len(got) != 0 {
		t.Fatalf("wait triggers before T1 is claimed = %+v, want none", got)
	}

	waitTaskClaim(t, s)
	runner.passWaits(ctx)
	if got := waitTaskTriggers(t, s); len(got) != 0 {
		t.Fatalf("wait triggers while the batch of T1 runs = %+v, want none", got)
	}

	waitTaskEnd(t, s)
	runner.passWaits(ctx)
	const want = `Waiting for "main", and its condition {task: 1} holds: T1 integrated. 2h0m0s left to the deadline.`
	got := waitTaskTriggers(t, s)
	if len(got) != 1 || got[0].ID != "wait:1:1" || got[0].State != "pending" || got[0].Cause != want {
		t.Fatalf("wait triggers after the batch passed = %+v, want one pending wait:1:1 with cause %q", got, want)
	}
	wait, found, err := s.StandingWait(ctx, waitTaskEpic)
	if err != nil || !found {
		t.Fatalf("StandingWait of %s = found %v, err %v; want the standing wait", waitTaskEpic, found, err)
	}
	if wait.Wakes != 1 || !wait.SawPhase(0, taskIntegratedSight) {
		t.Errorf("standing wait wakes %d, seen %q; want 1 wake, seen %q", wait.Wakes, wait.Seen, taskIntegratedSight)
	}

	runner.passWaits(ctx)
	if got := waitTaskTriggers(t, s); len(got) != 1 {
		t.Errorf("wait triggers after a second pass at the same sight = %+v, want still one", got)
	}
}

// TestWaitTaskIntegratedRefusesUnknownTask: the plan check refuses a wait condition that names a task the epic does not
// hold, or one that is failed, a gap or split, each line naming the task and the reason, and it passes a wait on a task
// that can be waited for.
func TestWaitTaskIntegratedRefusesUnknownTask(t *testing.T) {
	t.Parallel()
	tasks := []store.ChangeTask{
		{Seq: 1, Status: "open"}, {Seq: 2, Status: "failed"}, {Seq: 3, Status: store.TaskGap},
		{Seq: 4, Status: store.TaskSplit},
	}
	passes := func(string) error { return nil }
	cases := []struct {
		name  string
		until string
		want  []string
	}{
		{"open_task_passes", `[{"task":1}]`, nil},
		{"unknown_task_refused", `[{"task":9}]`, []string{
			"actions[0] wait until[0].task: T9 names no task of the epic",
		}},
		{"failed_task_refused", `[{"task":2}]`, []string{
			"actions[0] wait until[0].task: T2 names a failed task",
		}},
		{"gap_task_refused", `[{"task":3}]`, []string{
			"actions[0] wait until[0].task: T3 names a gap task",
		}},
		{"split_task_refused", `[{"task":4}]`, []string{
			"actions[0] wait until[0].task: T4 names a split task; name its descendants",
		}},
		{"second_condition_named", `[{"epic":"orrery-5e6f7a8/other"},{"task":9}]`, []string{
			"actions[0] wait until[1].task: T9 names no task of the epic",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := `{"for":"main","until":` + tc.until + `,"check":"5m","max":"1h"}`
			encoded, err := json.Marshal(args)
			if err != nil {
				t.Fatalf("marshal args: %v", err)
			}
			raw := json.RawMessage(`{"status":"done","decisions":[],"tasks":[],"outline":"o","questions":[],` +
				`"actions":[{"kind":"wait","args":` + string(encoded) + `,"reason":"the task integrates"}],` +
				`"outcome":"wait"}`)
			ret, err := planner.Parse(raw)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := planner.Check(ret, nil, tasks, passes, passes); !slices.Equal(got, tc.want) {
				t.Errorf("Check of wait until %s = %q, want %q", tc.until, got, tc.want)
			}
		})
	}
}

// TestWaitTaskIntegratedPromptLine: the planner's prompt, of a turn a wait woke, shows a task condition as T<n> integrated
// with the reading it last showed, and says it is not read yet before its first reading.
func TestWaitTaskIntegratedPromptLine(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: waitTaskEpic, Phase: runPhase, Created: runClock(), Changed: runClock()}
	triggers := []store.EpicTrigger{{ID: "wait:1:1", Cause: "the task integrated"}}
	cases := []struct {
		name string
		seen []string
		want string
	}{
		{"not_read_yet", nil, `- T1 integrated: not read yet`},
		{"last_read", []string{taskIntegratedSight}, `- T1 integrated: last read "integrated"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			held := planner.Held{
				Wait: store.Wait{
					Epic: waitTaskEpic, Seq: 1, For: "main", Until: []store.WaitCondition{{Task: 1}},
					Start: runClock(), Check: store.DefaultWaitCheck, Max: store.DefaultWaitMax,
					NextCheck: runClock().Add(store.DefaultWaitCheck), Deadline: runClock().Add(store.DefaultWaitMax),
					Checks: 1, Wakes: 1, Seen: tc.seen, State: "standing",
				},
				Waiting: true, At: runClock(),
			}
			prompt, err := planner.Prompt(epic, 2, triggers, nil, nil, held, store.ParkHistory{})
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			if !strings.Contains(prompt, tc.want) {
				t.Errorf("prompt lacks the condition line %q", tc.want)
			}
		})
	}
}

func TestWaitTaskIntegratedSplit(t *testing.T) {
	t.Parallel()
	s := waitTaskStore(t)
	flow, err := s.EpicFlow(t.Context(), waitTaskEpic)
	if err != nil {
		t.Fatal(err)
	}
	flow.Epic.Tasks = []store.ChangeTask{
		{Seq: 1, Status: store.TaskSplit},
		{Seq: 2, SplitFrom: 1, Status: "done", Batch: waitTaskBatch},
		{Seq: 3, SplitFrom: 1, Status: store.TaskSplit},
		{Seq: 4, SplitFrom: 3, Status: "done", Batch: waitTaskBatch},
		{Seq: 5, SplitFrom: 3, Status: "done", Batch: waitTaskBatch},
	}
	flow.Runs = []store.NodeRun{
		{Kind: kindIntegrate, Path: waitTaskBatch, State: store.NodeEnded, Outcome: outcomePassed,
			Result: `{"composed":[{"task":2},{"task":4}]}`},
	}
	runner := newRunner(specialistFlow{Store: s, flow: flow}, &fakePlanner{}, &fakeBuilder{})
	runner.passWaits(t.Context())
	if got := waitTaskTriggers(t, s); len(got) != 0 {
		t.Fatalf("premature wake: %+v", got)
	}
	flow.Runs[0].Result = `{"composed":[{"task":2},{"task":4},{"task":5}]}`
	runner.passWaits(t.Context())
	runner.passWaits(t.Context())
	if got := waitTaskTriggers(t, s); len(got) != 1 {
		t.Fatalf("want one wake after every leaf integrated: %+v", got)
	}
}

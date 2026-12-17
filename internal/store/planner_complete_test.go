package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// completedAt is the second the completion tests stamp on a finished turn.
func completedAt() time.Time {
	return time.Unix(1700000900, 0)
}

// plannedTurn is a valid planner return: two decisions, two tasks of two files and two Requirements each, one
// question, and the outline and outcome of a turn that works.
func plannedTurn() PlannerTurnResult {
	return PlannerTurnResult{
		Decisions: []string{"Store the plan in rows", "Keep decisions append only"},
		Tasks: []EpicTaskInput{
			{
				Title: "Write the store", Deliverable: "CompleteTurn stores the plan",
				Files: []string{"a.go", "b.go"}, Requirements: []string{"R5", "R6"}, Gate: "check",
				Evidence: evidence.Item{
					Capture: []string{"scripts/check"}, Limit: 1800, Artifacts: []string{"out/report.txt"},
					Conclusion: "the store keeps the plan", Judge: "the store judge",
				},
			},
			{
				Title: "Read the store", Deliverable: "Reads see the plan",
				Files: []string{"c.go", "d.go"}, Requirements: []string{"R7", "R8"}, Gate: "race",
				Evidence: evidence.Item{
					Supplied: []string{"docs/read.md"}, Conclusion: "reads see the plan", Judge: "the read judge",
				},
			},
		},
		Outline: "Store, then read",
		Questions: []EpicQuestionInput{{
			Label: "keep-old-tasks", Text: "Keep the old tasks?",
			Choices: []EpicChoice{
				{ID: "keep", Does: "Keep the open tasks as planned."},
				{ID: "drop", Does: "Drop the open tasks and plan again."},
			},
			Recommended: "keep", Why: "The open tasks match the contract.", Confidence: "high",
		}},
		Outcome: "work",
	}
}

// keepChoicesJSON is the stored choices of plannedTurn's question.
const keepChoicesJSON = `[{"id":"keep","does":"Keep the open tasks as planned."},` +
	`{"id":"drop","does":"Drop the open tasks and plan again."}]`

// planTables returns the tables one planner turn writes.
func planTables() []string {
	return []string{
		"epic_turns", "epic_turn_decisions", "epic_tasks", "epic_task_files", "epic_task_requirements",
		"epic_questions", "epic_triggers",
	}
}

// planRowsOf returns the rows of every table a planner turn writes, by table name.
func planRowsOf(t *testing.T, s *Store) map[string][][]any {
	t.Helper()
	out := make(map[string][][]any)
	for _, table := range planTables() {
		out[table] = rowsOf(t, s.db.DB, table)
	}
	return out
}

func TestCompleteTurnStoresEveryRowAndConsumesItsTriggers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	want := map[string][][]any{
		"epic_turn_decisions": {
			{id, int64(1), int64(1), "Store the plan in rows"},
			{id, int64(1), int64(2), "Keep decisions append only"},
		},
		"epic_tasks": {
			{id, int64(1), int64(1), "Write the store", "CompleteTurn stores the plan", "open", "check",
				`{"capture":["scripts/check"],"limit":1800,"artifacts":["out/report.txt"],"supplied":null,` +
					`"conclusion":"the store keeps the plan","judge":"the store judge"}`,
				"", "", int64(0), int64(0), "", "", "", "", "", "", "", "", int64(0), int64(0), "", "", "[]",
				int64(0), "", int64(0), "[]", "", "[]", int64(0), "", "", int64(0), int64(0), "", "", "", "", "", "[]",
				"", "", "[]", int64(0), ""},
			{id, int64(2), int64(1), "Read the store", "Reads see the plan", "open", "race",
				`{"capture":null,"limit":0,"artifacts":null,"supplied":["docs/read.md"],` +
					`"conclusion":"reads see the plan","judge":"the read judge"}`,
				"", "", int64(0), int64(0), "", "", "", "", "", "", "", "", int64(0), int64(0), "", "", "[]",
				int64(0), "", int64(0), "[]", "", "[]", int64(0), "", "", int64(0), int64(0), "", "", "", "", "", "[]",
				"", "", "[]", int64(0), ""},
		},
		"epic_task_files": {
			{id, int64(1), int64(1), "a.go"},
			{id, int64(1), int64(2), "b.go"},
			{id, int64(2), int64(1), "c.go"},
			{id, int64(2), int64(2), "d.go"},
		},
		"epic_task_requirements": {
			{id, int64(1), int64(1), "R5"},
			{id, int64(1), int64(2), "R6"},
			{id, int64(2), int64(1), "R7"},
			{id, int64(2), int64(2), "R8"},
		},
		"epic_questions": {
			{id, int64(1), int64(1), "Keep the old tasks?", "open", "keep-old-tasks", keepChoicesJSON, "keep",
				"The open tasks match the contract.", "high", int64(0), int64(0), "", int64(0), "", "", "", int64(0),
				int64(1), "", "", "[]"},
		},
		"epic_turns": {
			{id, int64(1), "", "succeeded", "", int64(len(seededDecisions())), "Store, then read", "work",
				int64(1700000500), int64(1700000900), int64(0), int64(0), int64(0)},
		},
		"epic_triggers": {
			{id, createdTriggerID, createdTriggerCause, "consumed", int64(1), int64(1700000000)},
			{id, "t2", "test trigger", "consumed", int64(1), int64(1700000000)},
		},
	}
	got := planRowsOf(t, s)
	for _, table := range planTables() {
		if !reflect.DeepEqual(got[table], want[table]) {
			t.Errorf("%s after CompleteTurn = %v, want %v", table, got[table], want[table])
		}
	}
}

func TestSecondCompleteTurnContinuesTaskAndQuestionSeqs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("first ClaimTurn: %v", err)
	}
	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("first CompleteTurn: %v", err)
	}

	if err := s.fixtureQueries().InsertEpicTrigger(ctx, sqlcgen.InsertEpicTriggerParams{
		Epic: id, ID: "t3", Cause: "later trigger", State: "pending", Turn: 0, Created: epicCreated().Unix(),
	}); err != nil {
		t.Fatalf("insert trigger t3: %v", err)
	}
	if _, err := s.ClaimTurn(ctx, id, claimedAt().Add(time.Minute)); err != nil {
		t.Fatalf("second ClaimTurn: %v", err)
	}
	later := PlannerTurnResult{
		Tasks: []EpicTaskInput{{
			Title: "Third task", Deliverable: "Seq continues", Files: []string{"e.go"}, Requirements: []string{"R9"},
			Gate: "check", Evidence: evidence.Item{
				Capture: []string{"scripts/check"}, Limit: 1800, Conclusion: "the third task", Judge: "third judge",
			},
		}},
		Questions: []EpicQuestionInput{shapedQuestion("is-second-turn-right", "Is the second turn right?")},
		Outcome:   "wait",
	}
	if err := s.CompleteTurn(ctx, id, 2, later, completedAt().Add(time.Minute)); err != nil {
		t.Fatalf("second CompleteTurn: %v", err)
	}

	want := map[string][][]any{
		"epic_turn_decisions": {
			{id, int64(1), int64(1), "Store the plan in rows"},
			{id, int64(1), int64(2), "Keep decisions append only"},
		},
		"epic_tasks": {
			{id, int64(1), int64(1), "Write the store", "CompleteTurn stores the plan", "open", "check",
				`{"capture":["scripts/check"],"limit":1800,"artifacts":["out/report.txt"],"supplied":null,` +
					`"conclusion":"the store keeps the plan","judge":"the store judge"}`,
				"", "", int64(0), int64(0), "", "", "", "", "", "", "", "", int64(0), int64(0), "", "", "[]",
				int64(0), "", int64(0), "[]", "", "[]", int64(0), "", "", int64(0), int64(0), "", "", "", "", "", "[]",
				"", "", "[]", int64(0), ""},
			{id, int64(2), int64(1), "Read the store", "Reads see the plan", "open", "race",
				`{"capture":null,"limit":0,"artifacts":null,"supplied":["docs/read.md"],` +
					`"conclusion":"reads see the plan","judge":"the read judge"}`,
				"", "", int64(0), int64(0), "", "", "", "", "", "", "", "", int64(0), int64(0), "", "", "[]",
				int64(0), "", int64(0), "[]", "", "[]", int64(0), "", "", int64(0), int64(0), "", "", "", "", "", "[]",
				"", "", "[]", int64(0), ""},
			{id, int64(3), int64(2), "Third task", "Seq continues", "open", "check",
				`{"capture":["scripts/check"],"limit":1800,"artifacts":null,"supplied":null,` +
					`"conclusion":"the third task","judge":"third judge"}`,
				"", "", int64(0), int64(0), "", "", "", "", "", "", "", "", int64(0), int64(0), "", "", "[]",
				int64(0), "", int64(0), "[]", "", "[]", int64(0), "", "", int64(0), int64(0), "", "", "", "", "", "[]",
				"", "", "[]", int64(0), ""},
		},
		"epic_task_files": {
			{id, int64(1), int64(1), "a.go"},
			{id, int64(1), int64(2), "b.go"},
			{id, int64(2), int64(1), "c.go"},
			{id, int64(2), int64(2), "d.go"},
			{id, int64(3), int64(1), "e.go"},
		},
		"epic_task_requirements": {
			{id, int64(1), int64(1), "R5"},
			{id, int64(1), int64(2), "R6"},
			{id, int64(2), int64(1), "R7"},
			{id, int64(2), int64(2), "R8"},
			{id, int64(3), int64(1), "R9"},
		},
		"epic_questions": {
			{id, int64(1), int64(1), "Keep the old tasks?", "open", "keep-old-tasks", keepChoicesJSON, "keep",
				"The open tasks match the contract.", "high", int64(0), int64(0), "", int64(0), "", "", "", int64(0),
				int64(1), "", "", "[]"},
			{id, int64(2), int64(2), "Is the second turn right?", "open", "is-second-turn-right", syntheticChoicesJSON,
				"first", "Synthetic reason.", "medium", int64(0), int64(0), "", int64(0), "", "", "", int64(0),
				int64(1), "", "", "[]"},
		},
		"epic_turns": {
			{id, int64(1), "", "succeeded", "", int64(len(seededDecisions())), "Store, then read", "work",
				int64(1700000500), int64(1700000900), int64(0), int64(0), int64(0)},
			{id, int64(2), "", "succeeded", "", int64(len(seededDecisions())), "", "wait",
				int64(1700000560), int64(1700000960), int64(0), int64(0), int64(0)},
		},
		"epic_triggers": {
			{id, createdTriggerID, createdTriggerCause, "consumed", int64(1), int64(1700000000)},
			{id, "t2", "test trigger", "consumed", int64(1), int64(1700000000)},
			{id, "t3", "later trigger", "consumed", int64(2), int64(1700000000)},
		},
	}
	got := planRowsOf(t, s)
	for _, table := range planTables() {
		if !reflect.DeepEqual(got[table], want[table]) {
			t.Errorf("%s after second CompleteTurn = %v, want %v", table, got[table], want[table])
		}
	}
}

func TestCompleteTurnRefusesATurnThatIsNotRunningAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	before := planRowsOf(t, s)

	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); !errors.Is(err, ErrTurnNotRunning) {
		t.Errorf("CompleteTurn of succeeded turn err = %v, want ErrTurnNotRunning", err)
	}
	if err := s.CompleteTurn(ctx, id, 9, plannedTurn(), completedAt()); !errors.Is(err, ErrTurnNotRunning) {
		t.Errorf("CompleteTurn of missing turn err = %v, want ErrTurnNotRunning", err)
	}
	if got := planRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("plan rows after refused CompleteTurn = %v, want %v", got, before)
	}
}

func TestFailedCompleteTurnLeavesNoTaskQuestionOrConsumedTrigger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	// A decision already stored at position 2 makes the second decision of the return collide with it.
	const storedFirst = `INSERT INTO epic_turn_decisions (epic, turn, position, text) VALUES ($1, 1, 2, 'stored first')`
	if _, err := s.fixtureExec(context.Background(), storedFirst, id); err != nil {
		t.Fatalf("insert colliding decision: %v", err)
	}
	before := planRowsOf(t, s)

	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err == nil {
		t.Fatalf("CompleteTurn with a colliding decision: err = nil, want a write failure")
	}
	if got := planRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("plan rows after failed CompleteTurn = %v, want %v", got, before)
	}
	if got := rowsOf(t, s.db.DB, "epic_tasks"); len(got) != 0 {
		t.Errorf("epic_tasks after failed CompleteTurn = %v, want none", got)
	}
}

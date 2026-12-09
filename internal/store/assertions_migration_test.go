package store

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
)

// textOf returns the text the query returns as its only value.
func textOf(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var text string
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&text); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return text
}

// TestEpicTaskContributesReadBackInOrder stores two tasks with contributions and reads them back: each task keeps its
// Requirements apart from its contributions, and the contributions come back in the order the plan gave them.
func TestEpicTaskContributesReadBackInOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := EpicPlan{
		Tasks: []EpicTaskInput{
			{
				Title: "Contribute in order", Deliverable: "contributions keep their order",
				Requirements: []string{"R3"}, Contributes: []string{"R9", "R2", "R7"}, Gate: "check",
			},
			{
				Title: "Contribute once", Deliverable: "one contribution",
				Requirements: []string{"R5"}, Contributes: []string{"R4"}, Gate: "race",
			},
		},
		Outline: "Contribute, then read", Outcome: "work",
	}
	if err := s.CompleteTurn(ctx, id, 1, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	row, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	wantRequirements := [][]string{{"R3"}, {"R5"}}
	wantContributes := [][]string{{"R9", "R2", "R7"}, {"R4"}}
	if len(row.Tasks) != len(wantContributes) {
		t.Fatalf("tasks read back = %d, want %d", len(row.Tasks), len(wantContributes))
	}
	for i, task := range row.Tasks {
		if !reflect.DeepEqual(task.Requirements, wantRequirements[i]) ||
			!reflect.DeepEqual(task.Contributes, wantContributes[i]) {
			t.Errorf("task %d read back: requirements %v, contributes %v; want %v and %v",
				i+1, task.Requirements, task.Contributes, wantRequirements[i], wantContributes[i])
		}
	}
}

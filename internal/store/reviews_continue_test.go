package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"
)

// TestReviewsContinueAddTaskReviewStoresUndeterminedWithItsReason: a review gate that gave no verdict is stored as
// undetermined with the reason it ended so, and the build moves on to the next gate in the same write.
func TestReviewsContinueAddTaskReviewStoresUndeterminedWithItsReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)
	review := TaskBuild{Stage: "review", Base: buildBase, Attempt: 1}
	if err := s.SetTaskBuild(ctx, buildEpic, 1, TaskBuild{}, review); err != nil {
		t.Fatalf("SetTaskBuild: %v", err)
	}
	next := TaskBuild{Stage: "review", Base: buildBase, Attempt: 1, GatePos: 1}
	stored := TaskReview{
		Attempt: 1, Position: 0, Gate: "check", Step: "review-1-0", Verdict: "undetermined",
		Reason: "gate_failed: limit ran out",
	}
	if err := s.AddTaskReview(ctx, buildEpic, 1, review, next, stored); err != nil {
		t.Fatalf("AddTaskReview of an undetermined review: %v", err)
	}
	task := buildTaskOf(t, s, 1)
	if task.Build != next {
		t.Errorf("build after AddTaskReview = %+v, want %+v", task.Build, next)
	}
	if want := []TaskReview{stored}; !reflect.DeepEqual(task.Reviews, want) {
		t.Errorf("reviews after AddTaskReview = %+v, want %+v", task.Reviews, want)
	}
}

// TestReviewsContinueSetTaskBuildNotesStoresTheNotesAndTells: a write stores the task's whole list of notes, the build
// it moves to and the tells it adds, in one write, and a stale build writes none of them.
func TestReviewsContinueSetTaskBuildNotesStoresTheNotesAndTells(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)
	from := buildTaskOf(t, s, 1).Build
	to := TaskBuild{Stage: "implement", Base: buildBase, Attempt: 1}
	notes := []string{"T1 red: the conclusion holds at the base (exit 0)"}
	at := time.Unix(1700000500, 0)
	if err := s.SetTaskBuildNotes(ctx, buildEpic, 1, from, to, notes, notes, at); err != nil {
		t.Fatalf("SetTaskBuildNotes: %v", err)
	}
	task := buildTaskOf(t, s, 1)
	if task.Build != to {
		t.Errorf("build after SetTaskBuildNotes = %+v, want %+v", task.Build, to)
	}
	if !reflect.DeepEqual(task.Notes, notes) {
		t.Errorf("notes after SetTaskBuildNotes = %q, want %q", task.Notes, notes)
	}
	if got := queryRows(
		t,
		s.db.DB,
		`SELECT text FROM epic_tells WHERE epic = $1 ORDER BY seq`,
		buildEpic,
	); !reflect.DeepEqual(
		got,
		[][]any{{notes[0]}},
	) {
		t.Errorf("tells after SetTaskBuildNotes = %v, want the note told once", got)
	}

	stale := TaskBuild{Stage: "red", Base: buildBase}
	err := s.SetTaskBuildNotes(ctx, buildEpic, 1, stale, stale, []string{"stale"}, []string{"stale"}, at)
	if !errors.Is(err, ErrTaskMoved) {
		t.Fatalf("SetTaskBuildNotes from a stale build: err = %v, want ErrTaskMoved", err)
	}
	if got := buildTaskOf(t, s, 1).Notes; !reflect.DeepEqual(got, notes) {
		t.Errorf("notes after a stale SetTaskBuildNotes = %q, want %q", got, notes)
	}
}

// queryRows returns the rows query gives on db, each as its column values in column order.
func queryRows(t *testing.T, db *sql.DB, query string, args ...any) [][]any {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatalf("query %s: %v", query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of %s: %v", query, err)
	}
	var out [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatalf("scan %s: %v", query, err)
		}
		out = append(out, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s: %v", query, err)
	}
	return out
}

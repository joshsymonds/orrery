package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// stallEpic is the invented epic the stall tests create.
const stallEpic = "orrery-5e6f7a8/epic-stall"

// stallAt is the second the stall tests stamp a stall at.
func stallAt() time.Time {
	return time.Unix(1700000700, 0)
}

// openStallStore opens a store with stallEpic created from fullEpic.
func openStallStore(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(stallEpic))
	return s
}

// storedTrigger reads the cause, state and created second of trigger id of stallEpic.
func storedTrigger(t *testing.T, s *Store, id string) (string, string, int64) {
	t.Helper()
	var cause, state string
	var created int64
	if err := s.db.QueryRow(
		`SELECT cause, state, created FROM epic_triggers WHERE epic = $1 AND id = $2`, stallEpic, id,
	).Scan(&cause, &state, &created); err != nil {
		t.Fatalf("read trigger %s of %s: %v", id, stallEpic, err)
	}
	return cause, state, created
}

// storedParkOf reads the park reason and park class of stallEpic.
func storedParkOf(t *testing.T, s *Store) (string, string) {
	t.Helper()
	var parked, class string
	if err := s.db.QueryRow(
		`SELECT parked, park_class FROM epics WHERE id = $1`, stallEpic,
	).Scan(&parked, &class); err != nil {
		t.Fatalf("read park of %s: %v", stallEpic, err)
	}
	return parked, class
}

// storedStrings returns the first text column of each row query gives.
func storedStrings(t *testing.T, s *Store, query string, args ...any) []string {
	t.Helper()
	rows, err := s.db.Query(query, args...)
	if err != nil {
		t.Fatalf("query %s: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("scan %s: %v", query, err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read %s: %v", query, err)
	}
	return out
}

func TestEpicStallWakesMarkCountsEachTaskRunAndAction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStallStore(t)
	steps := []struct {
		name  string
		query string
		want  StallMark
	}{
		{
			name: "a task",
			query: `INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, status)
				VALUES ($1, 1, 1, 'Task', 'Deliverable', 'open')`,
			want: StallMark{Tasks: 1},
		},
		{
			name: "a node run with two attempts",
			query: `INSERT INTO epic_node_runs (epic, path, id, node, kind, state, attempt)
				VALUES ($1, 'plan/S1/verify', 'id-verify', 'verify', 'gate', 'running', 2)`,
			want: StallMark{Runs: 3},
		},
		{
			name: "a planner action",
			query: `INSERT INTO planner_actions (epic, turn, position, kind, reason, state)
				VALUES ($1, 1, 1, 'retry_epic', 'retry it', 'taken')`,
			want: StallMark{Actions: 1},
		},
		{
			name:  "an epic action",
			query: `INSERT INTO epic_actions (epic, seq, kind, maker, at) VALUES ($1, 1, 'pause', 'owner', 1700000000)`,
			want:  StallMark{Actions: 1},
		},
	}
	before, err := s.StallMark(ctx, stallEpic)
	if err != nil {
		t.Fatalf("StallMark: %v", err)
	}
	for _, step := range steps {
		if _, err := s.fixtureExec(ctx, step.query, stallEpic); err != nil {
			t.Fatalf("add %s: %v", step.name, err)
		}
		after, err := s.StallMark(ctx, stallEpic)
		if err != nil {
			t.Fatalf("StallMark after %s: %v", step.name, err)
		}
		got := StallMark{Tasks: after.Tasks - before.Tasks, Runs: after.Runs - before.Runs,
			Actions: after.Actions - before.Actions}
		if got != step.want {
			t.Errorf("StallMark moved by %+v after %s, want %+v", got, step.name, step.want)
		}
		before = after
	}
}

func TestEpicStallWakesRecordsTheStallWithItsMarkAndPendingTrigger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStallStore(t)
	const cause = "no progress since the last pass"
	mark := StallMark{Tasks: 2, Runs: 5, Actions: 3}

	if _, ok, err := s.LatestStall(ctx, stallEpic); err != nil || ok {
		t.Fatalf("LatestStall before any wake = %v, %v; want no stall", ok, err)
	}
	if err := s.WakeStall(ctx, stallEpic, cause, mark, stallAt()); err != nil {
		t.Fatalf("WakeStall: %v", err)
	}
	latest, ok, err := s.LatestStall(ctx, stallEpic)
	if err != nil {
		t.Fatalf("LatestStall: %v", err)
	}
	want := EpicStall{Seq: 1, At: stallAt(), Mark: mark, Parked: false}
	if !ok || !reflect.DeepEqual(latest, want) {
		t.Errorf("LatestStall = %+v, %v; want %+v, true", latest, ok, want)
	}
	gotCause, state, created := storedTrigger(t, s, "stall:1")
	if gotCause != cause || state != "pending" || created != stallAt().Unix() {
		t.Errorf("trigger stall:1 = cause %q, state %q, created %d; want cause %q, pending, created %d",
			gotCause, state, created, cause, stallAt().Unix())
	}

	// A later wake numbers the next seq and its trigger from it.
	if err := s.WakeStall(ctx, stallEpic, cause, mark, stallAt()); err != nil {
		t.Fatalf("second WakeStall: %v", err)
	}
	latest, _, err = s.LatestStall(ctx, stallEpic)
	if err != nil {
		t.Fatalf("LatestStall after second wake: %v", err)
	}
	if latest.Seq != 2 {
		t.Errorf("LatestStall seq after second wake = %d, want 2", latest.Seq)
	}
	if _, state, _ := storedTrigger(t, s, "stall:2"); state != "pending" {
		t.Errorf("trigger stall:2 state = %q, want pending", state)
	}
}

func TestEpicStallParksWakeThePlannerWithTheReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStallStore(t)
	const reason = "idle twice with nothing changed"
	mark := StallMark{Tasks: 1, Runs: 4, Actions: 2}

	if err := s.ParkStall(ctx, stallEpic, reason, mark, stallAt()); err != nil {
		t.Fatalf("ParkStall: %v", err)
	}
	parked, class := storedParkOf(t, s)
	if parked != reason || class != string(ParkClassStall) || ParkClassStall.OpensQuestion() {
		t.Errorf("park of %s = %q, class %q; want %q, class %q, a planner class", stallEpic, parked, class, reason,
			ParkClassStall)
	}
	questions := storedStrings(t, s, `SELECT text FROM epic_questions WHERE epic = $1 ORDER BY seq`, stallEpic)
	if len(questions) != 0 {
		t.Errorf("questions = %q, want none: the planner answers a stall park", questions)
	}
	tells := storedStrings(t, s, `SELECT text FROM epic_tells WHERE epic = $1 ORDER BY seq`, stallEpic)
	if len(tells) != 0 {
		t.Errorf("tells = %q, want none", tells)
	}
	triggers := storedStrings(t, s,
		`SELECT id || ' ' || cause FROM epic_triggers WHERE epic = $1 AND state = 'pending' AND id LIKE 'park:%'`,
		stallEpic)
	if len(triggers) != 1 || !strings.HasSuffix(triggers[0], " "+reason) {
		t.Errorf("pending park triggers = %q, want one whose cause is %q", triggers, reason)
	}
	latest, ok, err := s.LatestStall(ctx, stallEpic)
	if err != nil {
		t.Fatalf("LatestStall: %v", err)
	}
	want := EpicStall{Seq: 1, At: stallAt(), Mark: mark, Parked: true}
	if !ok || !reflect.DeepEqual(latest, want) {
		t.Errorf("LatestStall = %+v, %v; want %+v, true", latest, ok, want)
	}
}

// TestEpicStallParksJoinOneChain checks that the stall parks of an epic join one chain, so the planner's turn on a
// later stall park reads the earlier one in its park history, and the streak line counts the stall that came back
// after the retry with no progress.
func TestEpicStallParksJoinOneChain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStallStore(t)
	const first, second = "idle with no plan run to wake", "idle again: the last stall changed nothing"
	if err := s.ParkStall(ctx, stallEpic, first, StallMark{Tasks: 1}, stallAt()); err != nil {
		t.Fatalf("ParkStall: %v", err)
	}
	if err := s.RetryEpic(ctx, stallEpic, Maker{By: MakerOwner}, stallAt()); err != nil {
		t.Fatalf("RetryEpic: %v", err)
	}
	if err := s.ParkStall(ctx, stallEpic, second, StallMark{Tasks: 1}, stallAt()); err != nil {
		t.Fatalf("second ParkStall: %v", err)
	}
	history, err := s.ParkHistory(ctx, stallEpic)
	if err != nil {
		t.Fatalf("ParkHistory: %v", err)
	}
	if history.Park != second || !reflect.DeepEqual(history.Earlier, []string{first}) || history.Streak != 1 {
		t.Errorf("park history = %+v, want %q held with %q before it on its chain, and a streak of 1: the stall came "+
			"back with no progress since the first", history, second, first)
	}
}

func TestEpicStallParksRetryEndsThePark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStallStore(t)
	const reason = "idle with no plan run to wake"

	if err := s.ParkStall(ctx, stallEpic, reason, StallMark{Tasks: 1}, stallAt()); err != nil {
		t.Fatalf("ParkStall: %v", err)
	}
	before := storedStrings(t, s, `SELECT id || ' ' || state FROM epic_triggers WHERE epic = $1 ORDER BY id`, stallEpic)
	if err := s.RetryEpic(ctx, stallEpic, Maker{By: MakerOwner}, stallAt()); err != nil {
		t.Fatalf("RetryEpic: %v", err)
	}
	if parked, _ := storedParkOf(t, s); parked != "" {
		t.Errorf("park of %s after retry = %q, want none", stallEpic, parked)
	}
	after := storedStrings(t, s, `SELECT id || ' ' || state FROM epic_triggers WHERE epic = $1 ORDER BY id`, stallEpic)
	if !reflect.DeepEqual(after, before) {
		t.Errorf("triggers after retry = %q, want %q: the park's own trigger wakes the planner, and the retry adds "+
			"none", after, before)
	}
}

// TestEpicStallParkTriggerCarriesTheWholeReason: a planner park's trigger carries its whole reason, so a stall cause
// past TurnReasonMax bytes, one line for each of many idle tasks, reaches the planner whole, while the epic's park and
// its park row keep the reason cut.
func TestEpicStallParkTriggerCarriesTheWholeReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStallStore(t)
	reason := "no progress since the last pass" + strings.Repeat("\n- T9 \"a task\": stage implement; no hold", 60)
	if len(reason) <= TurnReasonMax {
		t.Fatalf("reason is %d bytes, want it past TurnReasonMax", len(reason))
	}
	if err := s.ParkStall(ctx, stallEpic, reason, StallMark{Tasks: 1}, stallAt()); err != nil {
		t.Fatalf("ParkStall: %v", err)
	}
	causes := storedStrings(t, s, `SELECT cause FROM epic_triggers WHERE epic = $1 AND id LIKE 'park:%'`, stallEpic)
	if len(causes) != 1 || causes[0] != reason {
		t.Errorf("park trigger causes = %d of lengths %v, want one with the whole reason", len(causes), causes)
	}
	if parked, _ := storedParkOf(t, s); len(parked) > TurnReasonMax {
		t.Errorf("epic park reason is %d bytes, want it cut to %d", len(parked), TurnReasonMax)
	}
}

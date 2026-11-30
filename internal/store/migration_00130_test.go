package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// This file checks migration 00130_drop_park_bound.sql, which drops epic_parks.state and hands each epic parked
// retry_bound back to the planner. A store at version 124 holds three epics seeded the old way. The first was sent to
// the owner as retry_bound after the planner's park_recurs on its second node park: its rows are two parks of one
// chain, the second stored owner, a taken retry_node and a taken park_recurs on the chain, a pending park_new, an open
// park question with its tell, a decision and two consumed triggers. The second holds a node park the planner answers,
// and the third is parked retry_bound with no park row. Open migrates the store to the newest version.

// The epics TestMigration00130HandsRetryBoundParksToThePlanner seeds, and the reasons of the two parks of the first.
const (
	handedBackEpic  = "orrery-0123456/parked-retry-bound"
	plannerNodeEpic = "orrery-0123456/parked-node"
	noParkRowEpic   = "orrery-0123456/retry-bound-no-row"
	firstNodePark   = "workflow node check failed: exit 1"
	secondNodePark  = "workflow node check failed: exit 1 again"
)

// overtakenByMigration is the why the migration gives a park question it closes as overtaken.
const overtakenByMigration = "no count of the planner's actions or parks sends a park to the owner any more, so the " +
	"planner answers the park again"

// seedRetryBoundStore writes the three epics of TestMigration00130HandsRetryBoundParksToThePlanner into fixture, a
// store at version 124, as the bound left them.
func seedRetryBoundStore(t *testing.T, fixture *sql.DB) {
	t.Helper()
	ctx := context.Background()
	seeds := []struct {
		stmt string
		args []any
	}{
		{`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, parked, park_class, stored_base)
			VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, ?, ?, 'base')`,
			[]any{handedBackEpic, secondNodePark, "retry_bound"}},
		{`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, parked, park_class, stored_base)
			VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, ?, ?, 'base')`,
			[]any{plannerNodeEpic, firstNodePark, "node"}},
		{`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, parked, park_class, stored_base)
			VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, ?, ?, 'base')`,
			[]any{noParkRowEpic, firstNodePark, "retry_bound"}},
		{`INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
			VALUES (?, 1, 'node', 'check', 1, ?, 1700000100, 'planner', 'base', ''),
			(?, 2, 'node', 'check', 1, ?, 1700000200, 'owner', 'base', ''),
			(?, 1, 'node', 'check', 1, ?, 1700000100, 'planner', 'base', '')`,
			[]any{handedBackEpic, firstNodePark, handedBackEpic, secondNodePark, plannerNodeEpic, firstNodePark}},
		{`INSERT INTO planner_actions (epic, turn, position, kind, node, reason, state, park)
			VALUES (?, 1, 1, 'retry_node', 'check', 'the check runs again', 'taken', 1),
			(?, 2, 1, 'park_recurs', '', 'the same check fails the same way', 'taken', 2),
			(?, 3, 1, 'park_new', '', 'a new failure of the check', 'pending', 0)`,
			[]any{handedBackEpic, handedBackEpic, handedBackEpic}},
		{`INSERT INTO epic_questions (epic, seq, turn, text, state, label, choices, recommended, why, confidence)
			VALUES (?, 1, 0, ?, 'open', 'park', '[{"id":"retry","does":"end the park"}]', 'retry', 'why', 'low'),
			(?, 1, 0, ?, 'open', 'park', '[{"id":"retry","does":"end the park"}]', 'retry', 'why', 'low')`,
			[]any{handedBackEpic, secondNodePark, noParkRowEpic, firstNodePark}},
		{
			`INSERT INTO epic_decisions (epic, seq, client_id, text, time) VALUES (?, 1, 'D1', 'Use the store', 1700000000)`,
			[]any{handedBackEpic},
		},
		{`INSERT INTO epic_tells (epic, seq, text, at, question) VALUES (?, 1, ?, 1700000200, 1)`,
			[]any{handedBackEpic, secondNodePark}},
		{`INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
			VALUES (?, 'created', 'epic created', 'consumed', 1, 1700000000),
			(?, 'park:2', ?, 'consumed', 2, 1700000100)`,
			[]any{handedBackEpic, handedBackEpic, firstNodePark}},
	}
	for _, seed := range seeds {
		if _, err := fixture.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}
}

// pendingTriggersOf returns the pending triggers of epic in s.
func pendingTriggersOf(ctx context.Context, t *testing.T, s *Store, epic string) []EpicTrigger {
	t.Helper()
	history, err := s.EpicHistory(ctx, epic)
	if err != nil {
		t.Fatalf("EpicHistory %s: %v", epic, err)
	}
	var pending []EpicTrigger
	for _, trigger := range history.Triggers {
		if trigger.State == triggerPending {
			pending = append(pending, trigger)
		}
	}
	return pending
}

func TestMigration00130HandsRetryBoundParksToThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 124)
	seedRetryBoundStore(t, fixture)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 124: %v", err)
	}
	defer s.Close()

	// 00130 drops epic_parks.state and 00167 adds it back, so every row reads planner, the state the migration gives a
	// row it adds the column to.
	if !hasAny(columnsOf(t, s, "epic_parks"), "state") {
		t.Errorf("epic_parks columns after Open = %v, want state back", columnsOf(t, s, "epic_parks"))
	}
	if states := storedStrings(t, s, `SELECT state FROM epic_parks WHERE state <> 'planner'`); len(states) != 0 {
		t.Errorf("park rows in state %v after Open, want every row planner", states)
	}

	requireHandedBack(ctx, t, s)
	history, err := s.ParkHistory(ctx, handedBackEpic)
	if err != nil {
		t.Fatalf("ParkHistory: %v", err)
	}
	want := ParkHistory{
		Seq: 2, Park: secondNodePark, Earlier: []string{firstNodePark},
		Actions: []string{
			"retry node check: the check runs again (taken)",
			"park recurs: the same check fails the same way (taken)",
		},
		Changes: []string{
			"stored base: unchanged at base", "candidate: unchanged at none", "node runs passed since: none",
			"release steps passed since: none",
		},
		Streak: 1,
	}
	if !reflect.DeepEqual(history, want) {
		t.Errorf("park history after Open = %+v, want %+v", history, want)
	}
	requireOldCallRefused(ctx, t, s)
	requireOthersKept(ctx, t, s)
}

// requireHandedBack fails unless the migration handed handedBackEpic back to the planner: its park is the node class of
// its latest park row, its park question is overtaken with the overtaken note and tell numbered after the epic's own,
// and the pending trigger park:3 wakes the planner with the park reason. An answer to the question is refused as one to
// an overtaken question, naming the note.
func requireHandedBack(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	epic, err := s.Epic(ctx, handedBackEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if epic.ParkClass != ParkClassNode || epic.Parked != secondNodePark {
		t.Errorf("park after Open = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassNode, secondNodePark)
	}
	if len(epic.Questions) != 1 || epic.Questions[0].State != QuestionOvertaken {
		t.Errorf("questions after Open = %+v, want the one park question overtaken", epic.Questions)
	}
	note := "Q1 park closed as overtaken: " + overtakenByMigration + "."
	if n := len(epic.Decisions); n != 2 || epic.Decisions[1].Seq != 2 || epic.Decisions[1].ID != "overtaken:Q1" ||
		epic.Decisions[1].Text != note || epic.Decisions[1].Question != 0 ||
		epic.Decisions[1].Maker != (Maker{By: MakerOrreryd}) || epic.Decisions[1].Time.Before(time.Unix(1700000300, 0)) {
		t.Errorf(
			"decisions after Open = %+v, want D1 then the note %q by orreryd at the migration",
			epic.Decisions,
			note,
		)
	}
	var text string
	var told, question int64
	if err = s.db.QueryRowContext(ctx, `SELECT text, told, question FROM epic_tells WHERE epic = ? AND seq = 2`,
		handedBackEpic).Scan(&text, &told, &question); err != nil {
		t.Fatalf("read tell 2: %v", err)
	}
	if want := "Q1 park is overtaken and takes no answer: " + overtakenByMigration + "."; text != want || told != 0 ||
		question != 0 {
		t.Errorf("tell 2 = %q told %d question %d, want %q untold with no question", text, told, question, want)
	}
	pending := pendingTriggersOf(ctx, t, s, handedBackEpic)
	if len(pending) != 1 || pending[0].ID != "park:3" || pending[0].Cause != secondNodePark ||
		pending[0].Created.Before(time.Unix(1700000300, 0)) {
		t.Errorf("pending triggers after Open = %+v, want park:3 with the park reason", pending)
	}
	_, err = s.AnswerQuestion(ctx, handedBackEpic, "D-retry", "", 1, ChoiceRetry, Maker{}, time.Unix(1700000400, 0))
	var overtaken *QuestionOvertakenError
	if !errors.As(err, &overtaken) || overtaken.Decision() != "overtaken:Q1" {
		t.Errorf("answer to the overtaken question = %v, want the overtaken refusal naming overtaken:Q1", err)
	}
}

// requireOldCallRefused fails unless the pending park_new stored before the migration, carried out after it, is refused
// as an action of no planner kind, and its refusal wakes the planner.
func requireOldCallRefused(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	var call PlannerAction
	actions, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	for _, action := range actions {
		if action.Epic == handedBackEpic && action.Kind == "park_new" {
			call = action
		}
	}
	if call.Epic == "" {
		t.Fatalf("pending actions after Open = %+v, want the park_new of %s", actions, handedBackEpic)
	}
	if _, err = s.CarryOutAction(ctx, call, time.Unix(1700000400, 0)); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}
	want := "planner park new refused: \"park_new\" is not a planner action"
	pending := pendingTriggersOf(ctx, t, s, handedBackEpic)
	causes := make([]string, 0, len(pending))
	for _, trigger := range pending {
		causes = append(causes, trigger.Cause)
	}
	if len(causes) != 2 || !slices.Contains(causes, secondNodePark) || !slices.Contains(causes, want) {
		t.Errorf("pending trigger causes after the old call = %q, want the park trigger and %q", causes, want)
	}
}

// requireOthersKept fails unless the migration left the node park of plannerNodeEpic as it was, and gave noParkRowEpic,
// which has no park row to hand back, the empty class with its park question still open and no trigger.
func requireOthersKept(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	for _, want := range []struct {
		id    string
		class ParkClass
		state string
	}{
		{id: plannerNodeEpic, class: ParkClassNode},
		{id: noParkRowEpic, class: "", state: QuestionOpen},
	} {
		epic, err := s.Epic(ctx, want.id)
		if err != nil {
			t.Fatalf("Epic %s: %v", want.id, err)
		}
		if epic.ParkClass != want.class || epic.Parked != firstNodePark {
			t.Errorf("park of %s after Open = %q %q, want %q %q", want.id, epic.ParkClass, epic.Parked, want.class,
				firstNodePark)
		}
		if want.state != "" && (len(epic.Questions) != 1 || epic.Questions[0].State != want.state) {
			t.Errorf("questions of %s after Open = %+v, want the park question %s", want.id, epic.Questions,
				want.state)
		}
		if pending := pendingTriggersOf(ctx, t, s, want.id); len(pending) != 0 {
			t.Errorf("pending triggers of %s after Open = %+v, want none", want.id, pending)
		}
	}
}

// dropParkBoundDownAndUp is the walk's check of 00130_drop_park_bound.sql: a park row stored after it keeps its row
// when the Down adds epic_parks.state back, as a park the planner answers, and its Up drops the state again. The Down
// adds the column after candidate, where 00118_park_chain_calls.sql placed it before stored_base.
func dropParkBoundDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO epic_parks
				(epic, seq, class, subject, chain, reason, created, stored_base, candidate)
				VALUES ('repo/epic', 1, 'node', 'check', 1, 'the check failed', 1700000000, 'base', 'cand')`,
			); err != nil {
				t.Fatalf("insert park row: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			var state, reason string
			if err := s.db.DB.QueryRow(`SELECT state, reason FROM epic_parks WHERE seq = 1`).
				Scan(&state, &reason); err != nil {
				t.Fatalf("read park row after Down: %v", err)
			}
			if state != "planner" || reason != "the check failed" {
				t.Errorf("park row after Down = state %q reason %q, want planner with its reason kept", state, reason)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "epic_parks"), "state") {
				t.Errorf("epic_parks columns after Up = %v, want no state", columnsOf(t, s, "epic_parks"))
			}
			var reason string
			if err := s.db.DB.QueryRow(`SELECT reason FROM epic_parks WHERE seq = 1`).Scan(&reason); err != nil ||
				reason != "the check failed" {
				t.Errorf("park row after Up = %q (err %v), want its reason kept", reason, err)
			}
		},
		columnsAtEnd: "epic_parks",
	}
}

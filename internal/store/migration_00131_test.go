package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// This file checks migration 00131_stall_planner_park.sql, which hands each epic parked stall to the planner. A store
// at version 130 holds two epics seeded the old way: the first parked stall with an open park question and its tell,
// which the stall class opened, and one park row of an earlier node park; the second parked node, a planner park with
// its row. Open migrates the store to the newest version.

// The epics TestMigration00131HandsStallParksToThePlanner seeds, and the reason of the stall park.
const (
	stalledEpic     = "orrery-0123456/parked-stall"
	nodeParkedEpic  = "orrery-0123456/parked-node-131"
	stallParkReason = "no progress since the last pass; phase accepted; running node runs: none; " +
		"no plan run was running\nopen tasks: none"
	earlierNodePark = "workflow node check failed: exit 1"
)

// seedStallParkStore writes the two epics of TestMigration00131HandsStallParksToThePlanner into fixture, a store at
// version 130, as a stall park left them.
func seedStallParkStore(t *testing.T, fixture *sql.DB) {
	t.Helper()
	ctx := context.Background()
	seeds := []struct {
		stmt string
		args []any
	}{
		{`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, parked, park_class, stored_base, candidate)
			VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, ?, 'stall', 'base', 'cand'),
			(?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, ?, 'node', 'base', '')`,
			[]any{stalledEpic, stallParkReason, nodeParkedEpic, earlierNodePark}},
		{`INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, stored_base, candidate)
			VALUES (?, 1, 'node', 'check', 1, ?, 1700000100, 'base', ''),
			(?, 1, 'node', 'check', 1, ?, 1700000100, 'base', '')`,
			[]any{stalledEpic, earlierNodePark, nodeParkedEpic, earlierNodePark}},
		{`INSERT INTO epic_questions (epic, seq, turn, text, state, label, choices, recommended, why, confidence)
			VALUES (?, 1, 0, ?, 'open', 'park', '[{"id":"retry","does":"end the park"}]', 'retry', 'why', 'low')`,
			[]any{stalledEpic, stallParkReason}},
		{`INSERT INTO epic_tells (epic, seq, text, at, question) VALUES (?, 1, ?, 1700000200, 1)`,
			[]any{stalledEpic, stallParkReason}},
		{`INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
			VALUES (?, 'created', 'epic created', 'consumed', 1, 1700000000)`,
			[]any{stalledEpic}},
	}
	for _, seed := range seeds {
		if _, err := fixture.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}
}

func TestMigration00131HandsStallParksToThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 130)
	seedStallParkStore(t, fixture)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 130: %v", err)
	}
	defer s.Close()

	epic, err := s.Epic(ctx, stalledEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if epic.ParkClass != ParkClassStall || epic.Parked != stallParkReason {
		t.Errorf("park after Open = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassStall, stallParkReason)
	}
	if len(epic.Questions) != 1 || epic.Questions[0].State != QuestionOvertaken {
		t.Errorf("questions after Open = %+v, want the one park question overtaken", epic.Questions)
	}
	note := "Q1 park closed as overtaken: a stall park is the planner's to settle now, so the planner answers the park."
	if n := len(epic.Decisions); n != 1 || epic.Decisions[0].ID != "overtaken:Q1" || epic.Decisions[0].Text != note ||
		epic.Decisions[0].Maker != (Maker{By: MakerOrreryd}) {
		t.Errorf("decisions after Open = %+v, want the note %q by orreryd", epic.Decisions, note)
	}
	pending := pendingTriggersOf(ctx, t, s, stalledEpic)
	if len(pending) != 1 || pending[0].ID != "park:2" || pending[0].Cause != stallParkReason ||
		pending[0].Created.Before(time.Unix(1700000300, 0)) {
		t.Errorf("pending triggers after Open = %+v, want park:2 with the park reason", pending)
	}
	var class, subject, base, candidate string
	var chain int64
	if err = s.db.QueryRowContext(ctx, `SELECT class, subject, chain, stored_base, candidate FROM epic_parks
		WHERE epic = ? AND seq = 2`, stalledEpic).Scan(&class, &subject, &chain, &base, &candidate); err != nil {
		t.Fatalf("read park row 2: %v", err)
	}
	if class != string(ParkClassStall) || subject != "" || chain != 2 || base != "base" || candidate != "cand" {
		t.Errorf("park row 2 = class %q subject %q chain %d base %q candidate %q, want a stall row of its own chain "+
			"with the epic's heads", class, subject, chain, base, candidate)
	}
	history, err := s.ParkHistory(ctx, stalledEpic)
	if err != nil {
		t.Fatalf("ParkHistory: %v", err)
	}
	if history.Seq != 2 || history.Park != stallParkReason || len(history.Earlier) != 0 {
		t.Errorf("park history after Open = %+v, want the stall park held on a chain of its own", history)
	}

	other, err := s.Epic(ctx, nodeParkedEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", nodeParkedEpic, err)
	}
	if other.ParkClass != ParkClassNode || other.Parked != earlierNodePark || other.Changed.Unix() != 1700000300 {
		t.Errorf("node park after Open = %q %q changed %d, want it as it was", other.ParkClass, other.Parked,
			other.Changed.Unix())
	}
	if pending := pendingTriggersOf(ctx, t, s, nodeParkedEpic); len(pending) != 0 {
		t.Errorf("pending triggers of %s after Open = %+v, want none", nodeParkedEpic, pending)
	}
}

// stallPlannerParkDownAndUp is the walk's check of 00131_stall_planner_park.sql: an epic parked stall with the park row
// and pending trigger its Up gave it gets no second row or trigger when the Down, which changes nothing, is followed by
// the Up again.
func stallPlannerParkDownAndUp() migrationCheck {
	const epic, reason = "repo/stalled", "no progress since the last pass"
	count := func(t *testing.T, s *Store, query string) int {
		t.Helper()
		var n int
		if err := s.db.DB.QueryRow(query, epic).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	requireOne := func(t *testing.T, s *Store) {
		t.Helper()
		if n := count(t, s, `SELECT COUNT(*) FROM epic_parks WHERE epic = ? AND class = 'stall'`); n != 1 {
			t.Errorf("stall park rows = %d, want 1", n)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM epic_triggers WHERE epic = ? AND state = 'pending'`); n != 1 {
			t.Errorf("pending triggers = %d, want 1", n)
		}
	}
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			for _, stmt := range []string{
				`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
					created, changed, parked, park_class) VALUES ('` + epic + `', '/work', 'Epic', 'a', 'i', 'serious',
					'a', 't', 'c', 'accepted', 1700000000, 1700000000, '` + reason + `', 'stall')`,
				`INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, stored_base, candidate)
					VALUES ('` + epic + `', 1, 'stall', '', 1, '` + reason + `', 1700000000, '', '')`,
				`INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
					VALUES ('` + epic + `', 'park:1', '` + reason + `', 'pending', 0, 1700000000)`,
			} {
				if _, err := s.db.DB.Exec(stmt); err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
		},
		down: requireOne,
		up:   requireOne,
	}
}

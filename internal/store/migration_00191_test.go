package store

import (
	"context"
	"database/sql"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// This file checks migration 00191_upkeep_removed.sql, which drops the six upkeep tables unarchived, moves the failure
// items the upkeep pass held back to open or to fixing, and adds the maker columns to failure_items. A store at version
// 189 holds rows in all six upkeep tables: two upkeep epics, one of them holding an item that a second one also holds,
// and two drafting set-asides. It holds eight failure items, one for each of the cases the Up treats apart, and their
// occurrences. It is migrated to version 190, 00190_durable_host_inbox.sql, which touches none of them, and then up to
// 00191, the newest version.

// upkeepRemovedSeeds are the statements that seed the store at version 189. Item 1 is held by one upkeep epic and item 2
// by two, the newer of which is upkeep-epic-new. Items 3 and 4 were set aside by drafting steps, and item 5 by the owner,
// with no upkeep row. Items 6, 7 and 8 are open, fixing and closed, with no upkeep row.
func upkeepRemovedSeeds() []string {
	return []string{
		`INSERT INTO contracts (id, created) VALUES ('contract-one', 1700000300)`,
		`INSERT INTO contract_states (contract, seq, state, version, session, words, at, base, maker, quote, maker_reason,
		delegation, accepted_open)
		VALUES ('contract-one', 1, 'proposed', 1, 'claude-writer', 'Store the contract', 1700000300, '',
		'conversation', '', 'the owner asked for it', 'seq 7', '')`,
		`INSERT INTO contract_states (contract, seq, state, version, session, words, at, base, maker, quote, maker_reason,
		delegation, accepted_open)
		VALUES ('contract-one', 2, 'accepted', 2, '', 'Store the contract', 1700000320, '', 'owner_conversation',
		'store it', '', '', '{"items":[1],"questions":[],"discovery":false}')`,
		`INSERT INTO contract_states (contract, seq, state, version, session, words, at, base, maker, quote, maker_reason,
		delegation, accepted_open)
		VALUES ('contract-one', 3, 'set_aside', 3, '', 'Not now', 1700000340, '', 'owner_serve', '', '', '', '')`,
		`INSERT INTO failure_items (id, repository, package, test, file, sign, kind, description, state, words, created,
		changed) VALUES
		(1, '/work/repo', 'pkg/a', 'TestHeld', 'a.go', 'sign-1', 'assertion', 'held once', 'open', 'held words',
		1700000100, 1700000110),
		(2, '/work/repo', 'pkg/b', 'TestTwice', 'b.go', 'sign-2', 'panic', 'held twice', 'open', 'twice words',
		1700000100, 1700000120),
		(3, '/work/repo', 'pkg/c', 'TestDrafted', 'c.go', 'sign-3', 'build', 'drafted once', 'set_aside',
		'set aside by the drafting pass', 1700000100, 1700000130),
		(4, '/work/repo', 'pkg/d', 'TestDraftedAgain', 'd.go', 'sign-4', 'lint', 'drafted twice', 'set_aside', '',
		1700000100, 1700000140),
		(5, '/work/repo', 'pkg/e', 'TestOwnerSet', 'e.go', 'sign-5', 'hang', 'set aside by the owner', 'set_aside',
		'owner words', 1700000100, 1700000150),
		(6, '/work/repo', 'pkg/f', 'TestOpen', 'f.go', 'sign-6', 'cleanup', 'still open', 'open', 'open words',
		1700000100, 1700000160),
		(7, '/work/repo', 'pkg/g', 'TestFixing', 'g.go', 'sign-7', 'clock', 'being fixed', 'fixing', 'fixing words',
		1700000100, 1700000170),
		(8, '/work/repo', 'pkg/h', 'TestClosed', 'h.go', 'sign-8', 'other', 'closed for good', 'closed',
		'closed words', 1700000100, 1700000180)`,
		`INSERT INTO failure_occurrences (id, item, epic, source, commit_id, ruling, key_lines, description, created) VALUES
		(1, 1, 'epic-a', 'run-1', 'commit-1', 'base', 'key one', 'first report', 1700000105),
		(2, 1, 'upkeep-epic-old', 'run-2', 'commit-2', 'upkeep', 'key two', 'second report', 1700000205),
		(3, 3, '', 'run-3', 'commit-3', 'upkeep', 'key three', 'third report', 1700000135),
		(4, 5, 'epic-b', 'run-4', 'commit-4', 'base', 'key four', 'fourth report', 1700000155),
		(5, 8, 'epic-c', 'run-5', 'commit-5', 'base', 'key five', 'fifth report', 1700000185)`,
		`INSERT INTO upkeep_authorizations (id, repository, words, granted, revoked, revoke_words) VALUES
		(1, '/work/repo', 'first grant', 1700000000, 1700000050, 'revoked words'),
		(2, '/work/repo', 'second grant', 1700000060, 0, '')`,
		`INSERT INTO upkeep_epics (epic, repository, authorization, created, settled, settled_phase) VALUES
		('upkeep-epic-old', '/work/repo', 1, 1700000200, 1700000300, 'closed_shipped'),
		('upkeep-epic-new', '/work/repo', 2, 1700000400, 0, '')`,
		`INSERT INTO upkeep_epic_items (epic, item) VALUES
		('upkeep-epic-old', 1), ('upkeep-epic-old', 2), ('upkeep-epic-new', 2)`,
		`INSERT INTO upkeep_drafts (step, repository, authorization, mark, started, ended, outcome, why) VALUES
		('draft-step-1', '/work/repo', 2, 'mark-1', 1700000150, 1700000160, 'set_aside', ''),
		('draft-step-2', '/work/repo', 2, 'mark-2', 1700000170, 1700000180, 'set_aside', '')`,
		`INSERT INTO upkeep_set_asides (item, reason, step, at) VALUES
		(3, 'the failure is in vendored code', 'draft-step-1', 1700000155),
		(4, 'a reason with "quotes", and a comma', 'draft-step-2', 1700000175)`,
		`INSERT INTO upkeep_notices (repository, kind, epic, items, text, at, told) VALUES
		('/work/repo', 'set_aside', 'upkeep-epic-old', '[3]', 'item 3 was set aside', 1700000190, 0)`,
	}
}

// upkeepRemovedBefore is the store as the seeds left it, read before the migration: each failure item by id, the
// contract states and the occurrences.
type upkeepRemovedBefore struct {
	items          map[int64]map[string]any
	contractStates [][]any
	occurrences    [][]any
}

// upkeepTables returns the six upkeep tables 00191 drops.
func upkeepTables() []string {
	return []string{"upkeep_authorizations", "upkeep_epics", "upkeep_epic_items", "upkeep_drafts", "upkeep_set_asides",
		"upkeep_notices"}
}

// makerColumns returns the failure_items columns 00191 adds, each at the default a row stored before it holds.
func makerColumns() map[string]any {
	return map[string]any{
		"fixing_epic": "", "maker": "", "maker_quote": "", "maker_reason": "", "maker_session": "",
		"maker_design": "", "maker_delegation": int64(0),
	}
}

// itemWith returns the item an item of before should read as after the migration: its row as it was, with the maker
// columns at their defaults, and with changes applied over it.
func itemWith(before map[string]any, changes map[string]any) map[string]any {
	row := make(map[string]any, len(before)+len(makerColumns()))
	for _, layer := range []map[string]any{before, makerColumns(), changes} {
		for column, value := range layer {
			row[column] = value
		}
	}
	return row
}

// itemsByID reads every failure item of db, each as a map of its column names to its values, keyed by id.
func itemsByID(t *testing.T, db *sql.DB) map[int64]map[string]any {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM failure_items`)
	if err != nil {
		t.Fatalf("read failure_items: %v", err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of failure_items: %v", err)
	}
	items := map[int64]map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err = rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan failure_items: %v", err)
		}
		row := make(map[string]any, len(cols))
		for i, col := range cols {
			row[col] = vals[i]
		}
		id, ok := row["id"].(int64)
		if !ok {
			t.Fatalf("failure item id = %v, want an integer", row["id"])
		}
		items[id] = row
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("iterate failure_items: %v", err)
	}
	return items
}

// seedUpkeepRemovedStore returns a store seeded at version 189 (see storeAtVersion) and migrated to version 190, the one
// before 00191, holding the seeds, and what the seeds left. The store is not closed through Store.Close, whose check
// would refuse the migration's own writes.
func seedUpkeepRemovedStore(t *testing.T) (*Store, upkeepRemovedBefore) {
	t.Helper()
	ctx := context.Background()
	s, _ := storeAtVersion(t, 189)
	for _, stmt := range upkeepRemovedSeeds() {
		if _, err := s.fixtureExec(ctx, stmt); err != nil {
			t.Fatalf("seed at version 189: %v\n%s", err, stmt)
		}
	}
	if _, err := migrationProvider(t, s.db.DB).UpTo(ctx, 190); err != nil {
		t.Fatalf("Up to 00190: %v", err)
	}
	return s, upkeepRemovedBefore{
		items:          itemsByID(t, s.db.DB),
		contractStates: rowsOf(t, s.db.DB, "contract_states"),
		occurrences:    rowsOf(t, s.db.DB, "failure_occurrences"),
	}
}

// openUpkeepRemovedStore seeds a store at version 189 and migrates it up to 00191, the newest version. It returns the
// store and what the seeds left.
func openUpkeepRemovedStore(t *testing.T) (*Store, upkeepRemovedBefore) {
	t.Helper()
	s, before := seedUpkeepRemovedStore(t)
	if _, err := migrationProvider(t, s.db.DB).UpByOne(context.Background()); err != nil {
		t.Fatalf("Up of 00191: %v", err)
	}
	return s, before
}

func TestUpkeepRemovedMigration_DropsTables(t *testing.T) {
	t.Parallel()
	s, _ := openUpkeepRemovedStore(t)
	names := tableNames(t, s)
	for _, table := range upkeepTables() {
		if names[table] {
			t.Errorf("table %s after Open = present, want dropped", table)
		}
	}
	var indexes int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name = 'upkeep_authorizations_live'`).Scan(&indexes); err != nil {
		t.Fatalf("count upkeep_authorizations_live: %v", err)
	}
	if indexes != 0 {
		t.Errorf("index upkeep_authorizations_live after Open = present, want dropped")
	}
}

func TestUpkeepRemovedMigration_ContractStatesKeepRows(t *testing.T) {
	t.Parallel()
	s, before := openUpkeepRemovedStore(t)
	if got := rowsOf(t, s.db.DB, "contract_states"); !reflect.DeepEqual(got, before.contractStates) {
		t.Fatalf("contract_states after Open = %v, want as before %v", got, before.contractStates)
	}
	_, err := s.fixtureExec(context.Background(), `INSERT INTO contract_states
		(contract, seq, state, version, session, words, at, maker)
		VALUES ('contract-one', 4, 'proposed', 4, '', 'Store the contract', 1700000400, 'upkeep_authorization')`)
	if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("insert of maker upkeep_authorization: err = %v, want the CHECK constraint refusal", err)
	}
}

func TestUpkeepRemovedMigration_HeldItemFixing(t *testing.T) {
	t.Parallel()
	s, before := openUpkeepRemovedStore(t)
	items := itemsByID(t, s.db.DB)
	// Item 1 is held by one upkeep epic. Item 2 is held by two, and is fixing by the one created last.
	fixing := map[int64]string{1: "upkeep-epic-old", 2: "upkeep-epic-new"}
	for id, epic := range fixing {
		want := itemWith(before.items[id], map[string]any{"state": FailureFixing, "fixing_epic": epic})
		if !reflect.DeepEqual(items[id], want) {
			t.Errorf("failure item %d after Open = %v, want %v", id, items[id], want)
		}
	}
}

func TestUpkeepRemovedMigration_DraftingSetAsideOpen(t *testing.T) {
	t.Parallel()
	s, before := openUpkeepRemovedStore(t)
	items := itemsByID(t, s.db.DB)
	// Items 3 and 4 were set aside by drafting steps, and go back to open with the words the step's reason makes.
	reopened := map[int64]string{
		3: "upkeep drafting step draft-step-1 had set it aside: the failure is in vendored code",
		4: `upkeep drafting step draft-step-2 had set it aside: a reason with "quotes", and a comma`,
	}
	for id, words := range reopened {
		want := itemWith(before.items[id], map[string]any{"state": FailureOpen, "words": words})
		if !reflect.DeepEqual(items[id], want) {
			t.Errorf("failure item %d after Open = %v, want %v", id, items[id], want)
		}
	}
}

func TestUpkeepRemovedMigration_OtherItemsAndOccurrencesUnchanged(t *testing.T) {
	t.Parallel()
	s, before := openUpkeepRemovedStore(t)
	items := itemsByID(t, s.db.DB)
	if len(items) != len(before.items) {
		t.Fatalf("failure items after Open = %d, want %d", len(items), len(before.items))
	}
	// Items 5 to 8 are not an upkeep item at all: the owner's set aside, and the open, fixing and closed items.
	for _, id := range []int64{5, 6, 7, 8} {
		if want := itemWith(before.items[id], nil); !reflect.DeepEqual(items[id], want) {
			t.Errorf("failure item %d after Open = %v, want %v", id, items[id], want)
		}
	}
	if got := rowsOf(t, s.db.DB, "failure_occurrences"); !reflect.DeepEqual(got, before.occurrences) {
		t.Errorf("failure_occurrences after Open = %v, want as before %v", got, before.occurrences)
	}
}

func TestUpkeepRemovedMigration_DownAndUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := seedUpkeepRemovedStore(t)
	// The seeds write rows only, so the schema before the Up is the schema at version 190.
	at190 := schemaLines(t, s.db.DB)
	provider := migrationProvider(t, s.db.DB)
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00191: %v", err)
	}
	atUp := schemaLines(t, s.db.DB)

	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down of 00191: %v", err)
	}
	if got := schemaLines(t, s.db.DB); !slices.Equal(got, at190) {
		t.Fatalf("schema after Down of 00191 differs from version 190:\n%s", lineDiff(got, at190))
	}
	for _, table := range upkeepTables() {
		if got := rowsOf(t, s.db.DB, table); len(got) != 0 {
			t.Errorf("%s after Down = %v, want empty", table, got)
		}
	}

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00191 after its Down: %v", err)
	}
	if got := schemaLines(t, s.db.DB); !slices.Equal(got, atUp) {
		t.Fatalf("schema after Down and Up of 00191 differs:\n%s", lineDiff(got, atUp))
	}
}

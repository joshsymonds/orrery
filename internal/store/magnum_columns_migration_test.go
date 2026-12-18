package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
	"time"

	yaml "go.yaml.in/yaml/v3"
)

const (
	// magnumDay is 2026-11-23 00:00 UTC, the day the contract stage's replay is drawn on. Every time the tests seed is a
	// fixed instant from it, so no clock runs in a test.
	magnumDay = int64(1795392000)
)

// magnumKeyedBody is a stored contract body that holds the six release-step keys removed in 59839a507, in each of
// its release steps' params. Its other values are as a body written today holds them.
const magnumKeyedBody = `{"releaseSteps":[{"step":"push main","target":"main","undo":"reset main","kind":"push-main",` +
	`"params":{"branch":"main","flake":"~/Personal/flake","input":"orrery","url":"github:joshsymonds/orrery/{tag}",` +
	`"units":["orrery.service"],"package":"orrery","nix":["build",".#orrery"]}},` +
	`{"step":"tag","target":"v0.86.171","undo":"delete the tag","kind":"tag","params":{"prefix":"v"}}],` +
	`"releaseThen":"The change is on main.","intent":"Routes a failing task the way gambit did."}`

// magnumPlainBody is a stored contract body that holds none of the removed keys, written with the spaces protojson
// may add. The migration must leave it byte for byte.
const magnumPlainBody = `{"releaseSteps": [{"step": "tag", "target": "v0.86.173", "undo": "delete the tag", ` +
	`"kind": "tag", "params": {"prefix": "v"}}], "releaseThen": "Done."}`

// magnumEpic is an epic the seed stores, with the number, colour index and landing the backfill must give it. landing
// is phaseAt for an epic that shipped (released, done or closed_shipped) and 0 for any other.
type magnumEpic struct {
	id, phase      string
	phaseAt        int64
	number, colour int64
	landing        int64
}

// magnumEpicsSeed returns the epics the seed stores. The contract stage's five parts are the replay's, in the start
// order the wireframe gives them (world.js, W.STAGE); the design of two contracts and the lone epics are invented.
func magnumEpicsSeed() []magnumEpic {
	at := func(hour int64) int64 { return magnumDay + hour*3600 }
	return []magnumEpic{
		{id: "orrery-engine-parity", phase: "released", phaseAt: at(10), number: 1, colour: 0, landing: at(10)},
		{id: "orrery-design-record", phase: "released", phaseAt: at(11), number: 2, colour: 1, landing: at(11)},
		{id: "orrery-stage-tools", phase: "done", phaseAt: at(12), number: 3, colour: 2, landing: at(12)},
		{id: "orrery-stage-web-tree", phase: "closed_shipped", phaseAt: at(13), number: 4, colour: 3, landing: at(13)},
		{id: "orrery-stage-android-tree", phase: "accepted", phaseAt: at(14), number: 5, colour: 4, landing: 0},
		{id: "magnum-contract-first", phase: "closed_abandoned", phaseAt: at(15), number: 1, colour: 0, landing: 0},
		{id: "magnum-contract-second", phase: "released", phaseAt: at(16), number: 2, colour: 1, landing: at(16)},
		{id: "magnum-lone", phase: "done", phaseAt: at(17), number: 1, colour: 0, landing: at(17)},
		{id: "magnum-lone-gaps", phase: "ended_with_gaps", phaseAt: at(18), number: 1, colour: 0, landing: 0},
	}
}

// magnumMember is a contract that joined a design at a start-order position. The contract stage's contracts are
// written in the reverse of their start order, so the numbering cannot follow the insertion order.
type magnumMember struct {
	design, contract string
	position         int64
}

// magnumMembersSeed returns the design memberships the seed stores. orrery-stage-unstarted joined the design but has no
// epic yet; it sits after every epic, so it moves no epic's number.
func magnumMembersSeed() []magnumMember {
	return []magnumMember{
		{design: "orrery-contract-stage", contract: "orrery-stage-unstarted", position: 60},
		{design: "orrery-contract-stage", contract: "orrery-stage-android-tree", position: 50},
		{design: "orrery-contract-stage", contract: "orrery-stage-web-tree", position: 40},
		{design: "orrery-contract-stage", contract: "orrery-stage-tools", position: 30},
		{design: "orrery-contract-stage", contract: "orrery-design-record", position: 20},
		{design: "orrery-contract-stage", contract: "orrery-engine-parity", position: 10},
		{design: "magnum-design-b", contract: "magnum-contract-second", position: 2},
		{design: "magnum-design-b", contract: "magnum-contract-first", position: 1},
	}
}

// seedMagnumRows writes the rows the store tests read and write: the contract stage's replay and an invented design
// with no conversation, with the epics, sessions, questions and evidence captures the new columns belong to, and the
// stored contract bodies that hold the removed release-step keys.
func seedMagnumRows(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", stmt, err)
		}
	}
	for _, e := range magnumEpicsSeed() {
		exec(`INSERT INTO contracts (id, created) VALUES ($1, $2)`, e.id, magnumDay)
	}
	exec(`INSERT INTO contracts (id, created) VALUES ($1, $2)`, "orrery-stage-unstarted", magnumDay)
	exec(`INSERT INTO designs (id, title, conversation, created) VALUES ($1, $2, $3, $4)`,
		"orrery-contract-stage", "The contract stage runs in Orrery", "2519979f", magnumDay)
	exec(`INSERT INTO designs (id, title, conversation, created) VALUES ($1, $2, $3, $4)`,
		"magnum-design-b", "An invented design with no conversation", "", magnumDay)
	exec(`INSERT INTO sessions (id, server, pane) VALUES ($1, $2, $3)`, "2519979f", "orrery", "%3")
	exec(`INSERT INTO sessions (id, server, pane) VALUES ($1, $2, $3)`, "session-plain", "orrery", "%4")
	for _, m := range magnumMembersSeed() {
		exec(`INSERT INTO design_contracts (contract, design, position, added) VALUES ($1, $2, $3, $4)`,
			m.contract, m.design, m.position, magnumDay)
	}
	for _, e := range magnumEpicsSeed() {
		exec(`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, phase_at) VALUES ($1, '/work/synthetic-repo', 'Synthetic epic', '', '', 'serious', '', '', '',
			$2, $3, $4, $5)`, e.id, e.phase, magnumDay, magnumDay, e.phaseAt)
	}
	exec(`INSERT INTO epic_questions (epic, seq, turn, text) VALUES ($1, 1, 1, $2)`,
		"orrery-stage-android-tree", "Which hue does the field use?")
	exec(`INSERT INTO evidence_captures (id, epic, repository, step, role, runner, commit_sha, argv, files,
		limit_seconds, state, created) VALUES ($1, $2, '/work/synthetic-repo', 'gate', 'gate', 'sh', 'abc123', '[]', '[]',
		60, 'ended', $3)`, "capture-engine", "orrery-engine-parity", magnumDay)
	exec(`INSERT INTO evidence_captures (id, epic, repository, step, role, runner, commit_sha, argv, files,
		limit_seconds, state, created) VALUES ($1, '', '/work/synthetic-repo', 'gate', 'gate', 'sh', 'abc123', '[]', '[]',
		60, 'ended', $2)`, "capture-no-epic", magnumDay)
	exec(`INSERT INTO contract_versions (contract, version, repository, title, care, body, decisions, open_decisions,
		words, writer, at, changed_rows, changed_sections) VALUES ($1, 1, '/work/synthetic-repo', 'Synthetic contract',
		'serious', $2, '[]', 0, '', '', $3, '[]', '[]')`, "orrery-engine-parity", magnumKeyedBody, magnumDay)
	exec(`INSERT INTO contract_versions (contract, version, repository, title, care, body, decisions, open_decisions,
		words, writer, at, changed_rows, changed_sections) VALUES ($1, 1, '/work/synthetic-repo', 'Synthetic contract',
		'serious', $2, '[]', 0, '', '', $3, '[]', '[]')`, "orrery-design-record", magnumPlainBody, magnumDay)
	exec(`INSERT INTO contract_working (contract, version, body, decisions, writer, created, updated)
		VALUES ($1, 1, $2, '[]', '', $3, $4)`, "orrery-stage-android-tree", magnumKeyedBody, magnumDay, magnumDay)
	exec(`INSERT INTO contract_drafts (id, design, repository, title, body, decisions, words, writer, created, updated)
		VALUES ($1, $2, '/work/synthetic-repo', 'Synthetic draft', $3, '[]', '', '', $4, $5)`,
		"draft-stage", "orrery-contract-stage", magnumKeyedBody, magnumDay, magnumDay)
	// A draft stored with an empty body holds no release steps; the migration must not fail on it.
	exec(`INSERT INTO contract_drafts (id, design, repository, title, body, decisions, words, writer, created, updated)
		VALUES ($1, $2, '/work/synthetic-repo', 'Empty draft', '', '[]', '', '', $3, $4)`,
		"draft-empty", "orrery-contract-stage", magnumDay, magnumDay)
}

// TestMagnumMigrationsColumns checks that queries.sql names no table Magnum's migrations create, and that sqlc reads
// queries.sql and the queries directory.
func TestMagnumMigrationsColumns(t *testing.T) {
	t.Parallel()

	t.Run("queries.sql names no Magnum table", func(t *testing.T) {
		t.Parallel()
		createTable := regexp.MustCompile(`CREATE TABLE (\w+) \(`)
		var tables []string
		for _, file := range []string{"migrations/00211_magnum_blueprints.sql", "migrations/00212_magnum_field.sql"} {
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			for _, m := range createTable.FindAllStringSubmatch(string(body), -1) {
				tables = append(tables, m[1])
			}
		}
		if len(tables) == 0 {
			t.Fatal("00211 and 00212 create no table: the check would pass on nothing")
		}
		queries, err := os.ReadFile("queries.sql")
		if err != nil {
			t.Fatalf("read queries.sql: %v", err)
		}
		for _, table := range tables {
			named := regexp.MustCompile(`\b` + regexp.QuoteMeta(table) + `\b`)
			if named.Match(queries) {
				t.Errorf("queries.sql names Magnum table %s: Magnum's queries go in internal/store/queries/", table)
			}
		}
	})

	t.Run("sqlc reads queries.sql and the queries directory", func(t *testing.T) {
		t.Parallel()
		raw, err := os.ReadFile("../../sqlc.yaml")
		if err != nil {
			t.Fatalf("read sqlc.yaml: %v", err)
		}
		var config struct {
			SQL []struct {
				Queries []string `yaml:"queries"`
			} `yaml:"sql"`
		}
		if err := yaml.Unmarshal(raw, &config); err != nil {
			t.Fatalf("decode sqlc.yaml: %v", err)
		}
		if len(config.SQL) != 1 {
			t.Fatalf("sqlc.yaml has %d sql blocks, want 1", len(config.SQL))
		}
		want := []string{"internal/store/queries.sql", "internal/store/queries/"}
		if got := config.SQL[0].Queries; !reflect.DeepEqual(got, want) {
			t.Errorf("sqlc queries = %v, want %v", got, want)
		}
	})
}

// TestMagnumMigrationsBackfill checks the store's writes to an epic's Magnum columns: its number and colour index are
// stored as written, an unknown epic is ErrNoEpic, and its landing is set once, a second write being refused.
func TestMagnumMigrationsBackfill(t *testing.T) {
	t.Parallel()

	t.Run("the landing write refuses to move a set landing", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumEpic(t, "magnum-contract-first")
		// An unshipped epic takes its first landing, which then stands.
		first := magnumDay + 3600*20
		if err := s.SetEpicLanding(ctx, "magnum-contract-first", timeUnix(first)); err != nil {
			t.Fatalf("SetEpicLanding of an unset landing: %v", err)
		}
		if got := mustEpicMagnum(ctx, t, s, "magnum-contract-first").Landing.Unix(); got != first {
			t.Errorf("landing after the first write = %d, want %d", got, first)
		}
		// A second write to the same epic is refused and moves nothing.
		second := magnumDay + 3600*21
		err := s.SetEpicLanding(ctx, "magnum-contract-first", timeUnix(second))
		if !errors.Is(err, ErrLandingSet) {
			t.Errorf("SetEpicLanding of a set landing = %v, want an error matching ErrLandingSet", err)
		}
		if got := mustEpicMagnum(ctx, t, s, "magnum-contract-first").Landing.Unix(); got != first {
			t.Errorf("landing after the refused write = %d, want the first %d", got, first)
		}
	})

	t.Run("number and colour writes store their values; an unknown epic is ErrNoEpic", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s := openMagnumEpic(t, "magnum-lone-gaps")
		if err := s.SetEpicNumber(ctx, "magnum-lone-gaps", 7); err != nil {
			t.Fatalf("SetEpicNumber: %v", err)
		}
		if err := s.SetEpicColourIndex(ctx, "magnum-lone-gaps", 3); err != nil {
			t.Fatalf("SetEpicColourIndex: %v", err)
		}
		got := mustEpicMagnum(ctx, t, s, "magnum-lone-gaps")
		if got.Number != 7 || got.ColourIndex != 3 {
			t.Errorf("number and colour after the writes = %d and %d, want 7 and 3", got.Number, got.ColourIndex)
		}
		if err := s.SetEpicNumber(ctx, "no-such-epic", 1); !errors.Is(err, ErrNoEpic) {
			t.Errorf("SetEpicNumber of an unknown epic = %v, want ErrNoEpic", err)
		}
		if _, err := s.EpicMagnumOf(ctx, "no-such-epic"); !errors.Is(err, ErrNoEpic) {
			t.Errorf("EpicMagnumOf of an unknown epic = %v, want ErrNoEpic", err)
		}
	})
}

// openMagnumEpic returns a store opened on a migrated copy, holding the one accepted epic id, made at magnumDay. The
// store is closed when the test ends, and the epic is created through the store.
func openMagnumEpic(t *testing.T, id string) *Store {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	created := timeUnix(magnumDay)
	if err := s.CreateEpic(ctx, ChangeRow{
		ID: id, Repository: "/work/synthetic-repo", Title: "Synthetic epic", Phase: "accepted", Created: created,
		Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
	return s
}

// mustEpicMagnum returns the number, colour index and landing of epic, failing the test when it cannot read them.
func mustEpicMagnum(ctx context.Context, t *testing.T, s *Store, epic string) EpicMagnum {
	t.Helper()
	got, err := s.EpicMagnumOf(ctx, epic)
	if err != nil {
		t.Fatalf("EpicMagnumOf %s: %v", epic, err)
	}
	return got
}

// timeUnix returns the time of the unix second sec, in UTC.
func timeUnix(sec int64) time.Time {
	return time.Unix(sec, 0).UTC()
}

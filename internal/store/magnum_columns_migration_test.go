package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	yaml "go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	// magnumBefore is the version the seeded rows are written at: the last migration before 00209_magnum_columns.sql.
	magnumBefore = int64(207)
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

// magnumDefaults are the values each new column reads on a row stored before the migration. The epics' number,
// colour_index and landing are backfilled, so they are not listed here.
func magnumDefaults() map[string]map[string]any {
	return map[string]map[string]any{
		"designs": {"description": "", "sigil": "", "area_name": "", "place": ""},
		"epics":   {"short_title": "", "description": "", "sigil": ""},
		"sessions": {
			"code": "", "colour": "", "symbol": "", "place": "", "description": "", "title_by_owner": false,
		},
		"epic_questions":    {"difference": "", "need_key": "", "reversibility": "[]"},
		"evidence_captures": {"design": "", "sheet": "", "kind": ""},
	}
}

// magnumAddedColumns are the columns migration 00209 adds to each table, in the order it adds them.
func magnumAddedColumns() map[string][]string {
	return map[string][]string{
		"designs":           {"description", "sigil", "area_name", "place"},
		"epics":             {"number", "colour_index", "short_title", "description", "sigil", "landing"},
		"sessions":          {"code", "colour", "symbol", "place", "description", "title_by_owner"},
		"epic_questions":    {"difference", "need_key", "reversibility"},
		"evidence_captures": {"design", "sheet", "kind"},
	}
}

// magnumTables are the tables migration 00209 adds columns to, in the order of magnumAddedColumns.
func magnumTables() []string {
	return []string{"designs", "epics", "sessions", "epic_questions", "evidence_captures"}
}

// seedMagnumRows writes the rows the tests migrate, at version 207: the contract stage's replay and an invented design
// with no conversation, with the epics, sessions, questions and evidence captures the migration touches, and the stored
// contract bodies that hold the removed release-step keys.
func seedMagnumRows(ctx context.Context, t *testing.T, s *Store) {
	t.Helper()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", stmt, err)
		}
	}
	for _, e := range magnumEpicsSeed() {
		exec(`INSERT INTO contracts (id, created) VALUES (?, ?)`, e.id, magnumDay)
	}
	exec(`INSERT INTO contracts (id, created) VALUES (?, ?)`, "orrery-stage-unstarted", magnumDay)
	exec(`INSERT INTO designs (id, title, conversation, created) VALUES (?, ?, ?, ?)`,
		"orrery-contract-stage", "The contract stage runs in Orrery", "2519979f", magnumDay)
	exec(`INSERT INTO designs (id, title, conversation, created) VALUES (?, ?, ?, ?)`,
		"magnum-design-b", "An invented design with no conversation", "", magnumDay)
	exec(`INSERT INTO sessions (id, server, pane) VALUES (?, ?, ?)`, "2519979f", "orrery", "%3")
	exec(`INSERT INTO sessions (id, server, pane) VALUES (?, ?, ?)`, "session-plain", "orrery", "%4")
	for _, m := range magnumMembersSeed() {
		exec(`INSERT INTO design_contracts (contract, design, position, added) VALUES (?, ?, ?, ?)`,
			m.contract, m.design, m.position, magnumDay)
	}
	for _, e := range magnumEpicsSeed() {
		exec(`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, phase_at) VALUES (?, '/work/synthetic-repo', 'Synthetic epic', '', '', 'serious', '', '', '',
			?, ?, ?, ?)`, e.id, e.phase, magnumDay, magnumDay, e.phaseAt)
	}
	exec(`INSERT INTO epic_questions (epic, seq, turn, text) VALUES (?, 1, 1, ?)`,
		"orrery-stage-android-tree", "Which hue does the field use?")
	exec(`INSERT INTO evidence_captures (id, epic, repository, step, role, runner, commit_sha, argv, files,
		limit_seconds, state, created) VALUES (?, ?, '/work/synthetic-repo', 'gate', 'gate', 'sh', 'abc123', '[]', '[]',
		60, 'ended', ?)`, "capture-engine", "orrery-engine-parity", magnumDay)
	exec(`INSERT INTO evidence_captures (id, epic, repository, step, role, runner, commit_sha, argv, files,
		limit_seconds, state, created) VALUES (?, '', '/work/synthetic-repo', 'gate', 'gate', 'sh', 'abc123', '[]', '[]',
		60, 'ended', ?)`, "capture-no-epic", magnumDay)
	exec(`INSERT INTO contract_versions (contract, version, repository, title, care, body, decisions, open_decisions,
		words, writer, at, changed_rows, changed_sections) VALUES (?, 1, '/work/synthetic-repo', 'Synthetic contract',
		'serious', ?, '[]', 0, '', '', ?, '[]', '[]')`, "orrery-engine-parity", magnumKeyedBody, magnumDay)
	exec(`INSERT INTO contract_versions (contract, version, repository, title, care, body, decisions, open_decisions,
		words, writer, at, changed_rows, changed_sections) VALUES (?, 1, '/work/synthetic-repo', 'Synthetic contract',
		'serious', ?, '[]', 0, '', '', ?, '[]', '[]')`, "orrery-design-record", magnumPlainBody, magnumDay)
	exec(`INSERT INTO contract_working (contract, version, body, decisions, writer, created, updated)
		VALUES (?, 1, ?, '[]', '', ?, ?)`, "orrery-stage-android-tree", magnumKeyedBody, magnumDay, magnumDay)
	exec(`INSERT INTO contract_drafts (id, design, repository, title, body, decisions, words, writer, created, updated)
		VALUES (?, ?, '/work/synthetic-repo', 'Synthetic draft', ?, '[]', '', '', ?, ?)`,
		"draft-stage", "orrery-contract-stage", magnumKeyedBody, magnumDay, magnumDay)
	// A draft stored with an empty body holds no release steps; the migration must not fail on it.
	exec(`INSERT INTO contract_drafts (id, design, repository, title, body, decisions, words, writer, created, updated)
		VALUES (?, ?, '/work/synthetic-repo', 'Empty draft', '', '[]', '', '', ?, ?)`,
		"draft-empty", "orrery-contract-stage", magnumDay, magnumDay)
}

// openMagnumAt207 returns a store at version 207 holding the seeded rows, and the provider that moves it.
func openMagnumAt207(ctx context.Context, t *testing.T) (*Store, *goose.Provider) {
	t.Helper()
	s, provider := storeAtVersion(t, magnumBefore)
	seedMagnumRows(ctx, t, s)
	return s, provider
}

// magnumUp steps provider up by the one migration 00209 is.
func magnumUp(ctx context.Context, t *testing.T, provider *goose.Provider) {
	t.Helper()
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00209: %v", err)
	}
}

// magnumRowMaps returns each row of table, in rowid order, keyed by column name. A text value reads as a string.
func magnumRowMaps(t *testing.T, s *Store, table string) []map[string]any {
	t.Helper()
	names := columnsOf(t, s, table)
	rows := rowsOf(t, s.db.DB, table)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(row) != len(names) {
			t.Fatalf("%s row has %d values for %d columns", table, len(row), len(names))
		}
		m := make(map[string]any, len(names))
		for i, name := range names {
			v := row[i]
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			m[name] = v
		}
		out = append(out, m)
	}
	return out
}

// magnumRowsByID returns the rows of table keyed by their id.
func magnumRowsByID(t *testing.T, s *Store, table string) map[string]map[string]any {
	t.Helper()
	byID := map[string]map[string]any{}
	for _, row := range magnumRowMaps(t, s, table) {
		id, ok := row["id"].(string)
		if !ok {
			t.Fatalf("%s row has no text id: %v", table, row["id"])
		}
		byID[id] = row
	}
	return byID
}

// magnumStoredBody returns the body that query selects, which takes args.
func magnumStoredBody(ctx context.Context, t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	var body string
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&body); err != nil {
		t.Fatalf("read body with %s: %v", query, err)
	}
	return body
}

// magnumWithoutRemovedKeys decodes body as JSON and drops the six removed release-step keys from each release step's
// params, so a stripped body can be compared with its original by its values.
func magnumWithoutRemovedKeys(t *testing.T, body string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("decode body as JSON: %v", err)
	}
	steps, _ := doc["releaseSteps"].([]any)
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("release step %v is not an object", raw)
		}
		params, ok := step["params"].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{"flake", "input", "url", "units", "package", "nix"} {
			delete(params, key)
		}
	}
	return doc
}

// TestMagnumMigrationsColumns checks 00209_magnum_columns.sql's columns: that queries.sql names no table Magnum's
// migrations create, and that Up adds each column to its table, keeps every existing row and gives each new column its
// default, and that Down removes the columns and restores the version 207 schema and every row.
func TestMagnumMigrationsColumns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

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

	t.Run("Up adds each new column to its table", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		before := map[string]map[string]bool{}
		for _, table := range magnumTables() {
			before[table] = map[string]bool{}
			for _, name := range columnsOf(t, s, table) {
				before[table][name] = true
			}
		}
		magnumUp(ctx, t, provider)
		for _, table := range magnumTables() {
			have := map[string]bool{}
			for _, name := range columnsOf(t, s, table) {
				have[name] = true
			}
			for _, name := range magnumAddedColumns()[table] {
				if before[table][name] {
					t.Errorf("column %s.%s before Up: present, want absent", table, name)
				}
				if !have[name] {
					t.Errorf("column %s.%s after Up: absent, want present", table, name)
				}
			}
		}
	})

	t.Run("Up keeps each existing row and gives the new columns their defaults", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		before := map[string][]map[string]any{}
		for _, table := range magnumTables() {
			before[table] = magnumRowMaps(t, s, table)
		}
		magnumUp(ctx, t, provider)
		for _, table := range magnumTables() {
			after := magnumRowMaps(t, s, table)
			if len(after) != len(before[table]) {
				t.Fatalf("%s after Up holds %d rows, want %d", table, len(after), len(before[table]))
			}
			for i, row := range before[table] {
				for name, want := range row {
					if got := after[i][name]; !reflect.DeepEqual(got, want) {
						t.Errorf("%s row %d column %s after Up = %v, want %v", table, i, name, got, want)
					}
				}
				for name, want := range magnumDefaults()[table] {
					if got := after[i][name]; !reflect.DeepEqual(got, want) {
						t.Errorf("%s row %d column %s after Up = %v, want its default %v", table, i, name, got, want)
					}
				}
			}
		}
	})

	t.Run("Down removes each new column", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		before := map[string][]string{}
		for _, table := range magnumTables() {
			before[table] = columnsOf(t, s, table)
		}
		magnumUp(ctx, t, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00209: %v", err)
		}
		for _, table := range magnumTables() {
			if got := columnsOf(t, s, table); !reflect.DeepEqual(got, before[table]) {
				t.Errorf("columns of %s after Down = %v, want %v", table, got, before[table])
			}
		}
	})

	t.Run("Down restores the version 207 schema", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		const schemaQuery = "SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master ORDER BY rowid"
		schemaBefore := rowsOfQuery(t, s.db.DB, schemaQuery)
		magnumUp(ctx, t, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00209: %v", err)
		}
		if got := rowsOfQuery(t, s.db.DB, schemaQuery); !reflect.DeepEqual(got, schemaBefore) {
			t.Errorf("sqlite_master after Down = %v, want the version 207 schema %v", got, schemaBefore)
		}
	})

	t.Run("Down keeps each existing row", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		before := map[string][]map[string]any{}
		for _, table := range magnumTables() {
			before[table] = magnumRowMaps(t, s, table)
		}
		magnumUp(ctx, t, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00209: %v", err)
		}
		for _, table := range magnumTables() {
			if got := magnumRowMaps(t, s, table); !reflect.DeepEqual(got, before[table]) {
				t.Errorf("%s after Down = %v, want %v", table, got, before[table])
			}
		}
	})
}

// TestMagnumMigrationsBackfill checks what 00209_magnum_columns.sql gives each existing epic and each stored
// contract body: the number in start order within each design and 1 for a lone epic, a colour index on each epic,
// the landing of each
// shipped epic at its end time and none on an unshipped one, every other existing row unchanged, and the six removed
// release-step keys stripped from every stored contract body, which then decodes strictly. It also checks that the
// landing write refuses to move a set landing.
func TestMagnumMigrationsBackfill(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("each epic is numbered in start order within its design, and 1 for a lone epic", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		magnumUp(ctx, t, provider)
		epics := magnumRowsByID(t, s, "epics")
		for _, e := range magnumEpicsSeed() {
			if got := epics[e.id]["number"]; got != e.number {
				t.Errorf("number of epic %s = %v, want %d", e.id, got, e.number)
			}
		}
	})

	t.Run("each epic has its colour index", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		magnumUp(ctx, t, provider)
		epics := magnumRowsByID(t, s, "epics")
		for _, e := range magnumEpicsSeed() {
			if got := epics[e.id]["colour_index"]; got != e.colour {
				t.Errorf("colour_index of epic %s = %v, want %d", e.id, got, e.colour)
			}
		}
	})

	t.Run("a shipped epic lands at its end time and an unshipped epic has no landing", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		magnumUp(ctx, t, provider)
		epics := magnumRowsByID(t, s, "epics")
		for _, e := range magnumEpicsSeed() {
			row := epics[e.id]
			if got := row["phase_at"]; got != e.phaseAt {
				t.Errorf("phase_at of epic %s = %v, want %d", e.id, got, e.phaseAt)
			}
			if got := row["landing"]; got != e.landing {
				t.Errorf("landing of epic %s (phase %s) = %v, want %d", e.id, e.phase, got, e.landing)
			}
		}
	})

	t.Run("every existing row is unchanged apart from the backfill", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		before := map[string][]map[string]any{}
		for _, table := range magnumTables() {
			before[table] = magnumRowMaps(t, s, table)
		}
		magnumUp(ctx, t, provider)
		for _, table := range magnumTables() {
			after := magnumRowMaps(t, s, table)
			if len(after) != len(before[table]) {
				t.Fatalf("%s after Up holds %d rows, want %d", table, len(after), len(before[table]))
			}
			for i, row := range before[table] {
				for name, want := range row {
					if got := after[i][name]; !reflect.DeepEqual(got, want) {
						t.Errorf("%s row %d column %s after Up = %v, want %v", table, i, name, got, want)
					}
				}
			}
		}
	})

	t.Run("the landing write refuses to move a set landing", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		magnumUp(ctx, t, provider)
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
		// A shipped epic's landing from the backfill is refused the same way.
		err = s.SetEpicLanding(ctx, "orrery-engine-parity", timeUnix(second))
		if !errors.Is(err, ErrLandingSet) {
			t.Errorf("SetEpicLanding of a backfilled landing = %v, want an error matching ErrLandingSet", err)
		}
		if got := mustEpicMagnum(ctx, t, s, "orrery-engine-parity").Landing.Unix(); got != magnumDay+3600*10 {
			t.Errorf("backfilled landing after the refused write = %d, want %d", got, magnumDay+3600*10)
		}
	})

	t.Run("number and colour writes store their values; an unknown epic is ErrNoEpic", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		magnumUp(ctx, t, provider)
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

	// The stored contract bodies. A body with the removed keys does not decode strictly before the migration and does
	// after it, and differs from its original only by those keys. A body without them is byte-identical.
	bodies := []struct {
		name, query string
		args        []any
	}{
		{
			"contract version",
			`SELECT body FROM contract_versions WHERE contract = ? AND version = 1`,
			[]any{"orrery-engine-parity"},
		},
		{"working copy", `SELECT body FROM contract_working WHERE contract = ?`, []any{"orrery-stage-android-tree"}},
		{"draft", `SELECT body FROM contract_drafts WHERE id = ?`, []any{"draft-stage"}},
	}
	for _, body := range bodies {
		t.Run("a stored "+body.name+" drops the six release-step keys and decodes strictly", func(t *testing.T) {
			t.Parallel()
			s, provider := openMagnumAt207(ctx, t)
			before := magnumStoredBody(ctx, t, s, body.query, body.args...)
			if before != magnumKeyedBody {
				t.Fatalf("seeded body = %q, want the keyed body", before)
			}
			if err := protojson.Unmarshal([]byte(before), &enginev1.EpicContract{}); err == nil {
				t.Fatalf("the keyed body decodes strictly before the migration, want it refused")
			}
			magnumUp(ctx, t, provider)
			after := magnumStoredBody(ctx, t, s, body.query, body.args...)
			if err := protojson.Unmarshal([]byte(after), &enginev1.EpicContract{}); err != nil {
				t.Fatalf("stripped body does not decode strictly: %v", err)
			}
			got, want := magnumWithoutRemovedKeys(t, after), magnumWithoutRemovedKeys(t, before)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("stripped body = %v, want the original without the removed keys %v", got, want)
			}
		})
	}

	t.Run("a stored contract body without the removed keys is byte-identical", func(t *testing.T) {
		t.Parallel()
		s, provider := openMagnumAt207(ctx, t)
		const query = `SELECT body FROM contract_versions WHERE contract = ? AND version = 1`
		before := magnumStoredBody(ctx, t, s, query, "orrery-design-record")
		if before != magnumPlainBody {
			t.Fatalf("seeded body = %q, want the plain body", before)
		}
		magnumUp(ctx, t, provider)
		if after := magnumStoredBody(ctx, t, s, query, "orrery-design-record"); after != before {
			t.Errorf("body without the removed keys after Up = %q, want byte-identical %q", after, before)
		}
		// An empty body holds no release steps, so it is left empty.
		const emptyDraft = `SELECT body FROM contract_drafts WHERE id = ?`
		if after := magnumStoredBody(ctx, t, s, emptyDraft, "draft-empty"); after != "" {
			t.Errorf("empty draft body after Up = %q, want it left empty", after)
		}
	})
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

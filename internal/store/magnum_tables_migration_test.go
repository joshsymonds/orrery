package store

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// magnumTableGroup names the tables the Magnum migrations add, grouped by the subtest that checks them: the blueprint tables,
// the landing sentence and verdict findings tables of 00211_magnum_blueprints.sql, and the field tables, the piece words
// table and the reorganize tables of 00212_magnum_field.sql.
type magnumTableGroup struct {
	name   string
	tables []string
}

// magnumAdded returns the tables the two Magnum migrations add, by the subtest that checks each group.
func magnumAdded() []magnumTableGroup {
	return []magnumTableGroup{
		{"blueprint tables", []string{
			"blueprint_sheets", "blueprint_capture_lists", "blueprint_revisions", "blueprint_judge_notes",
			"blueprint_regions", "blueprint_region_epics", "blueprint_pins", "blueprint_captures", "blueprint_diffs",
			"blueprint_diff_changes", "blueprint_diff_change_epics", "blueprint_restyled", "blueprint_verdicts",
			"blueprint_strays",
		}},
		{"landing sentence table", []string{"blueprint_landing_sentences"}},
		{"verdict findings table", []string{"blueprint_verdict_findings"}},
		{"field tables", []string{"field_places", "field_clusters", "field_events", "field_looked"}},
		{"piece words table", []string{"field_piece_words"}},
		{"reorganize tables", []string{"field_reorganize", "field_reorganize_moves"}},
	}
}

// magnumSchemaQuery reads every schema object in sqlite_master in the order SQLite keeps them.
const magnumSchemaQuery = "SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master ORDER BY rowid"

// upMagnum steps provider Up through 00211 and 00212, and fails unless each step takes the version it should.
func upMagnum(t *testing.T, provider *goose.Provider) {
	t.Helper()
	for _, version := range []int64{211, 212} {
		result, err := provider.UpByOne(t.Context())
		if err != nil {
			t.Fatalf("Up of %d: %v", version, err)
		}
		if result.Source.Version != version {
			t.Fatalf("Up took version %d, want %d", result.Source.Version, version)
		}
	}
}

// downMagnum steps provider Down through 00212 and 00211, back to version 210, and fails unless each step takes the
// version it should.
func downMagnum(t *testing.T, provider *goose.Provider) {
	t.Helper()
	for _, version := range []int64{212, 211} {
		result, err := provider.Down(t.Context())
		if err != nil {
			t.Fatalf("Down of %d: %v", version, err)
		}
		if result.Source.Version != version {
			t.Fatalf("Down took version %d, want %d", result.Source.Version, version)
		}
	}
}

// userTableRows returns the rows of every table of s other than goose's record and SQLite's own tables, by table name.
// Some tables are WITHOUT ROWID, so the rows are read in each table's own scan order, which holds between two reads of
// the same tables.
func userTableRows(t *testing.T, s *Store) map[string][][]any {
	t.Helper()
	rows := map[string][][]any{}
	for name := range tableNames(t, s) {
		if name == "goose_db_version" || strings.HasPrefix(name, "sqlite_") {
			continue
		}
		rows[name] = rowsOfQuery(t, s.db.DB, `SELECT * FROM "`+name+`"`)
	}
	return rows
}

// seedMagnumStore writes the row a store at version 210 holds for the migrations to leave alone: the design the wireframe
// draws as hosts-push, on its real conversation, and its host.
func seedMagnumStore(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO designs (id, title, conversation, created, host)
		VALUES ('hosts-push', 'Hosts push their sessions and status to Orrery', 'd8cfd49a', 1796083200, 'vermissian')`); err != nil {
		t.Fatalf("seed design hosts-push: %v", err)
	}
}

// magnumRecordStatements are the blueprint rows the wireframe's hosts-push design and round 9's stray give, written into
// the tables 00211_magnum_blueprints.sql creates. The design, sheet, region, pin, epic and part ids and the wording the
// drawing gives are the wireframe's (sheets.js and world.js). The hashes, commits, times, capture ids and capture refs,
// the drafter's and the judge's own sentences, and the stray's planner reason are invented, as the drawing marks its own
// figures.
func magnumRecordStatements() []string {
	return []string{
		`INSERT INTO blueprint_sheets (design, id, kind, family, name, side_effect, captured, capture_artifact_kind)
			VALUES ('hosts-push', 'calls', 'seq', 1, 'Who calls whom, to run work on a host', 0, 1, 'call-sequence'),
			('hosts-push', 'quiet', 'fault', 3, 'A host goes quiet, then comes back', 0, 1, 'scenario')`,
		`INSERT INTO blueprint_capture_lists (design, sheet, list, position, value)
			VALUES ('hosts-push', 'calls', 'harness_paths', 0, 'cmd/orreryd'),
			('hosts-push', 'calls', 'argv', 0, 'go'), ('hosts-push', 'calls', 'argv', 1, 'test')`,
		`INSERT INTO blueprint_revisions (design, sheet, number, sentence, artifact_hash, first_picture_hash,
			final_picture_hash, what_changed, self_check)
			VALUES ('hosts-push', 'calls', 1, 'The controller calls a host to run work on it', 'artifact-calls-1',
			'first-calls-1', 'final-calls-1', '', 'as first drawn'),
			('hosts-push', 'calls', 2, 'A host reports, and takes its own work', 'artifact-calls-2', 'first-calls-2',
			'final-calls-2', 'The arrow from the controller to a host is gone.', 'every arrow runs from a host')`,
		`INSERT INTO blueprint_judge_notes (design, sheet, number, position, what, text)
			VALUES ('hosts-push', 'calls', 2, 0, 'readability', 'The arrows from a pane and from the engine look alike.')`,
		`INSERT INTO blueprint_regions (design, sheet, region, place_x, place_y, place_width, place_height, text,
			disposition, wont_build_why, how_checked, unchecked)
			VALUES ('hosts-push', 'calls', 'node', 470, 60, 180, 40, '', 1, '', '', 0),
			('hosts-push', 'calls', 'pings', 600, 60, 160, 40, '', 2, '', '', 0),
			('hosts-push', 'quiet', 'quiet.badge', NULL, NULL, NULL, NULL, 'Unheard for 60 s is quiet', 3, '', '', 0)`,
		`INSERT INTO blueprint_region_epics (design, sheet, region, position, epic)
			VALUES ('hosts-push', 'calls', 'node', 0, 'host-engine-work'),
			('hosts-push', 'quiet', 'quiet.badge', 0, 'host-engine-work')`,
		`INSERT INTO blueprint_pins (design, number, sheet, region, words, requirement, epic, moved_at_revision)
			VALUES ('hosts-push', 1, 'calls', 'node', 'Nothing on the controller calls a host', 'R3', 'host-engine-work', 0),
			('hosts-push', 2, 'calls', 'node', 'A host that accepts no connection runs a step end to end', 'R1',
			'host-engine-work', 2),
			('hosts-push', 4, 'quiet', 'quiet.badge', 'Unheard for 60 s is quiet', 'R2', 'host-engine-work', 0)`,
		`INSERT INTO blueprint_captures (design, id, kind, epic, ordinal, commit_sha, time)
			VALUES ('hosts-push', 'cap-1', 1, '', 1, 'commit-1', 1796083200),
			('hosts-push', 'cap-2', 3, 'host-restart-interrupts', 2, 'commit-2', 1796169600),
			('hosts-push', 'cap-3', 2, 'host-protocol', 3, 'commit-3', 1796256000)`,
		`INSERT INTO blueprint_diffs (design, capture, sheet) VALUES ('hosts-push', 'cap-2', 'calls')`,
		`INSERT INTO blueprint_diff_changes (design, capture, sheet, region, merged)
			VALUES ('hosts-push', 'cap-2', 'calls', 'node', 1)`,
		`INSERT INTO blueprint_diff_change_epics (design, capture, sheet, region, position, epic)
			VALUES ('hosts-push', 'cap-2', 'calls', 'node', 0, 'host-engine-work')`,
		`INSERT INTO blueprint_restyled (design, capture, sheet, region, base_picture_hash, tip_picture_hash)
			VALUES ('hosts-push', 'cap-2', 'calls', 'node', 'base-node-1', 'tip-node-2')`,
		// The outcome numbers are 1 holds, 2 fails and 3 undetermined: the wireframe's 'holds' and 'unsure'.
		`INSERT INTO blueprint_verdicts (design, pin, capture, outcome)
			VALUES ('hosts-push', 1, 'cap-3', 1), ('hosts-push', 2, 'cap-2', 3), ('hosts-push', 2, 'cap-3', 1),
			('hosts-push', 4, 'cap-3', 1)`,
		`INSERT INTO blueprint_verdict_findings (design, pin, capture, position, claim, observed, material)
			VALUES ('hosts-push', 1, 'cap-3', 0, 'The controller calls no host',
			'A scan of every package finds no call from the controller to a host', 1)`,
		`INSERT INTO blueprint_strays (design, position, what, epic, raised_to_owner, planner_reason)
			VALUES ('accounts-round9', 0, 'The inbox’s empty state lost its “Start one” button',
			'accounts-round9-web-head', 0, 'invented: the drawing gives no reason')`,
		`INSERT INTO blueprint_landing_sentences (design, epic, sheet, will, did)
			VALUES ('hosts-push', 'host-restart-interrupts', 'calls', 'will make a restarted host interrupt its steps',
			'made a restarted host interrupt its steps, not fail them'),
			('hosts-push', 'host-protocol', 'calls', 'will have hosts report, and take their own work',
			'had hosts report, and take their own work')`,
	}
}

// magnumRecordCounts is how many rows each table holds once magnumRecordStatements and the field rows are written.
func magnumRecordCounts() map[string]int64 {
	return map[string]int64{
		"blueprint_sheets": 2, "blueprint_capture_lists": 3, "blueprint_revisions": 2, "blueprint_judge_notes": 1,
		"blueprint_regions": 3, "blueprint_region_epics": 2, "blueprint_pins": 3, "blueprint_captures": 3,
		"blueprint_diffs": 1, "blueprint_diff_changes": 1, "blueprint_diff_change_epics": 1, "blueprint_restyled": 1,
		"blueprint_verdicts": 4, "blueprint_verdict_findings": 1, "blueprint_strays": 1,
		"blueprint_landing_sentences": 2, "field_places": 3, "field_clusters": 1, "field_events": 2, "field_looked": 1,
		"field_piece_words": 1, "field_reorganize": 1, "field_reorganize_moves": 1,
	}
}

// seedMagnumRecord writes the wireframe's hosts-push record, and the field of the project directory ~/Personal/orrery
// (the directory the wireframe's account pins name), after Up. The places are the desk's at() cells of its pieces, and
// the reorganize suggestion is Host fleet. Its two events are appended through the sequence each append returns, and it
// returns those sequences.
func seedMagnumRecord(t *testing.T, s *Store) (batchSeq, landedSeq int64) {
	t.Helper()
	ctx := t.Context()
	for _, stmt := range magnumRecordStatements() {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("write the record: %v\n%s", err, stmt)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO field_places (dir, piece, cell_col, cell_row)
			VALUES ('~/Personal/orrery', 'd8cfd49a', 15, -12), ('~/Personal/orrery', 'af02aac3', 13, 8),
			('~/Personal/orrery', '00e75975', 12, -2)`,
		`INSERT INTO field_clusters (dir, id, name, hue, named_by, anchor)
			VALUES ('~/Personal/orrery', 'host-fleet', 'Host fleet', '#6f9fd8', '', 'd8cfd49a')`,
		`INSERT INTO field_piece_words (dir, piece, title, description, real_name, title_by)
			VALUES ('~/Personal/orrery', 'd8cfd49a', 'Android bugs and the host fleet',
			'A conversation that began by diagnosing Android bugs and now steers the work on how hosts report to Orrery.',
			'Android Bug Diagnosis Session', '')`,
		`INSERT INTO field_reorganize (dir, suggestion, position, name, reason, hue, accepted)
			VALUES ('~/Personal/orrery', 'fleet', 1, 'Host fleet',
			'The event protocol is host-side work, like hosts pushing their state and host capacity.', '#6f9fd8', NULL)`,
		`INSERT INTO field_reorganize_moves (dir, suggestion, piece, cell_col, cell_row)
			VALUES ('~/Personal/orrery', 'fleet', 'af02aac3', 19, -2)`,
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("write the field: %v\n%s", err, stmt)
		}
	}
	batch := &orreryv1.FieldEvent{Time: 1796256000, Payload: &orreryv1.FieldEvent_BatchPassed{
		BatchPassed: &orreryv1.BatchPassed{Epic: "host-protocol", Batch: 1}}}
	landed := &orreryv1.FieldEvent{Time: 1796256060, Payload: &orreryv1.FieldEvent_Landed{
		Landed: &orreryv1.Landed{Epic: "host-protocol", Tag: "v0.86.262", Commit: "commit-3"}}}
	batchSeq = appendMagnumEvent(t, s, "batch_passed", batch)
	landedSeq = appendMagnumEvent(t, s, "landed", landed)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO field_looked (dir, login, seq, at)
		VALUES ('~/Personal/orrery', 'owner', ?, 1796256120)`, landedSeq); err != nil {
		t.Fatalf("write field_looked: %v", err)
	}
	return batchSeq, landedSeq
}

// appendMagnumEvent appends event to the field of ~/Personal/orrery with its kind, and returns the sequence the append
// returns.
func appendMagnumEvent(t *testing.T, s *Store, kind string, event *orreryv1.FieldEvent) int64 {
	t.Helper()
	payload, err := proto.Marshal(event)
	if err != nil {
		t.Fatalf("marshal %s event: %v", kind, err)
	}
	var seq int64
	if err := s.db.QueryRowContext(t.Context(), `INSERT INTO field_events (dir, time, kind, event)
		VALUES ('~/Personal/orrery', ?, ?, ?) RETURNING seq`, event.GetTime(), kind, payload).Scan(&seq); err != nil {
		t.Fatalf("append %s event: %v", kind, err)
	}
	return seq
}

// TestMagnumMigrationsTables checks 00211_magnum_blueprints.sql and 00212_magnum_field.sql, which add the blueprint and
// field tables of Magnum. Each subtest opens its own store at version 210, so the subtests run in parallel, and steps the
// migrations Up through 00212. The times are fixed unix seconds and no subtest waits on a clock or a timer, so the test
// does not depend on the speed of the machine.
func TestMagnumMigrationsTables(t *testing.T) {
	t.Parallel()

	for _, group := range magnumAdded() {
		t.Run(group.name+" created by Up", func(t *testing.T) {
			t.Parallel()
			s, provider := storeAtVersion(t, 210)
			before := tableNames(t, s)
			for _, table := range group.tables {
				if before[table] {
					t.Fatalf("table %s at version 210: present, want absent before Up", table)
				}
			}
			upMagnum(t, provider)
			after := tableNames(t, s)
			for _, table := range group.tables {
				if !after[table] {
					t.Errorf("table %s after Up: absent, want present", table)
				}
			}
		})
	}

	t.Run("seeded rows are unchanged across Up and Down", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, 210)
		seedMagnumStore(t, s)
		before := userTableRows(t, s)

		upMagnum(t, provider)
		afterUp := userTableRows(t, s)
		added := 0
		for _, group := range magnumAdded() {
			added += len(group.tables)
		}
		if len(afterUp) != len(before)+added {
			t.Errorf("tables after Up = %d, want the %d of version 210 and the %d Up adds",
				len(afterUp), len(before), added)
		}
		for name, rows := range afterUp {
			earlier, existed := before[name]
			if !existed {
				if len(rows) != 0 {
					t.Errorf("table %s after Up holds %d rows, want none", name, len(rows))
				}
				continue
			}
			if !reflect.DeepEqual(rows, earlier) {
				t.Errorf("table %s after Up = %v, want its version 210 rows %v", name, rows, earlier)
			}
		}

		downMagnum(t, provider)
		if got := userTableRows(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("tables after Down = %v, want the version 210 tables and rows %v", got, before)
		}
	})

	t.Run("Down restores the version 210 schema before Up", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, 210)
		schemaBefore := rowsOfQuery(t, s.db.DB, magnumSchemaQuery)
		upMagnum(t, provider)
		downMagnum(t, provider)
		if got := rowsOfQuery(t, s.db.DB, magnumSchemaQuery); !reflect.DeepEqual(got, schemaBefore) {
			t.Errorf("sqlite_master after Down = %v, want the version 210 schema %v", got, schemaBefore)
		}
	})

	t.Run("the wireframe's record and field read back from the new tables", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, 210)
		upMagnum(t, provider)
		batchSeq, landedSeq := seedMagnumRecord(t, s)

		for table, want := range magnumRecordCounts() {
			var n int64
			if err := s.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
				t.Fatalf("count %s: %v", table, err)
			}
			if n != want {
				t.Errorf("%s holds %d rows, want %d", table, n, want)
			}
		}
		if batchSeq <= 0 || landedSeq <= batchSeq {
			t.Errorf("event sequences = %d then %d, want a positive sequence then a later one", batchSeq, landedSeq)
		}

		var outcome int64
		if err := s.db.QueryRowContext(t.Context(), `SELECT outcome FROM blueprint_verdicts
			WHERE design = 'hosts-push' AND pin = 2 AND capture = 'cap-2'`).Scan(&outcome); err != nil {
			t.Fatalf("read the verdict of pin 2: %v", err)
		}
		if outcome != 3 {
			t.Errorf("pin 2 at cap-2 outcome = %d, want 3, undetermined", outcome)
		}

		var payload []byte
		if err := s.db.QueryRowContext(t.Context(), `SELECT event FROM field_events WHERE seq = ?`,
			landedSeq).Scan(&payload); err != nil {
			t.Fatalf("read the landed event: %v", err)
		}
		var landed orreryv1.FieldEvent
		if err := proto.Unmarshal(payload, &landed); err != nil {
			t.Fatalf("unmarshal the landed event: %v", err)
		}
		if tag := landed.GetLanded().GetTag(); tag != "v0.86.262" {
			t.Errorf("landed event tag = %q, want v0.86.262", tag)
		}
	})
}

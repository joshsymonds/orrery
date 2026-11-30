package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
)

// evidenceEpic returns fullEpic with a base, two gates named out of alphabetical order, a Done list and a review list,
// and two Requirements in R2, R1 order: one with a capture item and one with a supplied item.
func evidenceEpic(id string) EpicRow {
	row := fullEpic(id)
	row.Base = "main"
	row.Requirements = []EpicRequirement{
		{
			ID: "R2", Text: "Supplied review reads back", Evidence: "reviewer notes", Kind: "review",
			Item: evidence.Item{
				Supplied:   []string{"docs/review.md"},
				Conclusion: "The review passes",
				Judge:      "Read the notes",
			},
		},
		{
			ID: "R1", Text: "Captured run reads back", Evidence: "store round trip", Kind: "check",
			Item: evidence.Item{
				Capture:    []string{"go", "test", "./internal/store/"},
				Limit:      600,
				Artifacts:  []string{"out/store.json"},
				Conclusion: "The store round-trips",
				Judge:      "Read the test output",
			},
		},
	}
	row.Gates = []EpicGate{
		{
			Name: "verify", Argv: []string{"just", "check"}, Limit: 1800,
			Needs:  []EpicGateNeed{{Pool: "gate", Count: 2}, {Pool: "heavy", Count: 1}},
			Always: true, Note: "the full suite",
		},
		{
			Name: "review", Agent: "reviewer",
			Must:    []string{"Cite file and line", "Name every finding"},
			MustNot: []string{"Edit files"},
			Note:    "reads every finding",
		},
	}
	row.DoneGates = []string{"verify", "review"}
	row.ReviewGates = []string{"review"}
	return row
}

func TestCreatedEpicReadsBaseGatesListsAndItemsInOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-evidence"
	createEpic(t, s, evidenceEpic(id))

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	want := evidenceEpic(id)
	want.StoredBase = want.Base
	want.Decisions = seededDecisions()
	want.Revision = createdRevision
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Epic round trip differs:\n got %+v\nwant %+v", got, want)
	}
}

func TestEpicWithoutItemReadsZeroItemAndStoresEmptyColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-plain"
	createEpic(t, s, fullEpic(id))

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	for position, requirement := range got.Requirements {
		if !reflect.DeepEqual(requirement.Item, evidence.Item{}) {
			t.Errorf("requirement %d Item = %+v, want the zero Item", position+1, requirement.Item)
		}
	}
	if got.Base != "" || got.Gates != nil || got.DoneGates != nil || got.ReviewGates != nil {
		t.Errorf("epic without evidence reads base %q, gates %v, done %v, review %v; want empty",
			got.Base, got.Gates, got.DoneGates, got.ReviewGates)
	}

	rows, err := s.db.QueryContext(ctx, `SELECT item FROM epic_requirements WHERE epic = ? ORDER BY position`, id)
	if err != nil {
		t.Fatalf("read stored items: %v", err)
	}
	defer rows.Close()
	var stored []string
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			t.Fatalf("scan stored item: %v", err)
		}
		stored = append(stored, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate stored items: %v", err)
	}
	if want := []string{"", ""}; !reflect.DeepEqual(stored, want) {
		t.Errorf("stored items = %q, want %q: a zero Item is stored as the empty string", stored, want)
	}
}

// gateAlwaysNoteDownAndUp is the walk's check of 00121_gate_always_note.sql: a gate stored always with a note keeps its
// row when the Down drops both columns, and its Up adds them back at their defaults, so the gate reads back as not
// always and with no note.
func gateAlwaysNoteDownAndUp() migrationCheck {
	const id = seededEpic
	return migrationCheck{
		// The seed writes the epic and its gates with SQL: at version 121 the store has no release_tag column, which
		// CreateEpic reads the epic back with.
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			seedEpic(t, s.db.DB)
			if _, err := s.db.DB.Exec(`INSERT INTO epic_gates
				(epic, position, name, argv, limit_seconds, needs, agent, must, must_not, always, note)
				VALUES (?, 1, 'verify', '["just","check"]', 1800, '[]', '', '[]', '[]', 1, 'the full suite'),
				(?, 2, 'review', '[]', 0, '[]', 'reviewer', '["Cite file and line"]', '["Edit files"]', 0,
				'reads every finding')`, id, id,
			); err != nil {
				t.Fatalf("insert gates: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			var gates int
			if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM epic_gates WHERE epic = ?`, id).Scan(&gates); err != nil ||
				gates != 2 {
				t.Errorf("epic_gates after Down counts %d (err %v), want the two gates", gates, err)
			}
		},
		// The Up's check reads the gate rows with SQL, since the store's reads name the newest schema's tables, which a
		// store at version 121 does not hold.
		up: func(t *testing.T, s *Store) {
			t.Helper()
			rows, err := s.db.DB.Query(`SELECT name, always, note FROM epic_gates WHERE epic = ? ORDER BY position`, id)
			if err != nil {
				t.Fatalf("read gates after Up: %v", err)
			}
			defer rows.Close()
			read := 0
			for rows.Next() {
				var name, note string
				var always int
				if err = rows.Scan(&name, &always, &note); err != nil {
					t.Fatalf("scan gate after Up: %v", err)
				}
				read++
				if always != 0 || note != "" {
					t.Errorf("gate %s after Down and Up = always %d, note %q, want not always and no note", name,
						always, note)
				}
			}
			if err = rows.Err(); err != nil {
				t.Fatalf("read gates after Up: %v", err)
			}
			if read != 2 {
				t.Errorf("epic_gates after Down and Up holds %d gates, want the two gates", read)
			}
		},
	}
}

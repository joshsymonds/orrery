package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// fieldDir is the project directory whose field the field store test writes: the directory the wireframe's account pins
// name. The places, words and suggestions below are the wireframe's pieces (world.js), cells as its at() gives them.
const fieldDir = "~/Personal/orrery"

// openFieldStore opens a new store, migrated to the newest version, whose slow-call clock is a fake clock that does not
// move, so the test reads no wall clock. The store is closed when the test ends.
func openFieldStore(t *testing.T) *Store {
	t.Helper()
	clock := &slowCallClock{now: time.Unix(1796256000, 0)}
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(t.Context(), path, noSync(), withCallClock(clock.Now))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return s
}

// TestMagnumMigrationsFieldStore checks the field store's reads and writes over the field tables of
// 00212_magnum_field.sql: the places of pieces; the clusters, each stored with its id, name, tint, who named it and
// anchor; the events the field appends and reads in order; what an owner last looked at; Reorganize's suggestions; and
// the words of pieces. Each subtest writes the wireframe's data, reads it back, and reads back what an edit left.
func TestMagnumMigrationsFieldStore(t *testing.T) {
	t.Parallel()

	t.Run("places", func(t *testing.T) {
		t.Parallel()
		s := openFieldStore(t)
		places := map[string]FieldCell{
			"d8cfd49a": {Col: 15, Row: -12}, "af02aac3": {Col: 13, Row: 8}, "00e75975": {Col: 12, Row: -2},
		}
		for piece, cell := range places {
			if err := s.SetFieldPlace(t.Context(), fieldDir, piece, cell); err != nil {
				t.Fatalf("set place of %s: %v", piece, err)
			}
		}
		for piece, want := range places {
			got, err := s.FieldPlaceOf(t.Context(), fieldDir, piece)
			if err != nil {
				t.Fatalf("read place of %s: %v", piece, err)
			}
			if got != want {
				t.Errorf("place of %s = %v, want %v", piece, got, want)
			}
		}

		// Reorganize's Host fleet suggestion moves af02aac3 to 19,-2; a second put replaces its place.
		moved := FieldCell{Col: 19, Row: -2}
		if err := s.SetFieldPlace(t.Context(), fieldDir, "af02aac3", moved); err != nil {
			t.Fatalf("move af02aac3: %v", err)
		}
		if got, err := s.FieldPlaceOf(t.Context(), fieldDir, "af02aac3"); err != nil || got != moved {
			t.Errorf("place of af02aac3 after the move = %v, %v, want %v", got, err, moved)
		}
		if _, err := s.FieldPlaceOf(t.Context(), fieldDir, "no-such-piece"); !errors.Is(err, ErrNoFieldPlace) {
			t.Errorf("place of an unplaced piece: err = %v, want ErrNoFieldPlace", err)
		}
	})

	t.Run("clusters", func(t *testing.T) {
		t.Parallel()
		s := openFieldStore(t)
		// The wireframe's clusters (world.js) give each name and tint; the wireframe names no ids, so each cluster gets one
		// here. Each is anchored on the first piece its wireframe entry gathers, and the owner named Host fleet himself.
		// The clusters are in id order, which is the order a read returns them.
		clusters := []FieldCluster{
			{ID: "accounts-spend", Name: "Accounts & spend", Hue: "#8fae6b", Anchor: "7c0c46d4"},
			{ID: "engine-upkeep", Name: "Engine upkeep", Hue: "#9d8fd6", Anchor: "90a9dad7"},
			{ID: "host-fleet", Name: "Host fleet", Hue: "#6f9fd8", NamedBy: "owner", Anchor: "d8cfd49a"},
			{ID: "inbox-usability", Name: "Inbox & usability", Hue: "#c58aa6", Anchor: "9690a70c"},
			{ID: "sessions-notices", Name: "Sessions & notices", Hue: "#5fb0c9", Anchor: "2b205aae"},
		}
		for _, cluster := range clusters {
			if err := s.SetFieldCluster(t.Context(), fieldDir, cluster); err != nil {
				t.Fatalf("set cluster %s: %v", cluster.ID, err)
			}
		}
		for _, want := range clusters {
			got, err := s.FieldClusterOf(t.Context(), fieldDir, want.ID)
			if err != nil {
				t.Fatalf("read cluster %s: %v", want.ID, err)
			}
			if got != want {
				t.Errorf("cluster %s = %+v, want %+v", want.ID, got, want)
			}
		}
		checkFieldClusters(t, s, clusters)

		// The owner removes Host fleet; it is gone from its own read and from the list.
		if err := s.RemoveFieldCluster(t.Context(), fieldDir, "host-fleet"); err != nil {
			t.Fatalf("remove host-fleet: %v", err)
		}
		if _, err := s.FieldClusterOf(t.Context(), fieldDir, "host-fleet"); !errors.Is(err, ErrNoFieldCluster) {
			t.Errorf("read a removed cluster: err = %v, want ErrNoFieldCluster", err)
		}
		if err := s.RemoveFieldCluster(t.Context(), fieldDir, "host-fleet"); !errors.Is(err, ErrNoFieldCluster) {
			t.Errorf("remove a removed cluster: err = %v, want ErrNoFieldCluster", err)
		}
		checkFieldClusters(t, s, []FieldCluster{clusters[0], clusters[1], clusters[3], clusters[4]})
	})

	t.Run("looked", func(t *testing.T) {
		t.Parallel()
		s := openFieldStore(t)
		if _, err := s.FieldLookedOf(t.Context(), fieldDir, "owner"); !errors.Is(err, ErrNoFieldLooked) {
			t.Fatalf("look of an owner who has not looked: err = %v, want ErrNoFieldLooked", err)
		}

		first := FieldLooked{Seq: 2, At: time.Unix(1796256120, 0)}
		if err := s.SetFieldLooked(t.Context(), fieldDir, "owner", first); err != nil {
			t.Fatalf("set look: %v", err)
		}
		checkFieldLooked(t, s, "owner", first)

		// He looks again after the third event; the later look replaces the earlier one.
		later := FieldLooked{Seq: 3, At: time.Unix(1796256180, 0)}
		if err := s.SetFieldLooked(t.Context(), fieldDir, "owner", later); err != nil {
			t.Fatalf("set later look: %v", err)
		}
		checkFieldLooked(t, s, "owner", later)
	})

	t.Run("reorganize proposals", func(t *testing.T) {
		t.Parallel()
		s := openFieldStore(t)
		fleet := FieldSuggestion{
			ID: "fleet", Name: "Host fleet", Hue: "#6f9fd8", Position: 1,
			Reason: "The event protocol is host-side work, like hosts pushing their state and host capacity.",
			Moves: []FieldMove{
				{Piece: "af02aac3", Cell: FieldCell{Col: 19, Row: -2}},
				{Piece: "fleet-events", Cell: FieldCell{Col: 18, Row: 1}},
			},
		}
		polish := FieldSuggestion{
			ID: "polish", Name: "Interface polish", Hue: "#c58aa6", Position: 2,
			Reason: "Round 11’s redesign affects the same pages as the inbox and usability work.",
			Moves:  []FieldMove{{Piece: "2b205aae", Cell: FieldCell{Col: -3, Row: 10}}},
		}
		for _, suggestion := range []FieldSuggestion{fleet, polish} {
			if err := s.SetFieldSuggestion(t.Context(), fieldDir, suggestion); err != nil {
				t.Fatalf("set suggestion %s: %v", suggestion.ID, err)
			}
		}
		checkFieldSuggestions(t, s, fleet, polish)

		if err := s.SettleFieldSuggestion(t.Context(), fieldDir, "fleet", true); err != nil {
			t.Fatalf("accept fleet: %v", err)
		}
		if err := s.SettleFieldSuggestion(t.Context(), fieldDir, "polish", false); err != nil {
			t.Fatalf("skip polish: %v", err)
		}
		accepted, skipped := true, false
		fleet.Accepted, polish.Accepted = &accepted, &skipped
		checkFieldSuggestions(t, s, fleet, polish)

		// A put of fleet again keeps the owner's accepted decision, and replaces its moves.
		fleet.Moves = fleet.Moves[:1]
		if err := s.SetFieldSuggestion(t.Context(), fieldDir, fleet); err != nil {
			t.Fatalf("set suggestion fleet again: %v", err)
		}
		checkFieldSuggestions(t, s, fleet, polish)

		err := s.SettleFieldSuggestion(t.Context(), fieldDir, "no-such-suggestion", true)
		if !errors.Is(err, ErrNoFieldSuggestion) {
			t.Errorf("settle an unknown suggestion: err = %v, want ErrNoFieldSuggestion", err)
		}
	})

	t.Run("piece words", func(t *testing.T) {
		t.Parallel()
		s := openFieldStore(t)
		if _, err := s.FieldWordsOf(t.Context(), fieldDir, "d8cfd49a"); !errors.Is(err, ErrNoFieldWords) {
			t.Fatalf("words of a piece with none: err = %v, want ErrNoFieldWords", err)
		}

		words := FieldWords{
			Title: "Android bugs and the host fleet",
			Description: "A conversation that began by diagnosing Android bugs and now steers the work on how hosts report " +
				"to Orrery.",
			RealName: "Android Bug Diagnosis Session",
		}
		if err := s.SetFieldWords(t.Context(), fieldDir, "d8cfd49a", words); err != nil {
			t.Fatalf("set words: %v", err)
		}
		checkFieldWords(t, s, "d8cfd49a", words)

		// The owner edits the title, and the title is his.
		words.Title, words.TitleBy = "Host fleet and the Android bugs", "owner"
		if err := s.SetFieldWords(t.Context(), fieldDir, "d8cfd49a", words); err != nil {
			t.Fatalf("set edited words: %v", err)
		}
		checkFieldWords(t, s, "d8cfd49a", words)
	})

	t.Run("field events", func(t *testing.T) {
		t.Parallel()
		s := openFieldStore(t)
		events := []*orreryv1.FieldEvent{
			{Time: 1796256000, Payload: &orreryv1.FieldEvent_BatchPassed{
				BatchPassed: &orreryv1.BatchPassed{Epic: "host-protocol", Batch: 1}}},
			{Time: 1796256060, Payload: &orreryv1.FieldEvent_Landed{
				Landed: &orreryv1.Landed{Epic: "host-protocol", Tag: "v0.86.262", Commit: "commit-3"}}},
			{Time: 1796256120, Payload: &orreryv1.FieldEvent_PieceChanged{
				PieceChanged: &orreryv1.PieceChanged{Piece: "af02aac3", State: "idle"}}},
		}
		for i, event := range events {
			seq, err := s.AppendFieldEvent(t.Context(), fieldDir, event)
			if err != nil {
				t.Fatalf("append event %d: %v", i+1, err)
			}
			if seq != int64(i+1) {
				t.Errorf("append event %d returned sequence %d, want %d", i+1, seq, i+1)
			}
		}

		all, err := s.FieldEventsAfter(t.Context(), fieldDir, 0)
		if err != nil {
			t.Fatalf("read events after 0: %v", err)
		}
		checkFieldEvents(t, all, events, 1)

		rest, err := s.FieldEventsAfter(t.Context(), fieldDir, 1)
		if err != nil {
			t.Fatalf("read events after 1: %v", err)
		}
		checkFieldEvents(t, rest, events[1:], 2)

		empty := &orreryv1.FieldEvent{Time: 1796256180}
		if _, err := s.AppendFieldEvent(t.Context(), fieldDir, empty); !errors.Is(err, ErrFieldEventPayload) {
			t.Errorf("append an event with no payload: err = %v, want ErrFieldEventPayload", err)
		}
	})
}

// checkFieldLooked reads back login's look at the field and fails unless it is want.
func checkFieldLooked(t *testing.T, s *Store, login string, want FieldLooked) {
	t.Helper()
	got, err := s.FieldLookedOf(t.Context(), fieldDir, login)
	if err != nil {
		t.Fatalf("read look of %s: %v", login, err)
	}
	if got.Seq != want.Seq || !got.At.Equal(want.At) {
		t.Errorf("look of %s = %+v, want %+v", login, got, want)
	}
}

// checkFieldClusters reads back the field's clusters and fails unless they are want, in id order.
func checkFieldClusters(t *testing.T, s *Store, want []FieldCluster) {
	t.Helper()
	got, err := s.FieldClustersOf(t.Context(), fieldDir)
	if err != nil {
		t.Fatalf("read clusters: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("clusters = %+v, want %+v", got, want)
	}
}

// checkFieldSuggestions reads back the field's suggestions and fails unless they are want, in order.
func checkFieldSuggestions(t *testing.T, s *Store, want ...FieldSuggestion) {
	t.Helper()
	got, err := s.FieldSuggestionsOf(t.Context(), fieldDir)
	if err != nil {
		t.Fatalf("read suggestions: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("suggestions = %+v, want %+v", got, want)
	}
}

// checkFieldWords reads back piece's words on the field and fails unless they are want.
func checkFieldWords(t *testing.T, s *Store, piece string, want FieldWords) {
	t.Helper()
	got, err := s.FieldWordsOf(t.Context(), fieldDir, piece)
	if err != nil {
		t.Fatalf("read words of %s: %v", piece, err)
	}
	if got != want {
		t.Errorf("words of %s = %+v, want %+v", piece, got, want)
	}
}

// checkFieldEvents fails unless got holds want's events in order, each with the sequence it was appended at, counting
// from first.
func checkFieldEvents(t *testing.T, got, want []*orreryv1.FieldEvent, first int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("read %d events, want %d", len(got), len(want))
	}
	for i, event := range got {
		expected := &orreryv1.FieldEvent{Seq: first + int64(i), Time: want[i].GetTime(), Payload: want[i].Payload}
		if !proto.Equal(event, expected) {
			t.Errorf("event %d = %v, want %v", expected.Seq, event, expected)
		}
	}
}

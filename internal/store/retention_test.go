package store

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestPruneServiceReadMarkers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	at := time.Unix(1_700_000_000, 0)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "role", Kind: KindService, State: "working"},
		EnginePrompt{ID: "role", OwnerVerified: true, Sender: PromptSenderOwner, PromptID: "turn", Text: "Why?"},
		ServiceReply{ID: "role", Message: "turn", Text: "Held", References: "project/hold"},
		ServiceSeen{ID: "role", Seen: "first"},
		ServiceSeen{ID: "role", Seen: "second"},
		ServiceSeen{ID: "role", Seen: "last"},
	}, at); err != nil {
		t.Fatal(err)
	}
	later := at.Add(EventRetention + time.Hour)
	if err := s.SyncPane(ctx, "-L a", Pane{ID: "ordinary", Pane: "%1"}, later); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.prune(ctx, later, 2, nil); err != nil {
			t.Fatal(err)
		}
	}
	turns, err := s.ServiceTurns(ctx, "role")
	if err != nil {
		t.Fatal(err)
	}
	want := []ServiceTurn{{ID: "turn", Owner: "Why?", Reply: "Held", References: "project/hold"}}
	if !reflect.DeepEqual(turns, want) {
		t.Errorf("service turns = %+v, want %+v", turns, want)
	}
	projects, err := s.ConversationProjects(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].Seen != "last" {
		t.Errorf("projects = %+v, want last read marker", projects)
	}
	page, err := NewReader(path).Events(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := pageSeqs(page.Events); !reflect.DeepEqual(got, []int64{2, 3, 7}) {
		t.Fatalf("retained seqs = %v, want prompt, reply and fresh pane [2 3 7]", got)
	}
}

func TestPruneEventsWriterPlan(t *testing.T) {
	t.Parallel()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	ctx := t.Context()
	if err := s.ApplyEngine(ctx, []EngineOp{EngineAdd{ID: "role", Kind: KindService}}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.fixtureExec(ctx, `
		INSERT INTO events (session_id, kind, at, payload)
		SELECT 'role', CASE WHEN i <= 4000 THEN 'engine_block' ELSE 'session_changed' END, 1, '{}'
		FROM generate_series(1, 4003) AS i`); err != nil {
		t.Fatal(err)
	}
	query := "EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) " + sqlcQueryTexts(t)["PruneEvents"]
	var raw []byte
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return db.QueryRowContext(ctx, query, "{4002,4003}", 2).Scan(&raw)
	}); err != nil {
		t.Fatal(err)
	}
	var plans []struct {
		Plan struct {
			Children []struct {
				Alias    string
				Rows     float64 `json:"Actual Rows"`
				Filtered float64 `json:"Rows Removed by Filter"`
			} `json:"Plans"`
		}
	}
	if err := json.Unmarshal(raw, &plans); err != nil {
		t.Fatal(err)
	}
	for _, child := range plans[0].Plan.Children {
		if child.Alias == "pruned" && child.Rows == 2 && child.Filtered == 0 {
			return
		}
	}
	t.Fatalf("writer should visit only the selected events, got %s", raw)
}

// A stale candidate list cannot authorize deleting history protected at write time.
func TestPruneEventsRechecksCandidates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	if err := s.ApplyEngine(ctx, []EngineOp{EngineAdd{ID: "role", Kind: KindService}}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.fixtureExec(ctx, `
		INSERT INTO events (session_id, kind, at, payload) VALUES
		('role', 'engine_prompt', 1, '{}'), ('role', 'engine_block', 1, '{}'),
		('role', 'session_placement', 1, '{}'), ('role', 'session_placement', 1, '{}'),
		('role', 'session_changed', 2, '{}'), ('role', 'session_changed', 1, '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := s.fixtureQueries().PruneEvents(ctx, sqlcgen.PruneEventsParams{
		Seqs: []int64{2, 3, 4, 5, 6, 7}, Cutoff: 2,
	}); err != nil {
		t.Fatal(err)
	}
	events, err := s.fixtureQueries().EventPageAfter(ctx, sqlcgen.EventPageAfterParams{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]int64, 0, len(events))
	for _, event := range events {
		got = append(got, event.Seq)
	}
	if !reflect.DeepEqual(got, []int64{1, 2, 3, 5, 6, 7}) {
		t.Fatalf("retained seqs = %v, want only superseded placement 4 removed", got)
	}
}

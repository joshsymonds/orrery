package store

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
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

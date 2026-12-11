package store

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestConversationSummaryMirroredToStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	now := time.Unix(1_700_000_000, 0)

	pane := Pane{ID: "orrery-c", Pane: "%1", Fields: Fields{ConversationSummary: "first summary"}}
	if err := s.SyncPane(ctx, "-L demo", pane, now); err != nil {
		t.Fatalf("SyncPane new summary: %v", err)
	}
	added := sqlcgen.Event{Seq: 1, SessionID: "orrery-c", Kind: EventSessionAdded, At: now.Unix(),
		Payload: `{"server":"-L demo","pane":"%1"}`}
	first := sqlcgen.Event{Seq: 2, SessionID: "orrery-c", Kind: EventSessionChanged, At: now.Unix(),
		Payload: `{"fields":{"conversation_summary":"first summary"}}`}
	assertEvents(t, s, []sqlcgen.Event{added, first})
	assertSessions(t, s, []sqlcgen.Session{
		{
			ID:                  "orrery-c",
			Server:              "-L demo",
			Pane:                "%1",
			ConversationSummary: "first summary",
			Started:             now.Unix(),
			Carried:             "[]",
		},
	})

	if err := s.SyncPane(ctx, "-L demo", pane, now.Add(time.Second)); err != nil {
		t.Fatalf("SyncPane same summary: %v", err)
	}
	assertEvents(t, s, []sqlcgen.Event{added, first})

	pane.Fields.ConversationSummary = "second summary"
	if err := s.SyncPane(ctx, "-L demo", pane, now.Add(2*time.Second)); err != nil {
		t.Fatalf("SyncPane changed summary: %v", err)
	}
	assertEvents(t, s, []sqlcgen.Event{added, first, {
		Seq: 3, SessionID: "orrery-c", Kind: EventSessionChanged, At: now.Add(2 * time.Second).Unix(),
		Payload: `{"fields":{"conversation_summary":"second summary"}}`,
	}})
	assertSessions(t, s, []sqlcgen.Session{
		{
			ID:                  "orrery-c",
			Server:              "-L demo",
			Pane:                "%1",
			ConversationSummary: "second summary",
			Started:             now.Unix(),
			Carried:             "[]",
		},
	})
}

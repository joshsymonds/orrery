package server_test

import (
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestConversationSummaryServedPane serves one pane whose @orrery_conversation_summary option is set, and whose stored
// row holds the same summary. Panes.List, Sessions.List and an Events.Watch session_changed each carry the summary.
func TestConversationSummaryServedPane(t *testing.T) {
	t.Parallel()
	const summary = "synthetic conversation summary"
	tmux := newTmuxServer(t)
	startSession(t, tmux, panesFixtureSession, longCommand)
	full := paneID(t, tmux, panesFixtureSession)
	if err := tmux.SetPaneOption(t.Context(), full, protocol.OptionConversationSummary, summary); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", protocol.OptionConversationSummary, err)
	}

	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	if err := s.SyncPane(t.Context(), "-L a", store.Pane{
		ID: eventPane, Pane: "%1", Fields: store.Fields{State: "waiting", ConversationSummary: summary},
	}, time.Unix(eventAt, 0)); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	handler, err := server.New(server.Config{
		Logins:   []string{allowedLogin},
		Tmux:     tmux,
		Push:     newPushStore(t),
		Sessions: store.NewReader(path),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	sessions := orreryv1connect.NewSessionsClient(guardedHTTPClient(), srv.URL)
	events := orreryv1connect.NewEventsClient(guardedHTTPClient(), srv.URL)

	// The pane's summary is its own option, which the node that serves the pane lists.
	if got := listedSummary(t, hostPanesClient(t, tmux, "synthetic-host"), full); got != summary {
		t.Fatalf("Panes.List summary of %s = %q, want %q", full, got, summary)
	}
	if got := sessionSummary(t, sessions, eventPane); got != summary {
		t.Fatalf("Sessions.List summary of %s = %q, want %q", eventPane, got, summary)
	}

	w := openWatch(t, events, 0)
	if got := w.next(t); got.GetSessionAdded() == nil {
		t.Fatalf("first event = %v, want session_added", got)
	}
	want := &orreryv1.WatchResponse{Seq: 2, SessionId: eventPane, At: eventAt,
		Event: &orreryv1.WatchResponse_SessionChanged{SessionChanged: &orreryv1.SessionChanged{
			State: optional("waiting"), ConversationSummary: optional(summary),
		}}}
	if got := w.next(t); !proto.Equal(got, want) {
		t.Fatalf("session_changed = %v, want %v", got, want)
	}
}

// listedSummary returns the conversation summary Panes.List serves for pane id, or "" when it lists no such pane.
func listedSummary(t *testing.T, panes orreryv1connect.PanesClient, id string) string {
	t.Helper()
	resp, err := panes.List(t.Context(), connect.NewRequest(&orreryv1.PanesListRequest{}))
	if err != nil {
		t.Fatalf("Panes.List: %v", err)
	}
	for _, pane := range resp.Msg.GetPanes() {
		if pane.GetId() == id {
			return pane.GetConversationSummary()
		}
	}
	return ""
}

// sessionSummary returns the conversation summary Sessions.List serves for row id, or "" when it lists no such row.
func sessionSummary(t *testing.T, sessions orreryv1connect.SessionsClient, id string) string {
	t.Helper()
	resp, err := sessions.List(t.Context(), connect.NewRequest(&orreryv1.ListRequest{}))
	if err != nil {
		t.Fatalf("Sessions.List: %v", err)
	}
	for _, row := range resp.Msg.GetSessions() {
		if row.GetId() == id {
			return row.GetConversationSummary()
		}
	}
	return ""
}

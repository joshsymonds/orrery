package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// The two hosts the pane send tests record sends under.
const (
	paneSendController = "ctl"
	paneSendOther      = "other-host"
)

// TestPaneSendsByHostReadsOneHost checks that two hosts' sends to the same pane id are kept apart: each host's read
// returns only the sends that host recorded to that pane.
func TestPaneSendsByHostReadsOneHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	const at = 1_700_000_000
	for _, send := range []struct{ host, text string }{
		{paneSendController, "to the controller's %1"},
		{paneSendOther, "to the other host's %1"},
	} {
		if err := s.RecordPaneSend(ctx, send.host, "%1", send.text, "web", time.Unix(at, 0)); err != nil {
			t.Fatalf("RecordPaneSend to %s: %v", send.host, err)
		}
	}

	assertPaneSends(t, path, paneSendController, "%1", 0, at+1, []PaneSend{
		{Text: "to the controller's %1", Client: "web", At: at},
	})
	assertPaneSends(t, path, paneSendOther, "%1", 0, at+1, []PaneSend{
		{Text: "to the other host's %1", Client: "web", At: at},
	})
}

// TestPaneSendsByHostRefusesEmptyHost checks that a send that names no host is ErrEmptyPaneSend, and that the refusal
// writes nothing.
func TestPaneSendsByHostRefusesEmptyHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)

	at := time.Unix(1_700_000_000, 0)
	if err := s.RecordPaneSend(ctx, "", "%1", "hello", "web", at); !errors.Is(err, ErrEmptyPaneSend) {
		t.Fatalf("RecordPaneSend with an empty host: got %v, want ErrEmptyPaneSend", err)
	}
	const count = `SELECT COUNT(*) FROM pane_sends`
	var rows int
	if err := s.db.QueryRowContext(ctx, count).Scan(&rows); err != nil {
		t.Fatalf("count pane sends: %v", err)
	}
	if rows != 0 {
		t.Fatalf("pane sends after the refusal = %d rows, want none", rows)
	}
}

package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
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
		{controllerOneName, "to the controller's %1"},
		{controllerOtherHost, "to the other host's %1"},
	} {
		if err := s.RecordPaneSend(ctx, send.host, "%1", send.text, "web", time.Unix(at, 0)); err != nil {
			t.Fatalf("RecordPaneSend to %s: %v", send.host, err)
		}
	}

	assertPaneSends(t, path, controllerOneName, "%1", 0, at+1, []PaneSend{
		{Text: "to the controller's %1", Client: "web", At: at},
	})
	assertPaneSends(t, path, controllerOtherHost, "%1", 0, at+1, []PaneSend{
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

// TestPaneSendsByHostNamesUnhostedRows checks the rows a store stored before the host column: a row with an empty host
// reads under no host, reads under the controller's name once NameUnhostedPaneRows names it, and RenameControllerHost
// moves a send under the machine's host name to the controller's one name.
func TestPaneSendsByHostNamesUnhostedRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	const old = `INSERT INTO pane_sends (pane, text, client, at) VALUES ('%1', 'before the host column', 'web', 100)`
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		_, err := db.ExecContext(ctx, old)
		return err
	}); err != nil {
		t.Fatalf("seed a pane send before the host column: %v", err)
	}
	const machineText = "under the machine's name"
	if err := s.RecordPaneSend(ctx, controllerMachineHost, "%1", machineText, "web", time.Unix(200, 0)); err != nil {
		t.Fatalf("RecordPaneSend: %v", err)
	}
	unhosted := PaneSend{Text: "before the host column", Client: "web", At: 100}
	machine := PaneSend{Text: "under the machine's name", Client: "web", At: 200}

	assertPaneSends(t, path, "", "%1", 0, 1000, []PaneSend{unhosted})

	if err := s.NameUnhostedPaneRows(ctx, controllerOneName); err != nil {
		t.Fatalf("NameUnhostedPaneRows: %v", err)
	}
	assertPaneSends(t, path, controllerOneName, "%1", 0, 1000, []PaneSend{unhosted})
	assertPaneSends(t, path, "", "%1", 0, 1000, []PaneSend{})

	renamed, err := s.RenameControllerHost(ctx, controllerMachineHost, controllerOneName)
	if err != nil {
		t.Fatalf("RenameControllerHost: %v", err)
	}
	if renamed != 1 {
		t.Fatalf("RenameControllerHost renamed %d rows, want the one pane send", renamed)
	}
	assertPaneSends(t, path, controllerOneName, "%1", 0, 1000, []PaneSend{unhosted, machine})
	assertPaneSends(t, path, controllerMachineHost, "%1", 0, 1000, []PaneSend{})
}

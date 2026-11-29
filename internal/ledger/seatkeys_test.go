package ledger

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// openSeatKeyLedger opens a ledger at a new path in a temp dir, closed when the test ends, and returns it with its path.
func openSeatKeyLedger(t *testing.T) (*Ledger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return l, path
}

// TestLedgerSeatKey records a seat's key fingerprint and reads it back through a Reader, replaces it, and reads an
// absent ledger as empty.
func TestLedgerSeatKey(t *testing.T) {
	t.Run("records a seat's fingerprint and its read time and reads them back", func(t *testing.T) {
		ctx := t.Context()
		l, path := openSeatKeyLedger(t)
		if err := l.RecordSeatKey(ctx, "seat-key-invented-1", "fp-invented-1", 1_800_000_500); err != nil {
			t.Fatalf("RecordSeatKey: %v", err)
		}
		if err := l.RecordSeatKey(ctx, "seat-key-invented-2", "fp-invented-2", 1_800_000_600); err != nil {
			t.Fatalf("RecordSeatKey of a second seat: %v", err)
		}

		keys, err := NewReader(path).SeatKeys(ctx)
		if err != nil {
			t.Fatalf("SeatKeys: %v", err)
		}
		want := map[string]SeatKey{
			"seat-key-invented-1": {Fingerprint: "fp-invented-1", ReadAt: 1_800_000_500},
			"seat-key-invented-2": {Fingerprint: "fp-invented-2", ReadAt: 1_800_000_600},
		}
		if len(keys) != len(want) {
			t.Fatalf("SeatKeys = %+v, want %+v", keys, want)
		}
		for seat, key := range want {
			if got := keys[seat]; got != key {
				t.Fatalf("SeatKeys[%q] = %+v, want %+v", seat, got, key)
			}
		}
	})

	t.Run("replaces a seat's fingerprint and leaves the other seats alone", func(t *testing.T) {
		ctx := t.Context()
		l, path := openSeatKeyLedger(t)
		if err := l.RecordSeatKey(ctx, "seat-key-invented-1", "fp-invented-1", 1_800_000_500); err != nil {
			t.Fatalf("RecordSeatKey: %v", err)
		}
		if err := l.RecordSeatKey(ctx, "seat-key-invented-2", "fp-invented-2", 1_800_000_600); err != nil {
			t.Fatalf("RecordSeatKey of a second seat: %v", err)
		}
		if err := l.RecordSeatKey(ctx, "seat-key-invented-1", "fp-invented-3", 1_800_000_900); err != nil {
			t.Fatalf("RecordSeatKey replacing the first seat: %v", err)
		}

		keys, err := NewReader(path).SeatKeys(ctx)
		if err != nil {
			t.Fatalf("SeatKeys: %v", err)
		}
		want := map[string]SeatKey{
			"seat-key-invented-1": {Fingerprint: "fp-invented-3", ReadAt: 1_800_000_900},
			"seat-key-invented-2": {Fingerprint: "fp-invented-2", ReadAt: 1_800_000_600},
		}
		if len(keys) != len(want) {
			t.Fatalf("SeatKeys after replace = %+v, want %+v", keys, want)
		}
		for seat, key := range want {
			if got := keys[seat]; got != key {
				t.Fatalf("SeatKeys[%q] after replace = %+v, want %+v", seat, got, key)
			}
		}
	})

	t.Run("reads empty when ledger.db is absent and does not create it", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "ledger.db")
		keys, err := NewReader(path).SeatKeys(t.Context())
		if err != nil || len(keys) != 0 {
			t.Fatalf("SeatKeys = %+v, %v; want empty, nil", keys, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("stat ledger.db after SeatKeys = %v, want it absent", err)
		}
	})
}

// TestLedgerRequestDirectory checks that Start stores its Directory, PinnedBy, ResolvedAccount and Reason on the
// request's row, that Finish leaves them as they are, and that a Start which gives none stores empty fields.
func TestLedgerRequestDirectory(t *testing.T) {
	const routingQuery = `SELECT directory, pinned_by, resolved_account, reason FROM requests WHERE id = ?`
	type routing struct{ directory, pinnedBy, resolvedAccount, reason string }
	readRouting := func(t *testing.T, db *sql.DB, id int64) routing {
		t.Helper()
		var r routing
		if err := db.QueryRowContext(t.Context(), routingQuery, id).Scan(
			&r.directory, &r.pinnedBy, &r.resolvedAccount, &r.reason); err != nil {
			t.Fatalf("read routing of request %d: %v", id, err)
		}
		return r
	}

	t.Run("stores a Start's routing fields on its row and keeps them through Finish", func(t *testing.T) {
		ctx := t.Context()
		l, db := openWriteLedger(t)
		s := inventedStart()
		s.Directory = "dir-invented/project"
		s.PinnedBy = "pin-invented"
		s.ResolvedAccount = "acct-resolved-invented"
		s.Reason = "reason-invented"
		id, err := l.Start(ctx, s)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		want := routing{
			directory:       "dir-invented/project",
			pinnedBy:        "pin-invented",
			resolvedAccount: "acct-resolved-invented",
			reason:          "reason-invented",
		}
		if got := readRouting(t, db, id); got != want {
			t.Fatalf("routing stored at Start = %+v, want %+v", got, want)
		}
		if err := l.Finish(ctx, id, inventedFinish()); err != nil {
			t.Fatalf("Finish: %v", err)
		}
		if got := readRouting(t, db, id); got != want {
			t.Fatalf("routing stored at Finish = %+v, want %+v", got, want)
		}
	})

	t.Run("stores empty routing fields when a Start gives none", func(t *testing.T) {
		l, db := openWriteLedger(t)
		id, err := l.Start(t.Context(), inventedStart())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got := readRouting(t, db, id); got != (routing{}) {
			t.Fatalf("routing of a Start with none = %+v, want empty", got)
		}
	})
}

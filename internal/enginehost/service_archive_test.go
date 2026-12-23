package enginehost

import (
	"errors"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// The store must satisfy RowArchiver, or orreryd cannot serve the archive RPCs from it.
var _ RowArchiver = (*store.Store)(nil)

// archiveMarksOf returns the archive marks the store at path lists, as a store.Reader reads them.
func archiveMarksOf(t *testing.T, path string) []store.ArchiveMark {
	t.Helper()
	marks, err := store.NewReader(path).ArchivedRows(t.Context())
	if err != nil {
		t.Fatalf("ArchivedRows: %v", err)
	}
	return marks
}

// archiveClient returns an Engine client of a server that stores archive marks in rows.
func archiveClient(t *testing.T, rows RowArchiver) enginev1connect.EngineClient {
	t.Helper()
	srv := httptest.NewServer(NewHandler(ServeConfig{Rows: rows}))
	t.Cleanup(srv.Close)
	return enginev1connect.NewEngineClient(srv.Client(), srv.URL)
}

// wantArchiveRefusal asserts that err is a Connect error with code and exactly message.
func wantArchiveRefusal(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	var refusal *connect.Error
	if !errors.As(err, &refusal) {
		t.Fatalf("error = %v, want %v %q", err, code, message)
	}
	if refusal.Code() != code || refusal.Message() != message {
		t.Fatalf("error = %v %q, want %v %q", refusal.Code(), refusal.Message(), code, message)
	}
}

// TestArchiveRowReaderShowsArchivedRow checks that a row of each kind is archived, though no session of its id is
// stored.
func TestArchiveRowReaderShowsArchivedRow(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"session", "headless"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			st, path := openStore(t)
			client := archiveClient(t, st)

			if _, err := client.ArchiveRow(t.Context(), connect.NewRequest(&v1.ArchiveRowRequest{
				Kind: kind, Id: "synthetic-row",
			})); err != nil {
				t.Fatalf("ArchiveRow: %v", err)
			}
			marks := archiveMarksOf(t, path)
			if len(marks) != 1 || marks[0].Kind != kind || marks[0].ID != "synthetic-row" {
				t.Fatalf("archived rows = %v, want the one %s synthetic-row", marks, kind)
			}
			if marks[0].ArchivedAt.IsZero() || !marks[0].UnarchivedAt.IsZero() {
				t.Fatalf("mark = %v, want archived and not unarchived", marks[0])
			}
		})
	}
}

func TestUnarchiveRowClearsMarkAndRecordsTime(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openStore(t)
	client := archiveClient(t, st)

	if _, err := client.ArchiveRow(ctx, connect.NewRequest(&v1.ArchiveRowRequest{
		Kind: "headless", Id: "synthetic-row",
	})); err != nil {
		t.Fatalf("ArchiveRow: %v", err)
	}
	if _, err := client.UnarchiveRow(ctx, connect.NewRequest(&v1.UnarchiveRowRequest{
		Kind: "headless", Id: "synthetic-row",
	})); err != nil {
		t.Fatalf("UnarchiveRow: %v", err)
	}
	marks := archiveMarksOf(t, path)
	if len(marks) != 1 || marks[0].Kind != "headless" || marks[0].ID != "synthetic-row" {
		t.Fatalf("archived rows = %v, want the one headless synthetic-row", marks)
	}
	if !marks[0].ArchivedAt.IsZero() || marks[0].UnarchivedAt.IsZero() {
		t.Fatalf("mark = %v, want not archived and an unarchive time", marks[0])
	}
}

func TestArchiveRowRefusesUnknownKindAndEmptyID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openStore(t)
	client := archiveClient(t, st)

	_, err := client.ArchiveRow(ctx, connect.NewRequest(&v1.ArchiveRowRequest{Kind: "pane", Id: "synthetic-pane"}))
	wantArchiveRefusal(t, err, connect.CodeInvalidArgument, `kind: "pane" is not session or headless`)
	_, err = client.ArchiveRow(ctx, connect.NewRequest(&v1.ArchiveRowRequest{Kind: "session"}))
	wantArchiveRefusal(t, err, connect.CodeInvalidArgument, "id: empty")
	_, err = client.UnarchiveRow(ctx, connect.NewRequest(&v1.UnarchiveRowRequest{Kind: "pane", Id: "synthetic-pane"}))
	wantArchiveRefusal(t, err, connect.CodeInvalidArgument, `kind: "pane" is not session or headless`)
	_, err = client.UnarchiveRow(ctx, connect.NewRequest(&v1.UnarchiveRowRequest{Kind: "session"}))
	wantArchiveRefusal(t, err, connect.CodeInvalidArgument, "id: empty")

	if marks := archiveMarksOf(t, path); len(marks) != 0 {
		t.Fatalf("archived rows = %v after refused calls, want none", marks)
	}
}

func TestArchiveRowWithoutStoreIsUnavailable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	client := archiveClient(t, nil)

	_, err := client.ArchiveRow(ctx, connect.NewRequest(&v1.ArchiveRowRequest{Kind: "session", Id: "synthetic-row"}))
	wantArchiveRefusal(t, err, connect.CodeUnavailable, unavailableMessage)
	_, err = client.UnarchiveRow(ctx, connect.NewRequest(&v1.UnarchiveRowRequest{Kind: "session", Id: "synthetic-row"}))
	wantArchiveRefusal(t, err, connect.CodeUnavailable, unavailableMessage)
}

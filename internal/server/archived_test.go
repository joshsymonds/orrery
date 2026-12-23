package server

import (
	"maps"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// archiveDay is one day, the unit the aging tests count in.
const archiveDay = 24 * time.Hour

// Headless session ids of the archive tests, 32 hex digits each as session ids are.
const (
	archiveAgedID    = "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"
	archiveYoungerID = "0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b"
	archiveWaitingID = "0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c0c"
	archiveMarkedID  = "0e0e0e0e0e0e0e0e0e0e0e0e0e0e0e0e"
)

// inboxNow returns the fixed clock the list tests date their rows against.
func inboxNow() time.Time {
	return time.Unix(1_700_000_000, 0)
}

// archiveStorePath returns the path of a store with no rows.
func archiveStorePath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	closeStore(t, openHeadlessStore(t, path))
	return path
}

// closeStore closes s, so that the reads that follow see what it wrote.
func closeStore(t *testing.T, s *store.Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
}

// applyHeadlessAt applies ops to the store at path in one write stamped at at, and closes the store.
func applyHeadlessAt(t *testing.T, path string, at time.Time, ops ...store.EngineOp) {
	t.Helper()
	s := openHeadlessStore(t, path)
	applyHeadless(t, s, at, ops...)
	closeStore(t, s)
}

// archiveRowAt archives the row of kind and id in the store at path at at, and closes the store.
func archiveRowAt(t *testing.T, path, kind, id string, at time.Time) {
	t.Helper()
	s := openHeadlessStore(t, path)
	if err := s.ArchiveRow(t.Context(), kind, id, at); err != nil {
		t.Fatalf("ArchiveRow %s %s: %v", kind, id, err)
	}
	closeStore(t, s)
}

// unarchiveRowAt unarchives the row of kind and id in the store at path at at, and closes the store.
func unarchiveRowAt(t *testing.T, path, kind, id string, at time.Time) {
	t.Helper()
	s := openHeadlessStore(t, path)
	if err := s.UnarchiveRow(t.Context(), kind, id, at); err != nil {
		t.Fatalf("UnarchiveRow %s %s: %v", kind, id, err)
	}
	closeStore(t, s)
}

// archivableRow is a list row with an id and an archived flag.
type archivableRow interface {
	GetId() string
	GetArchived() bool
}

// archivedByID maps the id of each row a list answered to whether the list archived it.
func archivedByID[T archivableRow](rows []T) map[string]bool {
	flags := make(map[string]bool, len(rows))
	for _, row := range rows {
		flags[row.GetId()] = row.GetArchived()
	}
	return flags
}

// expectArchived fails the test unless list gives the archived flags of want, and no other row.
func expectArchived(t *testing.T, list string, got, want map[string]bool) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Fatalf("%s archived = %v, want %v", list, got, want)
	}
}

// listSessionRows calls Sessions.List and returns the rows it answered.
func listSessionRows(t *testing.T, client orreryv1connect.SessionsClient) []*orreryv1.Session {
	t.Helper()
	resp, err := client.List(t.Context(), connect.NewRequest(&orreryv1.ListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return resp.Msg.GetSessions()
}

// listHeadlessRows calls Sessions.ListHeadless and returns the rows it answered.
func listHeadlessRows(t *testing.T, client orreryv1connect.SessionsClient) []*orreryv1.HeadlessSession {
	t.Helper()
	resp, err := client.ListHeadless(t.Context(), connect.NewRequest(&orreryv1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatalf("ListHeadless: %v", err)
	}
	return resp.Msg.GetSessions()
}

// TestAutoArchiveStoppedHeadlessAfterOneDay expects a stopped session unchanged one day to list archived, and one
// changed a second later to list unarchived. A waiting session unchanged 13 days lists archived: the seven-day floor
// ages it, though its state has no rule of its own.
func TestAutoArchiveStoppedHeadlessAfterOneDay(t *testing.T) {
	t.Parallel()
	storePath := archiveStorePath(t)
	now := inboxNow()
	applyHeadlessAt(t, storePath, now.Add(-archiveDay),
		store.EngineAdd{ID: archiveAgedID, Dir: "/work/aged", State: "stopped"})
	applyHeadlessAt(t, storePath, now.Add(-archiveDay+time.Second),
		store.EngineAdd{ID: archiveYoungerID, Dir: "/work/younger", State: "stopped"})
	applyHeadlessAt(t, storePath, now.Add(-13*archiveDay),
		store.EngineAdd{ID: archiveWaitingID, Dir: "/work/waiting", State: "waiting"})
	sessions := sessionsClientAt(t, store.NewReader(storePath), inboxNow)
	expectArchived(t, "ListHeadless", archivedByID(listHeadlessRows(t, sessions)), map[string]bool{
		archiveAgedID:    true,
		archiveYoungerID: false,
		archiveWaitingID: true,
	})
}

func TestArchiveRowsMarkedRowsStayListedAndReadArchived(t *testing.T) {
	t.Parallel()
	storePath := filepath.Join(t.TempDir(), "orrery.db")
	writeStore(t, storePath)
	now := inboxNow()
	applyHeadlessAt(t, storePath, now.Add(-time.Hour),
		store.EngineAdd{ID: archiveMarkedID, Dir: "/work/marked", State: "waiting"})
	sessions := sessionsClientAt(t, store.NewReader(storePath), inboxNow)

	archiveRowAt(t, storePath, archiveKindSession, "orrery-1", now)
	archiveRowAt(t, storePath, archiveKindHeadless, archiveMarkedID, now)
	expectArchived(t, "Sessions.List", archivedByID(listSessionRows(t, sessions)), map[string]bool{
		"orrery-1": true,
		"orrery-2": false,
		"orrery-3": false,
	})
	expectArchived(t, "ListHeadless", archivedByID(listHeadlessRows(t, sessions)),
		map[string]bool{archiveMarkedID: true})

	unarchiveRowAt(t, storePath, archiveKindSession, "orrery-1", now)
	unarchiveRowAt(t, storePath, archiveKindHeadless, archiveMarkedID, now)
	expectArchived(t, "Sessions.List after the unarchive", archivedByID(listSessionRows(t, sessions)),
		map[string]bool{"orrery-1": false, "orrery-2": false, "orrery-3": false})
	expectArchived(t, "ListHeadless after the unarchive", archivedByID(listHeadlessRows(t, sessions)),
		map[string]bool{archiveMarkedID: false})
}

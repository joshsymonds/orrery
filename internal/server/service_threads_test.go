package server

import (
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDiscoverShippersOnlyForActiveProjects(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "private")
	db := openHeadlessStore(t, path)
	defer db.Close()
	project := t.TempDir()
	applyHeadless(
		t,
		db,
		time.Now().Add(-2*store.EventRetention),
		store.EngineAdd{ID: headlessOldID, Dir: project, Host: "local", State: "done"},
	)
	controller := delivery.New(db, nil, t.TempDir(), "local", slog.New(slog.DiscardHandler), nil)
	_, h := newSessionsHandler(
		store.NewReader(path),
		"",
		time.Now,
		nil,
		controller,
		newChangeHub(nil, nil),
		nil,
		time.Minute,
		time.Minute,
		nil,
	)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	client := orreryv1connect.NewSessionsClient(srv.Client(), srv.URL)
	if rows := listHeadlessRows(t, client); len(rows) != 1 || rows[0].ServiceRole != "scheduler" {
		t.Fatalf("stale conversation left a project in the inbox: %v", rows)
	}
	now := time.Now()
	applyHeadless(t, db, now,
		store.EngineAdd{ID: headlessAlphaID, Dir: project, Host: "local", State: "done"},
		store.EngineAdd{ID: headlessBetaID, Dir: t.TempDir(), Host: "local", State: "stopped"},
	)
	rows := listHeadlessRows(t, client)
	if len(rows) != 4 || rows[1].ServiceRole != "shipper" || rows[1].Dir != project ||
		rows[1].RepositoryId != rows[2].RepositoryId || !rows[3].Ended {
		t.Fatalf("want one Shipper beside the open conversation: %v", rows)
	}
	if err := db.ArchiveRow(t.Context(), archiveKindHeadless, headlessAlphaID, now); err != nil {
		t.Fatal(err)
	}
	hidden := listHeadlessRows(t, client)
	if len(hidden) != 3 || !hidden[1].Archived || hidden[1].RepositoryId != rows[1].RepositoryId {
		t.Fatalf("archived conversation should keep its identity without listing a Shipper: %v", hidden)
	}
	if err := db.UnarchiveRow(t.Context(), archiveKindHeadless, headlessAlphaID, now); err != nil {
		t.Fatal(err)
	}
	if restored := listHeadlessRows(t, client); len(restored) != 4 || restored[1].Id != rows[1].Id {
		t.Fatalf("unarchiving should restore the same Shipper: %v", restored)
	}
}

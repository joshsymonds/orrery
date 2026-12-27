package server

import (
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDiscoverServiceThreadsWithoutRecentSessions(t *testing.T) {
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
	res, err := client.ListHeadless(t.Context(), connect.NewRequest(&v1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	rows := res.Msg.Sessions
	if len(rows) != 2 || rows[0].Label != "Scheduler" || rows[1].Label != "Shipper" || rows[1].Dir != project {
		t.Fatalf("want fleet Scheduler and unconfigured project Shipper without reviving stale session, got %v", rows)
	}
}

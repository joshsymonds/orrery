package server

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// servedStarts returns the started time each row serves through client, by id: each pane row of Sessions.List and
// each headless row of ListHeadless.
func servedStarts(t *testing.T, client orreryv1connect.SessionsClient) map[string]int64 {
	t.Helper()
	resp, err := client.List(t.Context(), connect.NewRequest(&orreryv1.ListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	starts := map[string]int64{}
	for _, row := range resp.Msg.GetSessions() {
		starts[row.GetId()] = row.GetStarted()
	}
	for _, row := range listHeadlessRows(t, client) {
		starts[row.GetId()] = row.GetStarted()
	}
	return starts
}

func TestInboxOrderHoldsServedStarts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	paneAt := epicsNow()
	engineAt := paneAt.Add(time.Hour)
	serveAt := paneAt.Add(3 * time.Hour)
	serveClock := func() time.Time { return serveAt }

	s := openHeadlessStore(t, path)
	if err := s.SyncPane(ctx, "-L a", store.Pane{
		ID: "orrery-1", Pane: "%1", Fields: store.Fields{State: "working"},
	}, paneAt); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	applyHeadless(t, s, engineAt, store.EngineAdd{ID: headlessAlphaID, Dir: "/work/alpha", State: "working"})
	closeStore(t, s)

	want := map[string]int64{"orrery-1": paneAt.Unix(), headlessAlphaID: engineAt.Unix()}
	client := sessionsClientAt(t, store.NewReader(path), serveClock)
	if got := servedStarts(t, client); !reflect.DeepEqual(got, want) {
		t.Fatalf("served starts: got %v, want %v", got, want)
	}

	// State changes to both rows, later, leave their starts where they were.
	changeAt := paneAt.Add(2 * time.Hour)
	s = openHeadlessStore(t, path)
	if err := s.SyncPane(ctx, "-L a", store.Pane{
		ID: "orrery-1", Pane: "%1", Fields: store.Fields{State: "waiting"},
	}, changeAt); err != nil {
		t.Fatalf("SyncPane waiting: %v", err)
	}
	applyHeadless(t, s, changeAt, store.EngineSet{ID: headlessAlphaID, Changes: store.EngineChanges{
		State: optionalString("waiting"),
	}})
	closeStore(t, s)

	if got := servedStarts(t, client); !reflect.DeepEqual(got, want) {
		t.Fatalf("served starts after state changes: got %v, want %v", got, want)
	}
	fresh := sessionsClientAt(t, store.NewReader(path), serveClock)
	if got := servedStarts(t, fresh); !reflect.DeepEqual(got, want) {
		t.Fatalf("served starts by a fresh handler: got %v, want %v", got, want)
	}
}

func TestInboxOrderHoldsEpicCreated(t *testing.T) {
	t.Parallel()
	firstCreated := epicsAgo(3 * time.Hour)
	secondCreated := epicsAgo(30 * 24 * time.Hour)
	stored := &epicStoreFake{stored: []*enginev1.StoredEpic{
		{Contract: &enginev1.EpicContract{Id: "repoa/first"}, Phase: "accepted",
			Created: firstCreated, Changed: epicsAgo(time.Minute)},
		{Contract: &enginev1.EpicContract{Id: "repoa/second"}, Phase: "accepted",
			Created: secondCreated, Changed: epicsAgo(time.Hour)},
	}}
	client := epicStoreServe(t, &epicsFake{}, stored)

	got := map[string]int64{}
	for _, epic := range epicsList(t, client) {
		got[epic.GetId()] = epic.GetCreated()
	}
	want := map[string]int64{"repoa/first": firstCreated, "repoa/second": secondCreated}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("created by epic: got %v, want %v", got, want)
	}
}

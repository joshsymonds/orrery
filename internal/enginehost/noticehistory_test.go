package enginehost

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// secondsPerDay is a day in unix seconds, the unit the history's times are counted in.
const secondsPerDay = 24 * 60 * 60

// noticeNow is the clock the notice tests read. It is a fixed time, never the real clock, and its seconds are 1700000456.
func noticeNow() time.Time {
	return time.Unix(1700000456, 900000000)
}

// openHistoryStore seeds the store at path with the migrated image and opens it. The caller closes it.
func openHistoryStore(t *testing.T, path string) *store.Store {
	t.Helper()
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	return st
}

// historyRouter returns a router that raises each notice in an alert inbox on st. Its clock is noticeNow, and its timers
// and store-call bounds never fire, so each read and write lands however long it takes. The router routes no notice
// here, so only its Seen reaches the inbox. The caller closes it.
func historyRouter(t *testing.T, st *store.Store) *route.Router {
	t.Helper()
	inbox := newNotifyInbox(t, st, noticeNow).inbox
	router := route.New(route.Config{
		Now:        noticeNow,
		After:      storeBoundNeverFires,
		StoreAfter: storeBoundNeverFires,
		Desk:       absentDesk{},
		Log:        &fakeRouteLog{},
		Inbox:      inbox,
	})
	t.Cleanup(router.Close)
	return router
}

// seedNoticeHistory records the notice history the tests read into st, as the alerts an inbox raises, before any router
// is attached. Its times are set from noticeNow: one alert 15 days before it, outside the 14-day window, and four alerts
// within the window under keys of each kind, one of which opens a block. The alerts are recorded out of time order.
func seedNoticeHistory(t *testing.T, st *store.Store) {
	t.Helper()
	now := noticeNow().Unix()
	rows := []store.AlertRow{
		{
			ID: "n-synthetic-old", Key: store.NoticeHistoryKey{Pane: "%1"},
			State: "done", Title: "synthetic old title", Body: "synthetic old body",
			Time: now - 15*secondsPerDay,
		},
		{
			ID: "n-synthetic-epic", Key: store.NoticeHistoryKey{Epic: "synthetic-epic"},
			State: "waiting", Title: "synthetic epic title", Body: "synthetic epic body",
			Block: "release_step", BlockRef: "2", Time: now - secondsPerDay,
		},
		{
			ID: "n-synthetic-pane", Key: store.NoticeHistoryKey{Pane: "%3"},
			State: "waiting", Title: "synthetic pane title", Body: "synthetic pane body",
			Block: "question", BlockRef: "Q3", Time: now - 3600,
		},
		{
			ID: "n-synthetic-keyed", Key: store.NoticeHistoryKey{Alert: "synthetic-alert"},
			State: "waiting", Title: "synthetic alert title", Body: "synthetic alert body",
			Time: now - 13*secondsPerDay,
		},
		{
			ID: "n-synthetic-session", Key: store.NoticeHistoryKey{Session: "0123456789abcdef0123456789abcdef"},
			State: "done", Title: "synthetic session title", Body: "synthetic session body",
			Time: now - 7200,
		},
	}
	for _, row := range rows {
		if _, err := st.RecordAlert(t.Context(), row); err != nil {
			t.Fatalf("RecordAlert of %+v: %v", row.Key, err)
		}
	}
}

// historyWindowOf returns the rows st holds timed within the 14 days before noticeNow, newest first, with their ids left
// out, since a test names rows by what they say.
func historyWindowOf(t *testing.T, st *store.Store) []store.NoticeHistoryRow {
	t.Helper()
	rows, err := st.NoticeHistory(t.Context(), noticeNow().Add(-store.EventRetention).Unix())
	if err != nil {
		t.Fatalf("NoticeHistory: %v", err)
	}
	for i := range rows {
		rows[i].ID = 0
	}
	return rows
}

// wantHistoryWindow returns the rows historyWindowOf holds for the history seedNoticeHistory records: the four within
// the window, newest first, each with the read mark read reports for its key.
func wantHistoryWindow(read func(store.NoticeHistoryKey) bool) []store.NoticeHistoryRow {
	now := noticeNow().Unix()
	rows := []store.NoticeHistoryRow{
		{
			Key:   store.NoticeHistoryKey{Pane: "%3"},
			State: "waiting", Title: "synthetic pane title", Body: "synthetic pane body",
			Block: "question", BlockRef: "Q3", Time: now - 3600,
		},
		{
			Key:   store.NoticeHistoryKey{Session: "0123456789abcdef0123456789abcdef"},
			State: "done", Title: "synthetic session title", Body: "synthetic session body",
			Time: now - 7200,
		},
		{
			Key:   store.NoticeHistoryKey{Epic: "synthetic-epic"},
			State: "waiting", Title: "synthetic epic title", Body: "synthetic epic body",
			Block: "release_step", BlockRef: "2", Time: now - secondsPerDay,
		},
		{
			Key:   store.NoticeHistoryKey{Alert: "synthetic-alert"},
			State: "waiting", Title: "synthetic alert title", Body: "synthetic alert body",
			Time: now - 13*secondsPerDay,
		},
	}
	for i := range rows {
		rows[i].Read = read(rows[i].Key)
	}
	return rows
}

// noRowRead is the read mark of a history with no row read.
func noRowRead(store.NoticeHistoryKey) bool { return false }

// onlyRowsOf returns the read mark of a history whose rows under key alone are read.
func onlyRowsOf(key store.NoticeHistoryKey) func(store.NoticeHistoryKey) bool {
	return func(k store.NoticeHistoryKey) bool { return k == key }
}

func TestNoticeHistoryListReturnsWindowNewestFirst(t *testing.T) {
	t.Parallel()
	st := openHistoryStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	seedNoticeHistory(t, st)

	got := historyWindowOf(t, st)
	want := wantHistoryWindow(noRowRead)
	if !slices.Equal(got, want) {
		t.Fatalf("history window = %+v, want %+v", got, want)
	}
}

func TestNoticeHistorySeenMarksKeyRead(t *testing.T) {
	t.Parallel()
	st := openHistoryStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	seedNoticeHistory(t, st)
	router := historyRouter(t, st)
	paneKey := store.NoticeHistoryKey{Pane: "%3"}

	router.Seen(t.Context(), notice.Key(paneKey), noticeNow().Unix())

	got := historyWindowOf(t, st)
	want := wantHistoryWindow(onlyRowsOf(paneKey))
	if !slices.Equal(got, want) {
		t.Fatalf("history window after Seen = %+v, want %+v", got, want)
	}
}

func TestNoticeHistorySurvivesRouterRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	first := openHistoryStore(t, path)
	seedNoticeHistory(t, first)
	router := historyRouter(t, first)
	paneKey := store.NoticeHistoryKey{Pane: "%3"}
	router.Seen(t.Context(), notice.Key(paneKey), noticeNow().Unix())
	router.Close()
	if err := first.Close(); err != nil {
		t.Fatalf("close store before the restart: %v", err)
	}

	second, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("reopen store after the restart: %v", err)
	}
	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Errorf("close reopened store: %v", err)
		}
	})

	got := historyWindowOf(t, second)
	want := wantHistoryWindow(onlyRowsOf(paneKey))
	if !slices.Equal(got, want) {
		t.Fatalf("history window after the restart = %+v, want %+v", got, want)
	}
}

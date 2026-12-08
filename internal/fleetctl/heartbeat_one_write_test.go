package fleetctl_test

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Synthetic tmux servers of the one-write tests. The default server is "", as hostPane gives it.
const (
	oneWriteSecondServer = "synthetic-second-server"
	oneWriteGoneServer   = "synthetic-gone-server"
)

// oneWriteRow is one pane row a test reads back: the tmux server it runs on, its tmux pane and its state.
type oneWriteRow struct {
	Server, Pane, State string
}

// openCountingKeeperStore seeds a store at a temporary path, opens it with its calls counted, and closes it when the test
// ends. It returns the store, its path and its Counter.
func openCountingKeeperStore(t *testing.T) (*store.Store, string, *storetest.Counter) {
	t.Helper()
	option, counter := storetest.Counting()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync(), option)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})
	return st, path, counter
}

// oneWriteRows returns the pane rows stored under keeperHost, by orrery id, read from the store file at path.
func oneWriteRows(t *testing.T, path string) map[string]oneWriteRow {
	t.Helper()
	rows := make(map[string]oneWriteRow)
	for _, row := range storedRows(t, path) {
		rows[row.ID] = oneWriteRow{Server: row.Server, Pane: row.Pane, State: row.Fields.State}
	}
	return rows
}

// TestHeartbeatOneWriteStoresReportAndListing checks that a heartbeat naming two servers, while the host still has a
// third stored server it no longer names, makes exactly one write. After it the report is stored, each named server's
// rows hold its panes of the listing, and the rows of the third server are removed.
func TestHeartbeatOneWriteStoresReportAndListing(t *testing.T) {
	t.Parallel()
	st, path, counter := openCountingKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})
	mustReport(t, keeper, heartbeatReport(
		hostPane("", "%1", "synthetic-a", "working"),
		hostPane(oneWriteSecondServer, "%2", "synthetic-b", "working"),
		hostPane(oneWriteGoneServer, "%3", "synthetic-c", "working"),
	))

	clock.now = clock.now.Add(time.Minute)
	before := len(counter.Writes())
	next := heartbeatReport(
		hostPane("", "%1", "synthetic-a", "waiting"),
		hostPane(oneWriteSecondServer, "%2", "synthetic-b", "done"),
	)
	mustReport(t, keeper, next)

	writes := counter.Writes()[before:]
	if len(writes) != 1 || !writes[0].Write {
		t.Fatalf("writes of one heartbeat = %d, want exactly one write transaction", len(writes))
	}
	if !slices.Contains(writes[0].Queries, "UpsertHostReport") {
		t.Errorf("the write ran %v, want it to store the report", writes[0].Queries)
	}

	report, stored := storedHeartbeat(t, st)
	if !proto.Equal(stored, next.GetHeartbeat()) {
		t.Errorf("stored heartbeat = %v, want the one reported %v", stored, next.GetHeartbeat())
	}
	if !report.Heard.Equal(clock.now) {
		t.Errorf("heard = %v, want the controller's clock %v", report.Heard, clock.now)
	}
	want := map[string]oneWriteRow{
		"synthetic-a": {Server: "", Pane: "%1", State: "waiting"},
		"synthetic-b": {Server: oneWriteSecondServer, Pane: "%2", State: "done"},
	}
	if got := oneWriteRows(t, path); !maps.Equal(got, want) {
		t.Errorf("stored rows = %v, want %v: each named server holds its panes and the third server's are removed",
			got, want)
	}
}

// TestHeartbeatOneWriteFailedSyncRollsBack checks that one server's failed sync rolls back the whole write of its
// heartbeat: the report and the rows of the servers synced before it keep the values they had. The failing statement
// is the insert of a new pane's row on the second server, which runs after the default server's sync has changed a row.
// Report returns the failure, and the next heartbeat stores all of it.
func TestHeartbeatOneWriteFailedSyncRollsBack(t *testing.T) {
	t.Parallel()
	st, path, counter := openCountingKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})
	first := heartbeatReport(
		hostPane("", "%1", "synthetic-a", "working"),
		hostPane(oneWriteGoneServer, "%3", "synthetic-c", "working"),
	)
	mustReport(t, keeper, first)
	firstReport, _ := storedHeartbeat(t, st)
	firstRows := oneWriteRows(t, path)

	failure := errors.New("synthetic insert failure")
	counter.FailStatement(func(query string) bool { return query == "InsertSession" }, failure)
	clock.now = clock.now.Add(time.Minute)
	second := heartbeatReport(
		hostPane("", "%1", "synthetic-a", "waiting"),
		hostPane(oneWriteSecondServer, "%2", "synthetic-b", "working"),
	)
	if _, err := keeper.Report(t.Context(), keeperHost, second); !errors.Is(err, failure) {
		t.Fatalf("Report = %v, want the failed statement's error", err)
	}

	report, stored := storedHeartbeat(t, st)
	if !proto.Equal(stored, first.GetHeartbeat()) || !report.Heard.Equal(firstReport.Heard) {
		t.Errorf("after the failed write the stored heartbeat = %v heard %v, want the first one heard %v",
			stored, report.Heard, firstReport.Heard)
	}
	if got := oneWriteRows(t, path); !maps.Equal(got, firstRows) {
		t.Errorf("after the failed write the stored rows = %v, want the first heartbeat's %v", got, firstRows)
	}

	mustReport(t, keeper, second)
	report, stored = storedHeartbeat(t, st)
	if !proto.Equal(stored, second.GetHeartbeat()) || !report.Heard.Equal(clock.now) {
		t.Errorf("after the next heartbeat the stored heartbeat = %v heard %v, want the second one heard %v",
			stored, report.Heard, clock.now)
	}
	want := map[string]oneWriteRow{
		"synthetic-a": {Server: "", Pane: "%1", State: "waiting"},
		"synthetic-b": {Server: oneWriteSecondServer, Pane: "%2", State: "working"},
	}
	if got := oneWriteRows(t, path); !maps.Equal(got, want) {
		t.Errorf("after the next heartbeat the stored rows = %v, want %v", got, want)
	}
}

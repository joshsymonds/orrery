package fleetctl_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Synthetic host, pane and time values. The clock is fake, so no test reads a real one.
const (
	keeperHost  = "synthetic-host-b"
	keeperStart = int64(1_700_000_000)
)

// fakeClock is the controller's clock in a test. It reads now, which the test sets.
type fakeClock struct {
	now time.Time
}

// Now returns the clock's time.
func (c *fakeClock) Now() time.Time { return c.now }

// keeperEvent is one call of a test Keeper's Transitions.
type keeperEvent struct {
	host  string
	event node.PaneEvent
}

// openKeeperStore seeds a store at a temporary path, opens it, and closes it when the test ends. It returns the store
// and its path.
func openKeeperStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})
	return st, path
}

// hostPane returns the HostPane of tmux pane on server, with orrery id id and state state. The pane is in session
// synthetic-session.
func hostPane(server, pane, id, state string) *fleetv1.HostPane {
	return &fleetv1.HostPane{
		Server: server,
		Pane:   &orreryv1.Pane{Id: pane, OrreryId: id, State: state, Session: "synthetic-session"},
	}
}

// heartbeatReport returns a report of a heartbeat whose listing is panes.
func heartbeatReport(panes ...*fleetv1.HostPane) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Panes: panes, Protocol: fleetctl.ProtocolVersion},
	}}
}

// paneReportRequest returns a report of pane, with transition when it is not nil.
func paneReportRequest(pane *fleetv1.HostPane, transition *fleetv1.PaneTransition) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Pane{
		Pane: &fleetv1.PaneReport{Pane: pane, Transition: transition},
	}}
}

// mustReport sends req from keeperHost to keeper, and fails the test when the report is refused.
func mustReport(t *testing.T, keeper *fleetctl.Keeper, req *fleetv1.ReportRequest) {
	t.Helper()
	if _, err := keeper.Report(t.Context(), keeperHost, req); err != nil {
		t.Fatalf("Report: %v", err)
	}
}

// storedHeartbeat returns the report stored last for keeperHost in st, and its heartbeat unmarshaled. It fails the test
// when none is stored.
func storedHeartbeat(t *testing.T, st *store.Store) (store.HostReport, *fleetv1.Heartbeat) {
	t.Helper()
	report, ok, err := st.HostReport(t.Context(), keeperHost)
	if err != nil {
		t.Fatalf("HostReport: %v", err)
	}
	if !ok {
		t.Fatalf("no heartbeat stored for %s", keeperHost)
	}
	hb := &fleetv1.Heartbeat{}
	if err := proto.Unmarshal(report.Heartbeat, hb); err != nil {
		t.Fatalf("unmarshal the stored heartbeat: %v", err)
	}
	return report, hb
}

// storedRows returns the pane rows stored under keeperHost, read from the store file at path.
func storedRows(t *testing.T, path string) []store.Session {
	t.Helper()
	rows, err := store.NewReader(path).HostPanes(t.Context(), keeperHost)
	if err != nil {
		t.Fatalf("read the panes of %s: %v", keeperHost, err)
	}
	return rows
}

// hostPanesEqual reports whether x and y are equal messages.
func hostPanesEqual(x, y *fleetv1.HostPane) bool { return proto.Equal(x, y) }

// TestHostReportsKeeperStoresHeardOnItsClock checks that a heartbeat is stored as the host's latest, heard at the
// controller's clock, and that a later heartbeat replaces it and renews heard at the clock's later time.
func TestHostReportsKeeperStoresHeardOnItsClock(t *testing.T) {
	t.Parallel()
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})

	first := heartbeatReport(hostPane("", "%1", "synthetic-a", "working"))
	mustReport(t, keeper, first)
	report, stored := storedHeartbeat(t, st)
	if !report.Heard.Equal(clock.now) {
		t.Errorf("heard = %v, want the controller's clock %v", report.Heard, clock.now)
	}
	if !proto.Equal(stored, first.GetHeartbeat()) {
		t.Errorf("stored heartbeat = %v, want the one reported %v", stored, first.GetHeartbeat())
	}

	clock.now = clock.now.Add(time.Minute)
	mustReport(t, keeper, heartbeatReport())
	report, _ = storedHeartbeat(t, st)
	if !report.Heard.Equal(clock.now) {
		t.Errorf("heard after the next heartbeat = %v, want the controller's later clock %v", report.Heard, clock.now)
	}
}

// TestHostReportsPaneReportUpdatesListing checks that a pane report replaces that pane, by orrery id, in the stored
// heartbeat's listing and leaves the other panes as they were, renews heard, stores the pane's row, and passes a
// transition to Config.Transitions once. A pane the listing does not hold is added to it.
func TestHostReportsPaneReportUpdatesListing(t *testing.T) {
	t.Parallel()
	st, path := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	var events []keeperEvent
	keeper := fleetctl.New(fleetctl.Config{
		Store: st,
		Now:   clock.Now,
		Transitions: func(host string, event node.PaneEvent) {
			events = append(events, keeperEvent{host: host, event: event})
		},
	})
	first := hostPane("", "%1", "synthetic-a", "working")
	second := hostPane("", "%2", "synthetic-b", "working")
	mustReport(t, keeper, heartbeatReport(first, second))

	clock.now = clock.now.Add(time.Minute)
	waiting := hostPane("", "%1", "synthetic-a", "waiting")
	transition := &fleetv1.PaneTransition{
		FromState: fleetv1.PaneState_PANE_STATE_WORKING,
		ToState:   fleetv1.PaneState_PANE_STATE_WAITING,
		Cwd:       "/synthetic/project",
	}
	mustReport(t, keeper, paneReportRequest(waiting, transition))

	report, listing := storedHeartbeat(t, st)
	if !report.Heard.Equal(clock.now) {
		t.Errorf("heard = %v, want the controller's clock %v", report.Heard, clock.now)
	}
	if want := []*fleetv1.HostPane{waiting, second}; !slices.EqualFunc(listing.GetPanes(), want, hostPanesEqual) {
		t.Errorf("listing = %v, want %v: the reported pane replaces its entry", listing.GetPanes(), want)
	}
	rows := storedRows(t, path)
	if len(rows) != 2 || !slices.ContainsFunc(rows, func(row store.Session) bool {
		return row.Pane == "%1" && row.ID == "synthetic-a" && row.Fields.State == "waiting"
	}) {
		t.Errorf("stored panes = %+v, want %%1 waiting under synthetic-a", rows)
	}
	if len(events) != 1 || events[0].host != keeperHost || events[0].event.Pane.ID != "synthetic-a" ||
		events[0].event.Transition.From != "working" || events[0].event.Transition.To != "waiting" {
		t.Fatalf("transitions = %+v, want one waiting transition of synthetic-a", events)
	}

	added := hostPane("", "%3", "synthetic-c", "working")
	mustReport(t, keeper, paneReportRequest(added, nil))
	_, listing = storedHeartbeat(t, st)
	want := []*fleetv1.HostPane{waiting, second, added}
	if !slices.EqualFunc(listing.GetPanes(), want, hostPanesEqual) {
		t.Errorf("listing after a new pane = %v, want %v: the pane is added", listing.GetPanes(), want)
	}
	if len(events) != 1 {
		t.Errorf("transitions after a pane with none = %d, want still 1", len(events))
	}
}

// TestHostReportsPaneReportSupersedesUnmintedEntry checks that a pane report replaces the entry of its tmux pane that a
// heartbeat listed before the node minted the pane's orrery id, so PaneSnapshot reads the reported pane. A node's
// heartbeat lists every pane of its tmux server, a new pane with no orrery id and no server among them, and the pane's
// first update then mints its id. The pane's waiting notice reads its question through PaneSnapshot, which an unminted
// entry left first in the listing would answer with no state and no question.
func TestHostReportsPaneReportSupersedesUnmintedEntry(t *testing.T) {
	t.Parallel()
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})
	first := hostPane("-L synthetic-server", "%1", "synthetic-a", "done")
	unminted := hostPane("", "%2", "", "")
	mustReport(t, keeper, heartbeatReport(first, unminted))

	clock.now = clock.now.Add(time.Second)
	waiting := hostPane("-L synthetic-server", "%2", "synthetic-b", "waiting")
	waiting.Pane.Question = `{"tool":"synthetic-tool"}`
	mustReport(t, keeper, paneReportRequest(waiting, &fleetv1.PaneTransition{
		FromState: fleetv1.PaneState_PANE_STATE_WORKING,
		ToState:   fleetv1.PaneState_PANE_STATE_WAITING,
	}))

	snapshot, ok, err := keeper.PaneSnapshot(t.Context(), keeperHost, "%2")
	if err != nil || !ok {
		t.Fatalf("PaneSnapshot(%%2) = ok %v, err %v; want the reported pane", ok, err)
	}
	if snapshot.ID != "synthetic-b" || snapshot.Fields.State != "waiting" ||
		snapshot.Fields.Question != waiting.GetPane().GetQuestion() {
		t.Errorf("PaneSnapshot(%%2) = id %q, state %q, question %q; want synthetic-b waiting with %q",
			snapshot.ID, snapshot.Fields.State, snapshot.Fields.Question, waiting.GetPane().GetQuestion())
	}
	_, listing := storedHeartbeat(t, st)
	if want := []*fleetv1.HostPane{first, waiting}; !slices.EqualFunc(listing.GetPanes(), want, hostPanesEqual) {
		t.Errorf("listing = %v, want %v: the reported pane replaces its unminted entry", listing.GetPanes(), want)
	}
}

// TestHostReportsHeartbeatSyncsListing checks that a heartbeat stores the rows of each server its listing names, and
// that a later heartbeat which no longer names a server syncs that server empty, so its rows are removed, while the
// rows of the server it still names stay.
func TestHostReportsHeartbeatSyncsListing(t *testing.T) {
	t.Parallel()
	st, path := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})
	kept := hostPane("", "%1", "synthetic-a", "working")
	gone := hostPane("synthetic-server", "%2", "synthetic-b", "working")
	mustReport(t, keeper, heartbeatReport(kept, gone))

	ids := make(map[string]string)
	for _, row := range storedRows(t, path) {
		ids[row.ID] = row.Server
	}
	if len(ids) != 2 || ids["synthetic-a"] != "" || ids["synthetic-b"] != "synthetic-server" {
		t.Fatalf("stored rows by id = %v, want synthetic-a on the default server and synthetic-b on synthetic-server",
			ids)
	}

	mustReport(t, keeper, heartbeatReport(kept))
	rows := storedRows(t, path)
	if len(rows) != 1 || rows[0].ID != "synthetic-a" {
		t.Errorf("stored rows after the next heartbeat = %+v, want only synthetic-a", rows)
	}
}

// TestHostReportsPaneReportBeforeHeartbeatKeepsTakeReady checks that a host which has sent a pane report and no heartbeat is
// ready: its Take is ready, and a Call queued for it is sent on that Take at once, with no heartbeat. The pane report comes
// before the Take, and after it. The test waits only on signals: the hook that OnReady sets, the Take's send, and the Call's
// answer.
func TestHostReportsPaneReportBeforeHeartbeatKeepsTakeReady(t *testing.T) {
	t.Parallel()
	pane := paneReportRequest(hostPane("", "%1", "synthetic-a", "working"), nil)
	// callOnTake queues a sessions Call for paneHost, sends it on the open Take, and checks the host is ready when it is sent.
	callOnTake := func(t *testing.T, rig *paneRig, works <-chan *fleetv1.Work) {
		t.Helper()
		answers := startCallHost(t.Context(), rig.keeper, sessionsWork())
		sent := <-works
		if sent.GetSessions() == nil {
			t.Fatalf("sent %v, want the sessions Call", sent)
		}
		if ready, _ := rig.keeper.Ready(paneHost); !ready {
			t.Fatalf("host %s is not ready after its Take sent a Call", paneHost)
		}
		reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: sent.GetId(), Ok: true}))
		if answer := <-answers; answer.err != nil {
			t.Fatalf("CallHost: %v", answer.err)
		}
	}

	t.Run("pane_report_then_take", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		readies := make(chan string, 8)
		rig.keeper.OnReady(func(host string) { readies <- host })
		reportFrom(t, rig.keeper, pane)
		ctx, cancel := context.WithCancel(t.Context())
		works, done := runTake(ctx, rig.keeper)
		<-readies
		callOnTake(t, rig, works)
		endTake(t, cancel, done)
	})

	t.Run("take_then_pane_report", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		readies := make(chan string, 8)
		rig.keeper.OnReady(func(host string) { readies <- host })
		ctx, cancel := context.WithCancel(t.Context())
		works, done := runTake(ctx, rig.keeper)
		<-readies
		reportFrom(t, rig.keeper, pane)
		if ready, _ := rig.keeper.Ready(paneHost); !ready {
			t.Fatalf("host %s is not ready after a pane report with no heartbeat", paneHost)
		}
		callOnTake(t, rig, works)
		endTake(t, cancel, done)
	})
}

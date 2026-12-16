package fleetagent_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// testHost is the orrery name of the host the tests report for, and testBuild is the build it reports.
const (
	testHost  = "node-a"
	testBuild = "0123456789abcdef0123456789abcdef01234567"
)

// fakePanes is the host's HostPanes. Handler serves Panes.List with the panes the test lists, Watch sends events in
// order and then waits for ctx to end, and delivered is closed once every event has been sent.
type fakePanes struct {
	handler   http.Handler
	events    []node.PaneEvent
	delivered chan struct{}
	pending   <-chan node.PaneEvent
}

// Handler returns the handler that serves the test's Panes.List.
func (p *fakePanes) Handler() http.Handler {
	return p.handler
}

// Watch sends each event in order, closes delivered, then forwards pending events until ctx ends.
func (p *fakePanes) Watch(ctx context.Context, send func(node.PaneEvent) error) error {
	for _, event := range p.events {
		if err := send(event); err != nil {
			return err
		}
	}
	close(p.delivered)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event := <-p.pending:
			if err := send(event); err != nil {
				return err
			}
		}
	}
}

// DeclinePane is not served by the agent's reports, so it fails.
func (p *fakePanes) DeclinePane(context.Context, string, string) error {
	return errors.New("fleetagent test: DeclinePane is not served")
}

// newFakePanes returns a host that lists panes, and whose watch sends events.
func newFakePanes(listed []*orreryv1.Pane, events ...node.PaneEvent) *fakePanes {
	return &fakePanes{handler: panesHandler(listed), events: events, delivered: make(chan struct{})}
}

// panesHandler returns the handler that answers Panes.List with listed.
func panesHandler(listed []*orreryv1.Pane) http.Handler {
	list := connect.NewUnaryHandler(orreryv1connect.PanesListProcedure,
		func(context.Context, *connect.Request[orreryv1.PanesListRequest]) (
			*connect.Response[orreryv1.PanesListResponse], error,
		) {
			return connect.NewResponse(&orreryv1.PanesListResponse{Panes: listed}), nil
		})
	mux := http.NewServeMux()
	mux.Handle(orreryv1connect.PanesListProcedure, list)
	return mux
}

// fakeFleet is the controller's Fleet service as the reporter calls it. Report hands each request to reports.
type fakeFleet struct {
	reports chan *fleetv1.ReportRequest
}

// newFakeFleet returns a fakeFleet with room for the reports a test sends.
func newFakeFleet() *fakeFleet {
	return &fakeFleet{reports: make(chan *fleetv1.ReportRequest, 16)}
}

// Take is not served by the reporter's fleet, so it fails.
func (f *fakeFleet) Take(context.Context, *connect.Request[fleetv1.TakeRequest]) (
	*connect.ServerStreamForClient[fleetv1.TakeResponse], error,
) {
	return nil, errors.New("fleetagent test: Take is not served")
}

// Report records the request, and answers success.
func (f *fakeFleet) Report(_ context.Context, req *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	f.reports <- req.Msg
	return connect.NewResponse(&fleetv1.ReportResponse{}), nil
}

// ReportSeen is not served by the reporter's fleet, so it fails.
func (f *fakeFleet) ReportSeen(context.Context, *connect.Request[fleetv1.ReportSeenRequest]) (
	*connect.Response[fleetv1.ReportSeenResponse], error,
) {
	return nil, errors.New("fleetagent test: ReportSeen is not served")
}

// ReportRead is not served by the reporter's fleet, so it fails.
func (f *fakeFleet) ReportRead(context.Context, *connect.Request[fleetv1.ReportReadRequest]) (
	*connect.Response[fleetv1.ReportReadResponse], error,
) {
	return nil, errors.New("fleetagent test: ReportRead is not served")
}

// ReportInput is not served by the reporter's fleet, so it fails.
func (f *fakeFleet) ReportInput(context.Context, *connect.Request[fleetv1.ReportInputRequest]) (
	*connect.Response[fleetv1.ReportInputResponse], error,
) {
	return nil, errors.New("fleetagent test: ReportInput is not served")
}

// PaneSends is not served by the reporter's fleet, so it fails.
func (f *fakeFleet) PaneSends(context.Context, *connect.Request[fleetv1.PaneSendsRequest]) (
	*connect.Response[fleetv1.PaneSendsResponse], error,
) {
	return nil, errors.New("fleetagent test: PaneSends is not served")
}

// WatchDesk is not served by the reporter's fleet, so it fails.
func (f *fakeFleet) WatchDesk(context.Context, *connect.Request[fleetv1.WatchDeskRequest]) (
	*connect.ServerStreamForClient[fleetv1.WatchDeskResponse], error,
) {
	return nil, errors.New("fleetagent test: WatchDesk is not served")
}

// wait is one timer the reporter waits on: the duration it asks for, and the channel that fires it.
type wait struct {
	d  time.Duration
	ch chan time.Time
}

// fakeClock is a holder.Clock that fires nothing on its own. Each After is handed to the test as a wait, and the test
// fires the wait's channel when it is ready for the reporter's next tick.
type fakeClock struct {
	waits chan wait
}

// newFakeClock returns a fakeClock with room for the waits a test reads.
func newFakeClock() *fakeClock {
	return &fakeClock{waits: make(chan wait, 16)}
}

// After records a wait of d and returns the channel the test fires.
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.waits <- wait{d: d, ch: ch}
	return ch
}

// testConfig returns the reporter's Config for the test host, its fleet and its clock.
func testConfig(panes *fakePanes, fleet *fakeFleet, clock *fakeClock) fleetagent.Config {
	return fleetagent.Config{
		Host:  testHost,
		Fleet: fleet,
		Panes: panes,
		Roots: []string{"/work"},
		Folders: func([]string) []string {
			return []string{"/work/a", "/work/a/api"}
		},
		Build: testBuild,
		Clock: clock,
	}
}

// listedPaneA is the pane that the host's Panes.List answers for pane A: it runs on the host's default tmux server.
func listedPaneA() *orreryv1.Pane {
	return &orreryv1.Pane{
		Id: "%1", OrreryId: "id-a", Host: testHost, Session: "work", Window: 0,
		State: "working", Changed: 1700000100, Summary: "reading the logs",
	}
}

// snapshotA is the watch's snapshot of pane A, which runs on the tmux server "-L work" and has a transcript.
func snapshotA() node.PaneSnapshot {
	return node.PaneSnapshot{
		Server: "-L work", Pane: "%1", ID: "id-a", Session: "work", Window: 0,
		Fields: store.Fields{
			State: "working", Changed: "1700000100", Summary: "reading the logs",
			Transcript: "/home/u/.claude/projects/a.jsonl",
		},
	}
}

// snapshotB is the watch's snapshot of pane B, which runs on the tmux server "-S /tmp/other.sock". Panes.List does not
// answer for it, since it is not on the host's default server.
func snapshotB() node.PaneSnapshot {
	return node.PaneSnapshot{
		Server: "-S /tmp/other.sock", Pane: "%7", ID: "id-b", Session: "side", Window: 2,
		Fields: store.Fields{
			State: "waiting", Changed: "1700000200", Seen: "1700000250", Question: "Proceed?",
			Transcript: "/home/u/.claude/projects/b.jsonl",
		},
	}
}

// fullListing is the watch's full listing event of panes.
func fullListing(panes ...node.PaneSnapshot) node.PaneEvent {
	return node.PaneEvent{Full: true, Listing: panes}
}

// checkHeartbeat fails the test unless hb carries the test host's state: its full pane listing, each pane with its
// tmux server and transcript, its folders and roots, its build and the protocol version.
func checkHeartbeat(t *testing.T, hb *fleetv1.Heartbeat) {
	t.Helper()
	wantPanes := []*fleetv1.HostPane{
		{
			Pane:       listedPaneA(),
			Server:     "-L work",
			Transcript: "/home/u/.claude/projects/a.jsonl",
		},
		{
			Pane: &orreryv1.Pane{
				Id: "%7", OrreryId: "id-b", Host: testHost, Session: "side", Window: 2,
				State: "waiting", Changed: 1700000200, Seen: 1700000250, Question: "Proceed?",
			},
			Server:     "-S /tmp/other.sock",
			Transcript: "/home/u/.claude/projects/b.jsonl",
		},
	}
	panes := hb.GetPanes()
	if len(panes) != len(wantPanes) {
		t.Fatalf("heartbeat has %d panes, want %d: %v", len(panes), len(wantPanes), panes)
	}
	for i := range wantPanes {
		if !proto.Equal(panes[i], wantPanes[i]) {
			t.Errorf("pane %d = %v, want %v", i, panes[i], wantPanes[i])
		}
	}
	if want := []string{"/work/a", "/work/a/api"}; !slices.Equal(hb.GetFolders(), want) {
		t.Errorf("folders = %v, want %v", hb.GetFolders(), want)
	}
	if want := []string{"/work"}; !slices.Equal(hb.GetRoots(), want) {
		t.Errorf("roots = %v, want %v", hb.GetRoots(), want)
	}
	if hb.GetBuild() != testBuild {
		t.Errorf("build = %q, want %q", hb.GetBuild(), testBuild)
	}
	if want := (&fleetv1.FleetFeatures{ReaderVersions: []uint32{1}}); !proto.Equal(hb.GetFleetFeatures(), want) {
		t.Errorf("fleet features = %v, want read-only %v", hb.GetFleetFeatures(), want)
	}
	if hb.GetProtocol() != fleetctl.ProtocolVersion {
		t.Errorf("protocol = %d, want %d", hb.GetProtocol(), fleetctl.ProtocolVersion)
	}
}

// TestHostReportsHeartbeatEveryTenSeconds checks that the agent sends a heartbeat each fleetctl.HeartbeatInterval on its
// clock, and that each heartbeat carries the host's full pane listing, load and memory, folders, roots, build and
// protocol version. Each tick also sends a health message after its heartbeat.
func TestHostReportsHeartbeatEveryTenSeconds(t *testing.T) {
	panes := newFakePanes([]*orreryv1.Pane{listedPaneA()}, fullListing(snapshotA(), snapshotB()))
	fleet := newFakeFleet()
	clock := newFakeClock()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Report(ctx, testConfig(panes, fleet, clock)) }()

	<-panes.delivered
	const beats = 3
	for beat := 1; beat <= beats; beat++ {
		next := <-clock.waits
		if next.d != fleetctl.HeartbeatInterval {
			t.Fatalf("beat %d waits %v, want %v", beat, next.d, fleetctl.HeartbeatInterval)
		}
		next.ch <- time.Time{}
		hb := (<-fleet.reports).GetHeartbeat()
		if hb == nil {
			t.Fatalf("beat %d carries no heartbeat", beat)
		}
		checkHeartbeat(t, hb)
		if (<-fleet.reports).GetHealth() == nil {
			t.Fatalf("beat %d carries no health", beat)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Report: %v", err)
	}
}

// TestHostReportsPaneReportOnChange checks that each pane change the watch delivers is sent as a PaneReport, carrying
// the pane as it is after the change, its tmux server and transcript, and the transition when the change moved the
// pane's state.
func TestHostReportsPaneReportOnChange(t *testing.T) {
	changedA := snapshotA()
	changedA.Fields.State = "done"
	changedA.Fields.Changed = "1700000300"
	changedB := snapshotB()
	changedB.Fields.Question = ""
	changedB.Fields.Seen = "1700000400"
	panes := newFakePanes(
		[]*orreryv1.Pane{listedPaneA()},
		fullListing(snapshotA(), snapshotB()),
		node.PaneEvent{Pane: &changedA, Transition: &node.PaneTransition{
			From: "working", To: "done", Cwd: "/work/a", BaseURL: "https://api.example",
			Transcript: "/home/u/.claude/projects/a.jsonl", LastMessage: "tests pass",
		}},
		node.PaneEvent{Pane: &changedB},
	)
	fleet := newFakeFleet()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Report(ctx, testConfig(panes, fleet, newFakeClock())) }()

	<-panes.delivered
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Report: %v", err)
	}
	var got []*fleetv1.ReportRequest
	for len(fleet.reports) > 0 {
		got = append(got, <-fleet.reports)
	}
	want := []*fleetv1.ReportRequest{
		{Body: &fleetv1.ReportRequest_Pane{Pane: &fleetv1.PaneReport{
			Pane: &fleetv1.HostPane{
				Pane: &orreryv1.Pane{
					Id: "%1", OrreryId: "id-a", Host: testHost, Session: "work", Window: 0,
					State: "done", Changed: 1700000300, Summary: "reading the logs",
				},
				Server:     "-L work",
				Transcript: "/home/u/.claude/projects/a.jsonl",
			},
			Transition: &fleetv1.PaneTransition{
				FromState: fleetv1.PaneState_PANE_STATE_WORKING, ToState: fleetv1.PaneState_PANE_STATE_DONE,
				Cwd: "/work/a", BaseUrl: "https://api.example",
				Transcript: "/home/u/.claude/projects/a.jsonl", LastMessage: "tests pass",
			},
		}}},
		{Body: &fleetv1.ReportRequest_Pane{Pane: &fleetv1.PaneReport{
			Pane: &fleetv1.HostPane{
				Pane: &orreryv1.Pane{
					Id: "%7", OrreryId: "id-b", Host: testHost, Session: "side", Window: 2,
					State: "waiting", Changed: 1700000200, Seen: 1700000400,
				},
				Server:     "-S /tmp/other.sock",
				Transcript: "/home/u/.claude/projects/b.jsonl",
			},
		}}},
	}
	if len(got) != len(want) {
		t.Fatalf("sent %d reports, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("report %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestFleetR9_ActivePeer(t *testing.T) {
	panes, client, clock := newFakePanes(nil, fullListing()), newFakeFleet(), newFakeClock()
	cfg := testConfig(panes, client, clock)
	now := time.Unix(1800000020, 0)
	cfg.Now = func() time.Time { return now }
	pin := &fleetv1.FleetComponent{Version: "fixture", Sha256: strings.Repeat("a", 64)}
	pins := fleet.ExecutionPins{Helper: pin, Runner: pin, Capabilities: pin, Policy: pin}
	host := fleet.Authority{
		Name:    testHost,
		Machine: &fleetv1.FleetMachine{MachineId: "desk", Incarnation: "install"},
		BootID:  "boot",
		Mapping: "private",
		Worker:  true,
	}
	owner := fleet.OwnerStatus{
		WorkerProtocol: fleettransport.ProtocolVersion,
		Authority:      host,
		Installed:      pins,
		Peer: fleet.Peer{
			Transport: fleetctl.ProtocolVersion,
			Features:  fleet.Active{}.Advertise(),
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Minute)},
		},
	}
	cfg.Executor = func(context.Context) (fleet.Authority, fleet.ExecutionPins, fleet.OwnerStatus, error) {
		return host, pins, owner, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Report(ctx, cfg) }()
	<-panes.delivered
	beat := func(label string, want *fleetv1.FleetFeatures) {
		next := <-clock.waits
		next.ch <- now
		got := (<-client.reports).GetHeartbeat().GetFleetFeatures()
		if !proto.Equal(got, want) {
			t.Errorf("%s: %v", label, got)
		}
		if (<-client.reports).GetHealth() == nil {
			t.Fatal("missing health")
		}
		t.Logf("%s: %v", label, got)
	}
	beat("missing owner: read-only", fleet.ReadOnly{}.Advertise())
	owner.Recovered = true
	beat("installed and recovered", fleet.Active{}.Advertise())
	owner.Installed.Helper = nil
	beat("revoked helper: read-only", fleet.ReadOnly{}.Advertise())
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestHostReportsPaneOrder holds back two same-second watch updates while tmux already lists the final state.
func TestHostReportsPaneOrder(t *testing.T) {
	a, b := snapshotA(), snapshotB()
	listed := listedPaneA()
	listed.State = "done"
	listed.Changed = 1700000101
	listed.Label = "live"
	panes := newFakePanes([]*orreryv1.Pane{listed}, fullListing(a, b))
	pending := make(chan node.PaneEvent)
	panes.pending = pending
	waiting, finished := a, a
	waiting.Fields.Changed = "1700000101"
	finished.Fields.Changed = waiting.Fields.Changed
	waiting.Fields.State = "waiting"
	finished.Fields.State = "done"
	queued := []node.PaneEvent{
		{Pane: &waiting, Transition: &node.PaneTransition{From: "working", To: "waiting"}},
		{Pane: &finished, Transition: &node.PaneTransition{From: "waiting", To: "done"}},
	}
	fleet, clock := newFakeFleet(), newFakeClock()
	cfg := testConfig(panes, fleet, clock)
	cfg.Now = func() time.Time { return time.Time{} }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Report(ctx, cfg) }()
	<-panes.delivered
	beat := func(changed int64) string {
		t.Helper()
		(<-clock.waits).ch <- time.Time{}
		rows := (<-fleet.reports).GetHeartbeat().GetPanes()
		if len(rows) != 2 || rows[0].GetPane().GetOrreryId() != a.ID || rows[0].GetPane().GetLabel() != "live" ||
			rows[1].GetPane().GetOrreryId() != b.ID || rows[1].GetPane().GetState() != b.Fields.State {
			t.Fatalf("heartbeat panes = %v", rows)
		}
		if (<-fleet.reports).GetHealth() == nil {
			t.Fatal("missing health")
		}
		if got := rows[0].GetPane().GetChanged(); got != changed {
			t.Errorf("heartbeat changed = %d, want %d", got, changed)
		}
		return rows[0].GetPane().GetState()
	}
	states := make([]string, 1, len(queued)+2)
	states[0] = beat(1700000100)
	edges := []fleetv1.PaneState{
		fleetv1.PaneState_PANE_STATE_WORKING,
		fleetv1.PaneState_PANE_STATE_WAITING,
		fleetv1.PaneState_PANE_STATE_DONE,
	}
	for i, event := range queued {
		pending <- event
		report := (<-fleet.reports).GetPane()
		change := report.GetTransition()
		if change.GetFromState() != edges[i] || change.GetToState() != edges[i+1] ||
			report.GetPane().GetPane().GetOrreryId() != a.ID {
			t.Fatalf("watch report %d = %v", i, report)
		}
		states = append(states, report.GetPane().GetPane().GetState())
	}
	states = append(states, beat(listed.Changed))
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Report: %v", err)
	}
	t.Logf(
		"forced heartbeat (live done), queued working→waiting→done, heartbeat: A %v, B waiting on both beats",
		states,
	)
	if want := []string{"working", "waiting", "done", "done"}; !slices.Equal(states, want) {
		t.Fatalf("states = %v, want %v", states, want)
	}
}

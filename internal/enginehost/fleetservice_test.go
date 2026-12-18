package enginehost

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// fleetRouter is a Router that keeps the seen reports it receives. The Fleet handler calls Seen on the server's
// goroutine, so the reports are kept under a lock.
type fleetRouter struct {
	fakeRouter
	mu sync.Mutex
}

func (r *fleetRouter) Seen(ctx context.Context, key notice.Key, seen int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fakeRouter.Seen(ctx, key, seen)
}

// reports returns the seen reports the router has received.
func (r *fleetRouter) reports() []seenReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]seenReport(nil), r.fakeRouter.seens...)
}

// fleetClient serves the Fleet service over httptest with fleet, and returns the client that dials it. The server
// closes at cleanup.
func fleetClient(t *testing.T, fleet *Fleet) fleetv1connect.FleetClient {
	t.Helper()
	srv := httptest.NewServer(NewHandler(ServeConfig{Fleet: fleet}))
	t.Cleanup(srv.Close)
	return fleetv1connect.NewFleetClient(srv.Client(), srv.URL)
}

// watchDesk opens a WatchDesk stream on client. The stream ends with the test's context.
func watchDesk(
	t *testing.T,
	client fleetv1connect.FleetClient,
) *connect.ServerStreamForClient[fleetv1.WatchDeskResponse] {
	t.Helper()
	stream, err := client.WatchDesk(t.Context(), connect.NewRequest(&fleetv1.WatchDeskRequest{}))
	if err != nil {
		t.Fatalf("WatchDesk: %v", err)
	}
	return stream
}

func TestFleetServiceReportSeen(t *testing.T) {
	t.Parallel()
	t.Run("seen report keyed with caller host b", func(t *testing.T) {
		t.Parallel()
		router := &fleetRouter{}
		client := fleetClient(t, &Fleet{Router: router})
		req := connect.NewRequest(&fleetv1.ReportSeenRequest{Pane: "%3", Seen: 1700000000})
		req.Header().Set(protocol.HeaderHost, "b")
		if _, err := client.ReportSeen(t.Context(), req); err != nil {
			t.Fatalf("ReportSeen: %v", err)
		}
		want := []seenReport{{key: notice.Key{Pane: "%3", Host: "b"}, seen: 1700000000}}
		if got := router.reports(); !reflect.DeepEqual(got, want) {
			t.Errorf("reports = %+v, want %+v", got, want)
		}
	})
	t.Run("empty caller host refused as invalid argument", func(t *testing.T) {
		t.Parallel()
		router := &fleetRouter{}
		client := fleetClient(t, &Fleet{Router: router})
		req := connect.NewRequest(&fleetv1.ReportSeenRequest{Pane: "%3", Seen: 1700000000})
		_, err := client.ReportSeen(t.Context(), req)
		wantConnectError(t, err, connect.CodeInvalidArgument, "the Orrery-Host header names no host")
		if got := router.reports(); len(got) != 0 {
			t.Errorf("reports = %+v, want none", got)
		}
	})
	t.Run("no router unavailable", func(t *testing.T) {
		t.Parallel()
		client := fleetClient(t, &Fleet{Desk: deskstream.NewHub("c", nil)})
		req := connect.NewRequest(&fleetv1.ReportSeenRequest{Pane: "%3", Seen: 1700000000})
		req.Header().Set(protocol.HeaderHost, "b")
		_, err := client.ReportSeen(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnavailable, "notice router unavailable")
	})
	t.Run("no fleet unavailable", func(t *testing.T) {
		t.Parallel()
		client := fleetClient(t, nil)
		req := connect.NewRequest(&fleetv1.ReportSeenRequest{Pane: "%3", Seen: 1700000000})
		req.Header().Set(protocol.HeaderHost, "b")
		_, err := client.ReportSeen(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnavailable, "notice router unavailable")
	})
}

func TestFleetServiceWatchDesk(t *testing.T) {
	t.Parallel()
	t.Run("hello line then a posted notice line", func(t *testing.T) {
		t.Parallel()
		desk := deskstream.NewHub("c", nil)
		stream := watchDesk(t, fleetClient(t, &Fleet{Desk: desk}))
		if !stream.Receive() {
			t.Fatalf("no hello line: %v", stream.Err())
		}
		wantHello := &fleetv1.WatchDeskResponse{LineKind: fleetv1.DeskLineKind_DESK_LINE_KIND_HELLO, Host: "c"}
		if !proto.Equal(stream.Msg(), wantHello) {
			t.Errorf("hello line = %v, want %v", stream.Msg(), wantHello)
		}
		desk.Post(deskstream.Notice{State: "waiting", Title: "orrery · s:1", Body: "Which branch?", Quiet: true})
		if !stream.Receive() {
			t.Fatalf("no notice line: %v", stream.Err())
		}
		wantNotice := &fleetv1.WatchDeskResponse{
			LineKind:    fleetv1.DeskLineKind_DESK_LINE_KIND_NOTICE,
			Host:        "c",
			NoticeState: fleetv1.NoticeState_NOTICE_STATE_WAITING,
			Title:       "orrery · s:1",
			Body:        "Which branch?",
			Quiet:       true,
		}
		if !proto.Equal(stream.Msg(), wantNotice) {
			t.Errorf("notice line = %v, want %v", stream.Msg(), wantNotice)
		}
	})
	t.Run("closed hub ends an open watch cleanly", func(t *testing.T) {
		t.Parallel()
		desk := deskstream.NewHub("c", nil)
		stream := watchDesk(t, fleetClient(t, &Fleet{Desk: desk}))
		if !stream.Receive() {
			t.Fatalf("no hello line: %v", stream.Err())
		}
		desk.Close()
		if stream.Receive() {
			t.Errorf("line after close = %v, want none", stream.Msg())
		}
		if err := stream.Err(); err != nil {
			t.Errorf("Err = %v, want a clean end", err)
		}
	})
	t.Run("closed hub ends a watch opened after it", func(t *testing.T) {
		t.Parallel()
		desk := deskstream.NewHub("c", nil)
		desk.Close()
		stream := watchDesk(t, fleetClient(t, &Fleet{Desk: desk}))
		if stream.Receive() {
			t.Errorf("line from a closed hub = %v, want none", stream.Msg())
		}
		if err := stream.Err(); err != nil {
			t.Errorf("Err = %v, want a clean end", err)
		}
	})
	t.Run("no hub unavailable", func(t *testing.T) {
		t.Parallel()
		stream := watchDesk(t, fleetClient(t, &Fleet{Router: &fleetRouter{}}))
		if stream.Receive() {
			t.Errorf("line with no hub = %v, want none", stream.Msg())
		}
		wantConnectError(t, stream.Err(), connect.CodeUnavailable, "desk unavailable")
	})
	t.Run("no fleet unavailable", func(t *testing.T) {
		t.Parallel()
		stream := watchDesk(t, fleetClient(t, nil))
		if stream.Receive() {
			t.Errorf("line with no fleet = %v, want none", stream.Msg())
		}
		wantConnectError(t, stream.Err(), connect.CodeUnavailable, "desk unavailable")
	})
}

// fakeKeeper is a Keeper that keeps the calls it receives. The Fleet and Hosts handlers call it on the server's
// goroutine, so the calls are kept under a lock. hosts is what Hosts returns, and queuedID what QueueUpdate returns.
type fakeKeeper struct {
	mu              sync.Mutex
	takeHost        string
	reportHost      string
	report          *fleetv1.ReportRequest
	queueHost       string
	queueTarget     string
	queueArgv       []string
	queueSupersedes []string
	hosts           []*fleetv1.HostRecord
	queuedID        string
}

func (k *fakeKeeper) Report(
	_ context.Context, host string, req *fleetv1.ReportRequest,
) (*fleetv1.ReportResponse, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reportHost, k.report = host, req
	return &fleetv1.ReportResponse{}, nil
}

func (k *fakeKeeper) Take(_ context.Context, host string, send func(*fleetv1.TakeResponse) error) error {
	k.mu.Lock()
	k.takeHost = host
	k.mu.Unlock()
	return send(&fleetv1.TakeResponse{Work: &fleetv1.Work{Id: k.queuedID}})
}

func (k *fakeKeeper) QueueUpdate(
	_ context.Context,
	host, target string,
	argv, supersedes []string,
) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.queueHost, k.queueTarget, k.queueArgv, k.queueSupersedes = host, target, argv, supersedes
	return k.queuedID, true, nil
}

func (k *fakeKeeper) Hosts(_ context.Context) ([]*fleetv1.HostRecord, error) {
	return k.hosts, nil
}

// TestFleetServiceTakeReportAndHostsWithoutKeeper checks that Take, Report and the Hosts RPCs answer as unavailable
// when the Fleet has no keeper.
func TestFleetServiceTakeReportAndHostsWithoutKeeper(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(NewHandler(ServeConfig{Fleet: &Fleet{Router: &fleetRouter{}}}))
	t.Cleanup(srv.Close)
	fleet := fleetv1connect.NewFleetClient(srv.Client(), srv.URL)
	hosts := fleetv1connect.NewHostsClient(srv.Client(), srv.URL)
	t.Run("Take", func(t *testing.T) {
		t.Parallel()
		stream, err := fleet.Take(t.Context(), connect.NewRequest(&fleetv1.TakeRequest{}))
		if err != nil {
			t.Fatalf("Take: %v", err)
		}
		if stream.Receive() {
			t.Errorf("Take streamed %v, want none", stream.Msg())
		}
		wantConnectError(t, stream.Err(), connect.CodeUnavailable, "fleet keeper unavailable")
	})
	t.Run("Report", func(t *testing.T) {
		t.Parallel()
		_, err := fleet.Report(t.Context(), connect.NewRequest(&fleetv1.ReportRequest{}))
		wantConnectError(t, err, connect.CodeUnavailable, "fleet keeper unavailable")
	})
	t.Run("Hosts List", func(t *testing.T) {
		t.Parallel()
		_, err := hosts.List(t.Context(), connect.NewRequest(&fleetv1.HostsListRequest{}))
		wantConnectError(t, err, connect.CodeUnavailable, "fleet keeper unavailable")
	})
	t.Run("Hosts QueueUpdate", func(t *testing.T) {
		t.Parallel()
		req := connect.NewRequest(&fleetv1.HostsQueueUpdateRequest{Host: "b", TargetBuild: "abc123"})
		_, err := hosts.QueueUpdate(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnavailable, "fleet keeper unavailable")
	})
}

// TestFleetServiceTakeReportAndHostsCallKeeper checks that Take, Report and the Hosts RPCs pass the caller's host and
// the request to the keeper, and answer with what the keeper returns.
func TestFleetServiceTakeReportAndHostsCallKeeper(t *testing.T) {
	t.Parallel()
	keeper := &fakeKeeper{
		queuedID: "7",
		hosts:    []*fleetv1.HostRecord{{Name: "b", Heard: 1700000000, Protocol: 1}},
	}
	srv := httptest.NewServer(NewHandler(ServeConfig{Fleet: &Fleet{Keeper: keeper}}))
	t.Cleanup(srv.Close)
	fleet := fleetv1connect.NewFleetClient(srv.Client(), srv.URL)
	hosts := fleetv1connect.NewHostsClient(srv.Client(), srv.URL)

	take := connect.NewRequest(&fleetv1.TakeRequest{})
	take.Header().Set(protocol.HeaderHost, "b")
	stream, err := fleet.Take(t.Context(), take)
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("Take streamed no work: %v", stream.Err())
	}
	wantWork := &fleetv1.TakeResponse{Work: &fleetv1.Work{Id: "7"}}
	if !proto.Equal(stream.Msg(), wantWork) {
		t.Errorf("Take streamed %v, want %v", stream.Msg(), wantWork)
	}

	report := connect.NewRequest(&fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Protocol: 1, Build: "abc123"},
	}})
	report.Header().Set(protocol.HeaderHost, "b")
	if _, err := fleet.Report(t.Context(), report); err != nil {
		t.Fatalf("Report: %v", err)
	}

	list, err := hosts.List(t.Context(), connect.NewRequest(&fleetv1.HostsListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	wantList := &fleetv1.HostsListResponse{Hosts: keeper.hosts}
	if !proto.Equal(list.Msg, wantList) {
		t.Errorf("List = %v, want %v", list.Msg, wantList)
	}

	queue := connect.NewRequest(&fleetv1.HostsQueueUpdateRequest{
		Host: "b", TargetBuild: "abc123", Argv: []string{"install", "{host}"},
	})
	queued, err := hosts.QueueUpdate(t.Context(), queue)
	if err != nil {
		t.Fatalf("QueueUpdate: %v", err)
	}
	if want := (&fleetv1.HostsQueueUpdateResponse{Id: "7", Queued: true}); !proto.Equal(queued.Msg, want) {
		t.Errorf("QueueUpdate = %v, want %v", queued.Msg, want)
	}

	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	if keeper.takeHost != "b" {
		t.Errorf("Take host = %q, want b", keeper.takeHost)
	}
	if keeper.reportHost != "b" || !proto.Equal(keeper.report, report.Msg) {
		t.Errorf("Report = host %q, %v, want host b, %v", keeper.reportHost, keeper.report, report.Msg)
	}
	wantArgv := []string{"install", "{host}"}
	if keeper.queueHost != "b" || keeper.queueTarget != "abc123" || !reflect.DeepEqual(keeper.queueArgv, wantArgv) {
		t.Errorf("QueueUpdate = host %q target %q argv %q, want b abc123 %q",
			keeper.queueHost, keeper.queueTarget, keeper.queueArgv, wantArgv)
	}
}

// TestUpdateSupersedesServiceForwardsIds checks that Hosts.QueueUpdate passes the request's supersedes to the keeper,
// with the host, target and argv it passes too.
func TestUpdateSupersedesServiceForwardsIds(t *testing.T) {
	t.Parallel()
	keeper := &fakeKeeper{queuedID: "8"}
	srv := httptest.NewServer(NewHandler(ServeConfig{Fleet: &Fleet{Keeper: keeper}}))
	t.Cleanup(srv.Close)
	hosts := fleetv1connect.NewHostsClient(srv.Client(), srv.URL)

	supersedes := []string{"3", "5"}
	queue := connect.NewRequest(&fleetv1.HostsQueueUpdateRequest{
		Host: "b", TargetBuild: "abc123", Argv: []string{"install", "{host}"}, Supersedes: supersedes,
	})
	if _, err := hosts.QueueUpdate(t.Context(), queue); err != nil {
		t.Fatalf("QueueUpdate: %v", err)
	}

	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	if !reflect.DeepEqual(keeper.queueSupersedes, supersedes) {
		t.Errorf("QueueUpdate passed supersedes %q to the keeper, want %q", keeper.queueSupersedes, supersedes)
	}
	wantArgv := []string{"install", "{host}"}
	if keeper.queueHost != "b" || keeper.queueTarget != "abc123" || !reflect.DeepEqual(keeper.queueArgv, wantArgv) {
		t.Errorf("QueueUpdate = host %q target %q argv %q, want b abc123 %q",
			keeper.queueHost, keeper.queueTarget, keeper.queueArgv, wantArgv)
	}
}

// TestHostTakesThroughFleetService checks the Fleet service over Connect with a real Keeper: the caller's host takes the
// update queued for it, and the Result it reports settles that item.
func TestHostTakesThroughFleetService(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    func() time.Time { return time.Unix(1700006000, 0) },
		Logger: slog.New(slog.DiscardHandler),
	})
	const target = "abc123"
	argv := []string{"install", "{host}"}
	id, queued, err := keeper.QueueUpdate(ctx, "b", target, argv, nil)
	if err != nil || !queued {
		t.Fatalf("QueueUpdate = %q, %v, %v, want queued", id, queued, err)
	}

	srv := httptest.NewServer(NewHandler(ServeConfig{Fleet: &Fleet{Keeper: keeper}}))
	t.Cleanup(srv.Close)
	client := fleetv1connect.NewFleetClient(srv.Client(), srv.URL)

	// The stream's context ends before the server closes, so the server's Take returns and the close does not wait on it.
	streamCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	take := connect.NewRequest(&fleetv1.TakeRequest{})
	take.Header().Set(protocol.HeaderHost, "b")
	stream, err := client.Take(streamCtx, take)
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("Take streamed no work: %v", stream.Err())
	}
	wantWork := &fleetv1.TakeResponse{Work: &fleetv1.Work{Id: id, Kind: &fleetv1.Work_UpdateOrrery{
		UpdateOrrery: &fleetv1.UpdateOrrery{TargetBuild: target, Argv: argv},
	}}}
	if !proto.Equal(stream.Msg(), wantWork) {
		t.Fatalf("Take streamed %v, want %v", stream.Msg(), wantWork)
	}

	report := connect.NewRequest(&fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{
		Result: &fleetv1.Result{Id: id, Ok: true, Build: target},
	}})
	report.Header().Set(protocol.HeaderHost, "b")
	if _, err := client.Report(ctx, report); err != nil {
		t.Fatalf("Report: %v", err)
	}
	items, err := st.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("after the Result, unsettled = %d items, want none", len(items))
	}
}

package enginehost

import (
	"context"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/deskstream"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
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
		wantHello := &fleetv1.WatchDeskResponse{Kind: deskstream.KindHello, Host: "c"}
		if !proto.Equal(stream.Msg(), wantHello) {
			t.Errorf("hello line = %v, want %v", stream.Msg(), wantHello)
		}
		desk.Post(deskstream.Notice{State: "waiting", Title: "orrery · s:1", Body: "Which branch?", Quiet: true})
		if !stream.Receive() {
			t.Fatalf("no notice line: %v", stream.Err())
		}
		wantNotice := &fleetv1.WatchDeskResponse{
			Kind:  deskstream.KindNotice,
			Host:  "c",
			State: "waiting",
			Title: "orrery · s:1",
			Body:  "Which branch?",
			Quiet: true,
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

// TestFleetServiceTakeReportAndHostsUnimplemented checks that Take, Report and the Hosts RPCs answer as unimplemented,
// since the host protocol is not served yet.
func TestFleetServiceTakeReportAndHostsUnimplemented(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(NewHandler(ServeConfig{}))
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
		wantConnectError(t, stream.Err(), connect.CodeUnimplemented, "orrery.fleet.v1.Fleet.Take is not implemented")
	})
	t.Run("Report", func(t *testing.T) {
		t.Parallel()
		_, err := fleet.Report(t.Context(), connect.NewRequest(&fleetv1.ReportRequest{}))
		wantConnectError(t, err, connect.CodeUnimplemented, "orrery.fleet.v1.Fleet.Report is not implemented")
	})
	t.Run("Hosts List", func(t *testing.T) {
		t.Parallel()
		_, err := hosts.List(t.Context(), connect.NewRequest(&fleetv1.HostsListRequest{}))
		wantConnectError(t, err, connect.CodeUnimplemented, "orrery.fleet.v1.Hosts.List is not implemented")
	})
	t.Run("Hosts QueueUpdate", func(t *testing.T) {
		t.Parallel()
		req := connect.NewRequest(&fleetv1.HostsQueueUpdateRequest{Host: "b", TargetBuild: "abc123"})
		_, err := hosts.QueueUpdate(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnimplemented, "orrery.fleet.v1.Hosts.QueueUpdate is not implemented")
	})
}

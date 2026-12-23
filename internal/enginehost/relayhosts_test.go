package enginehost

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// relayKeeper is a Keeper that keeps the calls fakeKeeper keeps, and counts the Hosts calls it receives,
// so a test can see whether the relay let one reach the keeper. The count is kept under callsMu.
type relayKeeper struct {
	*fakeKeeper
	callsMu    sync.Mutex
	hostsCalls int
}

// Hosts counts the call and returns what fakeKeeper returns.
func (k *relayKeeper) Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error) {
	k.callsMu.Lock()
	k.hostsCalls++
	k.callsMu.Unlock()
	return k.fakeKeeper.Hosts(ctx)
}

// calls returns how many Hosts calls the keeper has received.
func (k *relayKeeper) calls() int {
	k.callsMu.Lock()
	defer k.callsMu.Unlock()
	return k.hostsCalls
}

// relayServer serves NewRelayHandler over httptest with a Fleet whose keeper is keeper. The server closes at cleanup.
func relayServer(t *testing.T, keeper Keeper) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(NewRelayHandler(ServeConfig{Fleet: &Fleet{Keeper: keeper}}))
	t.Cleanup(srv.Close)
	return srv
}

// TestRelayRefusesHostsList checks that a Hosts.List call through the relay handler is answered unimplemented, as the
// mux's not-found, and that it reaches no keeper.
func TestRelayRefusesHostsList(t *testing.T) {
	t.Parallel()
	keeper := &relayKeeper{fakeKeeper: &fakeKeeper{hosts: []*fleetv1.HostRecord{{Name: "b"}}}}
	srv := relayServer(t, keeper)
	hosts := fleetv1connect.NewHostsClient(srv.Client(), srv.URL)

	_, err := hosts.List(t.Context(), connect.NewRequest(&fleetv1.HostsListRequest{}))
	if got := connect.CodeOf(err); got != connect.CodeUnimplemented {
		t.Fatalf("List through the relay = code %v (%v), want %v", got, err, connect.CodeUnimplemented)
	}
	if calls := keeper.calls(); calls != 0 {
		t.Errorf("Hosts calls after a refused List = %d, want none", calls)
	}
}

// TestRelayServesFleetTakeAndReport checks that Take and Report through the relay handler reach the keeper with the
// caller's host, the one the relay sets as Orrery-Host.
func TestRelayServesFleetTakeAndReport(t *testing.T) {
	t.Parallel()
	keeper := &relayKeeper{fakeKeeper: &fakeKeeper{queuedID: "7"}}
	srv := relayServer(t, keeper)
	fleet := fleetv1connect.NewFleetClient(srv.Client(), srv.URL)

	take := connect.NewRequest(&fleetv1.TakeRequest{})
	take.Header().Set(protocol.HeaderHost, "b")
	stream, err := fleet.Take(t.Context(), take)
	if err != nil {
		t.Fatalf("Take through the relay: %v", err)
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
		t.Fatalf("Report through the relay: %v", err)
	}

	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	if keeper.takeHost != "b" {
		t.Errorf("Take host = %q, want b", keeper.takeHost)
	}
	if keeper.reportHost != "b" || !proto.Equal(keeper.report, report.Msg) {
		t.Errorf("Report = host %q, %v, want host b, %v", keeper.reportHost, keeper.report, report.Msg)
	}
}

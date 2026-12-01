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

// relayKeeper is a Keeper that keeps the calls fakeKeeper keeps, and counts the Hosts and QueueUpdate calls it
// receives, so a test can see whether the relay let either one reach the keeper. The counts are kept under callsMu.
type relayKeeper struct {
	*fakeKeeper
	callsMu    sync.Mutex
	hostsCalls int
	queueCalls int
}

// Hosts counts the call and returns what fakeKeeper returns.
func (k *relayKeeper) Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error) {
	k.callsMu.Lock()
	k.hostsCalls++
	k.callsMu.Unlock()
	return k.fakeKeeper.Hosts(ctx)
}

// QueueUpdate counts the call and returns what fakeKeeper returns.
func (k *relayKeeper) QueueUpdate(
	ctx context.Context,
	host, target string,
	argv, supersedes []string,
) (string, bool, error) {
	k.callsMu.Lock()
	k.queueCalls++
	k.callsMu.Unlock()
	return k.fakeKeeper.QueueUpdate(ctx, host, target, argv, supersedes)
}

// calls returns how many Hosts and how many QueueUpdate calls the keeper has received.
func (k *relayKeeper) calls() (hosts, queue int) {
	k.callsMu.Lock()
	defer k.callsMu.Unlock()
	return k.hostsCalls, k.queueCalls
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
	if hostsCalls, queueCalls := keeper.calls(); hostsCalls != 0 || queueCalls != 0 {
		t.Errorf("keeper calls after a refused List: Hosts %d, QueueUpdate %d, want none", hostsCalls, queueCalls)
	}
}

// TestRelayRefusesHostsQueueUpdate checks that a Hosts.QueueUpdate through the relay handler, from the host the relay
// admits as a, which names host b, is answered unimplemented, and that it queues nothing in any inbox.
func TestRelayRefusesHostsQueueUpdate(t *testing.T) {
	t.Parallel()
	keeper := &relayKeeper{fakeKeeper: &fakeKeeper{queuedID: "7"}}
	srv := relayServer(t, keeper)
	hosts := fleetv1connect.NewHostsClient(srv.Client(), srv.URL)

	req := connect.NewRequest(&fleetv1.HostsQueueUpdateRequest{
		Host: "b", TargetBuild: "abc123", Argv: []string{"sh", "-c", "true"},
	})
	req.Header().Set(protocol.HeaderHost, "a")
	_, err := hosts.QueueUpdate(t.Context(), req)
	if got := connect.CodeOf(err); got != connect.CodeUnimplemented {
		t.Fatalf("QueueUpdate through the relay = code %v (%v), want %v", got, err, connect.CodeUnimplemented)
	}
	if hostsCalls, queueCalls := keeper.calls(); hostsCalls != 0 || queueCalls != 0 {
		t.Errorf("keeper calls after a refused QueueUpdate: Hosts %d, QueueUpdate %d, want none",
			hostsCalls, queueCalls)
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

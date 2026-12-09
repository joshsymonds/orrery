package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// fakePaneWork is a PaneWork that answers each call with the results, errors and deltas the test sets, and keeps the host
// and the Work or request of its last call. The Hosts handlers call it on the server's goroutine, so it is kept under a
// lock.
type fakePaneWork struct {
	callResult  *fleetv1.Result
	callErr     error
	sendID      string
	sendQueued  bool
	sendResult  *fleetv1.Result
	sendErr     error
	watchDeltas []*orreryv1.WatchConversationResponse
	watchErr    error

	mu          sync.Mutex
	lastHost    string
	lastWork    *fleetv1.Work
	lastRequest *orreryv1.WatchConversationRequest
}

// record keeps host and the Work or request of a call.
func (w *fakePaneWork) record(host string, work *fleetv1.Work, request *orreryv1.WatchConversationRequest) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastHost, w.lastWork, w.lastRequest = host, work, request
}

// last returns the host and the Work of the last Call or Send, and the request of the last Watch.
func (w *fakePaneWork) last() (string, *fleetv1.Work, *orreryv1.WatchConversationRequest) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastHost, w.lastWork, w.lastRequest
}

// Call records the call and answers with callResult and callErr.
func (w *fakePaneWork) Call(_ context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	w.record(host, work, nil)
	return w.callResult, w.callErr
}

// Send records the send and answers with the queued answer the test sets.
func (w *fakePaneWork) Send(
	_ context.Context,
	host string,
	work *fleetv1.Work,
) (string, bool, *fleetv1.Result, error) {
	w.record(host, work, nil)
	return w.sendID, w.sendQueued, w.sendResult, w.sendErr
}

// Watch records the request, passes each of watchDeltas to send in order, and answers with watchErr.
func (w *fakePaneWork) Watch(
	_ context.Context,
	host string,
	req *orreryv1.WatchConversationRequest,
	send func(*orreryv1.WatchConversationResponse) error,
) error {
	w.record(host, nil, req)
	for _, delta := range w.watchDeltas {
		if err := send(delta); err != nil {
			return fmt.Errorf("send delta: %w", err)
		}
	}
	return w.watchErr
}

// watchlessKeeper is a Keeper whose Report refuses every report as naming no open watch, as the controller does for a
// delta whose watch has ended.
type watchlessKeeper struct {
	fakeKeeper
}

// Report refuses the report of host, which names no open watch.
func (k *watchlessKeeper) Report(
	_ context.Context, host string, _ *fleetv1.ReportRequest,
) (*fleetv1.ReportResponse, error) {
	return nil, fmt.Errorf("report of %s: %w", host, fleetctl.ErrNoWatch)
}

// paneWorkHosts serves the Hosts service over httptest with fleet, and returns the client that dials it.
func paneWorkHosts(t *testing.T, fleet *Fleet) fleetv1connect.HostsClient {
	t.Helper()
	srv := httptest.NewServer(NewHandler(ServeConfig{Fleet: fleet}))
	t.Cleanup(srv.Close)
	return fleetv1connect.NewHostsClient(srv.Client(), srv.URL)
}

// hostsPaneScreen returns the Work of a screen of a pane, without an id.
func hostsPaneScreen() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: &orreryv1.ScreenRequest{Pane: "%1"}}}
}

// TestPaneWorkHostsCallAnswers checks that the Hosts Call runs the request's Work on the host the request names, and
// answers with the Result the host gives it.
func TestPaneWorkHostsCallAnswers(t *testing.T) {
	t.Parallel()
	result := &fleetv1.Result{
		Id:     "7",
		Ok:     true,
		Answer: &fleetv1.Result_Screen{Screen: &orreryv1.ScreenResponse{Screen: []byte("hi")}},
	}
	pane := &fakePaneWork{callResult: result}
	hosts := paneWorkHosts(t, &Fleet{Work: pane})

	work := hostsPaneScreen()
	resp, err := hosts.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{Host: "b", Work: work}))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if want := (&fleetv1.HostsCallResponse{Result: result}); !proto.Equal(resp.Msg, want) {
		t.Errorf("Call = %v, want %v", resp.Msg, want)
	}
	if host, got, _ := pane.last(); host != "b" || !proto.Equal(got, work) {
		t.Errorf("Call ran %v on %q, want %v on b", got, host, work)
	}
}

// TestPaneWorkHostsCallFails checks that a Call whose pane work fails is refused with the error it failed with, naming the
// host. A call is never refused as unavailable: a host that is away or behind is waited for.
func TestPaneWorkHostsCallFails(t *testing.T) {
	t.Parallel()
	pane := &fakePaneWork{callErr: errors.New("the inbox refused the call")}
	hosts := paneWorkHosts(t, &Fleet{Work: pane})

	_, err := hosts.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{Host: "b", Work: hostsPaneScreen()}))
	wantConnectError(t, err, connect.CodeUnknown, "call on b: the inbox refused the call")
}

// TestPaneWorkHostsSendAnswers checks that the Hosts Send answers with the id, whether the Work was queued, and the Result
// the Send was answered with.
func TestPaneWorkHostsSendAnswers(t *testing.T) {
	t.Parallel()
	failed := &fleetv1.Result{
		Id:         "9",
		Ok:         false,
		Detail:     "pane gone",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND,
	}
	cases := []struct {
		name string
		pane *fakePaneWork
		want *fleetv1.HostsSendResponse
	}{
		{
			name: "queued",
			pane: &fakePaneWork{sendID: "9", sendQueued: true},
			want: &fleetv1.HostsSendResponse{Id: "9", Queued: true},
		},
		{
			name: "answered",
			pane: &fakePaneWork{sendID: "9", sendResult: failed},
			want: &fleetv1.HostsSendResponse{Id: "9", Result: failed},
		},
	}
	for _, c := range cases {
		hosts := paneWorkHosts(t, &Fleet{Work: c.pane})
		resp, err := hosts.Send(t.Context(), connect.NewRequest(&fleetv1.HostsSendRequest{
			Host: "b", Work: hostsPaneScreen(),
		}))
		if err != nil {
			t.Fatalf("Send %s: %v", c.name, err)
		}
		if !proto.Equal(resp.Msg, c.want) {
			t.Errorf("Send %s = %v, want %v", c.name, resp.Msg, c.want)
		}
	}
}

// TestPaneWorkHostsWatchFailedEndsWithItsCode checks that a host watch that fails ends the Hosts Watch with the Connect
// code its failed Result names and the Result's detail as the message, after the deltas the host gave before it, so the
// caller sees why the host's stream ended.
func TestPaneWorkHostsWatchFailedEndsWithItsCode(t *testing.T) {
	t.Parallel()
	failed := &fleetv1.Result{ResultCode: fleetv1.ResultCode_RESULT_CODE_INTERNAL, Detail: "internal server error"}
	pane := &fakePaneWork{
		watchDeltas: []*orreryv1.WatchConversationResponse{{Seq: 1}},
		watchErr:    &fleetctl.WatchFailedError{Host: "b", Result: failed},
	}
	hosts := paneWorkHosts(t, &Fleet{Work: pane})

	request := &orreryv1.WatchConversationRequest{Pane: "%1"}
	stream, err := hosts.Watch(t.Context(), connect.NewRequest(&fleetv1.HostsWatchRequest{Host: "b", Request: request}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	t.Cleanup(func() {
		if err := stream.Close(); err != nil {
			t.Errorf("Close watch stream: %v", err)
		}
	})
	if !stream.Receive() || stream.Msg().GetDelta().GetSeq() != 1 {
		t.Fatalf("Watch streamed %v (%v), want the host's delta before its failure", stream.Msg(), stream.Err())
	}
	if stream.Receive() {
		t.Fatalf("Watch streamed %v after the host failed, want none", stream.Msg())
	}
	wantConnectError(t, stream.Err(), connect.CodeInternal, "internal server error")
}

// TestPaneWorkHostsWatchStreams checks that the Hosts Watch passes the request to the host the request names, and streams
// each delta the host gives, in order, until the watch ends cleanly.
func TestPaneWorkHostsWatchStreams(t *testing.T) {
	t.Parallel()
	deltas := []*orreryv1.WatchConversationResponse{{Seq: 1}, {Seq: 2}}
	pane := &fakePaneWork{watchDeltas: deltas}
	hosts := paneWorkHosts(t, &Fleet{Work: pane})

	request := &orreryv1.WatchConversationRequest{Pane: "%1"}
	stream, err := hosts.Watch(t.Context(), connect.NewRequest(&fleetv1.HostsWatchRequest{Host: "b", Request: request}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	t.Cleanup(func() {
		if err := stream.Close(); err != nil {
			t.Errorf("Close watch stream: %v", err)
		}
	})
	for _, want := range deltas {
		if !stream.Receive() {
			t.Fatalf("Watch streamed no delta: %v", stream.Err())
		}
		if !proto.Equal(stream.Msg(), &fleetv1.HostsWatchResponse{Delta: want}) {
			t.Errorf("Watch streamed %v, want the delta %v", stream.Msg(), want)
		}
	}
	if stream.Receive() {
		t.Errorf("Watch streamed %v after its deltas, want none", stream.Msg())
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("Watch ended with %v, want a clean end", err)
	}
	if host, _, got := pane.last(); host != "b" || !proto.Equal(got, request) {
		t.Errorf("Watch ran %v on %q, want %v on b", got, host, request)
	}
}

// TestPaneWorkHostsWatchFails checks that a Watch whose pane work fails ends its stream with the error it failed with, naming
// the host. A watch is never refused as unavailable: a host that is away or behind is waited for.
func TestPaneWorkHostsWatchFails(t *testing.T) {
	t.Parallel()
	pane := &fakePaneWork{watchErr: errors.New("the inbox refused the watch")}
	hosts := paneWorkHosts(t, &Fleet{Work: pane})

	stream, err := hosts.Watch(t.Context(), connect.NewRequest(&fleetv1.HostsWatchRequest{
		Host: "b", Request: &orreryv1.WatchConversationRequest{Pane: "%1"},
	}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	t.Cleanup(func() {
		if err := stream.Close(); err != nil {
			t.Errorf("Close watch stream: %v", err)
		}
	})
	if stream.Receive() {
		t.Errorf("Watch streamed %v, want none", stream.Msg())
	}
	wantConnectError(t, stream.Err(), connect.CodeUnknown, "watch on b: the inbox refused the watch")
}

// TestPaneWorkHostsWithoutWork checks that the Hosts Call, Send and Watch are refused as unavailable when the Fleet has no
// pane work.
func TestPaneWorkHostsWithoutWork(t *testing.T) {
	t.Parallel()
	hosts := paneWorkHosts(t, &Fleet{})
	_, err := hosts.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{Host: "b", Work: hostsPaneScreen()}))
	wantConnectError(t, err, connect.CodeUnavailable, "fleet keeper unavailable")
	_, err = hosts.Send(t.Context(), connect.NewRequest(&fleetv1.HostsSendRequest{Host: "b", Work: hostsPaneScreen()}))
	wantConnectError(t, err, connect.CodeUnavailable, "fleet keeper unavailable")
	stream, err := hosts.Watch(t.Context(), connect.NewRequest(&fleetv1.HostsWatchRequest{
		Host: "b", Request: &orreryv1.WatchConversationRequest{Pane: "%1"},
	}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	t.Cleanup(func() {
		if err := stream.Close(); err != nil {
			t.Errorf("Close watch stream: %v", err)
		}
	})
	if stream.Receive() {
		t.Errorf("Watch streamed %v, want none", stream.Msg())
	}
	wantConnectError(t, stream.Err(), connect.CodeUnavailable, "fleet keeper unavailable")
}

// TestPaneWorkHostsReportNoWatchNotFound checks that a PaneDelta the keeper refuses as naming no open watch is answered as
// connect not_found, which ends that watch on the host.
func TestPaneWorkHostsReportNoWatchNotFound(t *testing.T) {
	t.Parallel()
	fleet := fleetClient(t, &Fleet{Keeper: &watchlessKeeper{}})
	req := connect.NewRequest(&fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_PaneDelta{
		PaneDelta: &fleetv1.PaneDelta{Watch: "7", Delta: &orreryv1.WatchConversationResponse{Seq: 1}},
	}})
	req.Header().Set(protocol.HeaderHost, "b")
	_, err := fleet.Report(t.Context(), req)
	wantConnectError(t, err, connect.CodeNotFound, "report of b: no open watch for the pane delta")
}

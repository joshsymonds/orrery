package fleetagent_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/waittest"
)

// The answers that the fake Panes handler gives each pane call. Each returns a new message, so no test shares one.

// screenAnswer is the answer of a screen call.
func screenAnswer() *vadav1.ScreenResponse {
	return &vadav1.ScreenResponse{Screen: []byte("screen text")}
}

// conversationAnswer is the answer of a conversation call.
func conversationAnswer() *vadav1.ConversationResponse {
	return &vadav1.ConversationResponse{Origin: "origin"}
}

// sendTextAnswer is the answer of a send_text call.
func sendTextAnswer() *vadav1.SendTextResponse {
	return &vadav1.SendTextResponse{Queued: true}
}

// sendKeysAnswer is the answer of a send_keys call.
func sendKeysAnswer() *vadav1.SendKeysResponse {
	return &vadav1.SendKeysResponse{Queued: true}
}

// markSeenAnswer is the answer of a mark_seen call.
func markSeenAnswer() *vadav1.MarkSeenResponse {
	return &vadav1.MarkSeenResponse{Queued: true}
}

// renameAnswer is the answer of a rename call.
func renameAnswer() *vadav1.PanesRenameResponse {
	return &vadav1.PanesRenameResponse{Queued: true}
}

// pullQueuedAnswer is the answer of a pull_queued call.
func pullQueuedAnswer() *vadav1.PullQueuedResponse {
	return &vadav1.PullQueuedResponse{Text: "pulled text"}
}

// olderAnswer is the answer of an older call.
func olderAnswer() *vadav1.OlderResponse {
	return &vadav1.OlderResponse{Oldest: 4, More: true}
}

// panesService is the fake vada.v1.Panes that a host's handler serves. Each call counts once and records the request
// it was sent, and it answers with its canned answer, or with the error the test set for its method. WatchConversation
// sends the deltas the test set, and then ends, or holds until its ctx ends when hold is set. It sends on started as a
// watch begins, and on stopped as it returns.
type panesService struct {
	vadav1connect.UnimplementedPanesHandler

	mu       sync.Mutex
	calls    map[string]int
	requests map[string]proto.Message
	errs     map[string]error

	deltas  []*vadav1.WatchConversationResponse
	hold    bool
	started chan struct{}
	stopped chan struct{}
}

// newPanesService returns a panesService that has served no call.
func newPanesService() *panesService {
	return &panesService{
		calls:    make(map[string]int),
		requests: make(map[string]proto.Message),
		errs:     make(map[string]error),
		started:  make(chan struct{}, 4),
		stopped:  make(chan struct{}, 4),
	}
}

// record counts a call of method with req, and returns the error the test set for method.
func (s *panesService) record(method string, req proto.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[method]++
	s.requests[method] = req
	return s.errs[method]
}

// callCounts returns how many times each method was called.
func (s *panesService) callCounts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.calls)
}

// requestOf returns the request that method was last called with.
func (s *panesService) requestOf(method string) proto.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[method]
}

// answer records a call of method with req, and answers with ans, or with the error the test set for method.
func answer[Resp any](s *panesService, method string, req proto.Message, ans *Resp) (*connect.Response[Resp], error) {
	if err := s.record(method, req); err != nil {
		return nil, err
	}
	return connect.NewResponse(ans), nil
}

// Screen answers a screen call with screenAnswer.
func (s *panesService) Screen(_ context.Context, req *connect.Request[vadav1.ScreenRequest]) (
	*connect.Response[vadav1.ScreenResponse], error,
) {
	return answer(s, "Screen", req.Msg, screenAnswer())
}

// Conversation answers a conversation call with conversationAnswer.
func (s *panesService) Conversation(_ context.Context, req *connect.Request[vadav1.ConversationRequest]) (
	*connect.Response[vadav1.ConversationResponse], error,
) {
	return answer(s, "Conversation", req.Msg, conversationAnswer())
}

// SendText answers a send_text call with sendTextAnswer.
func (s *panesService) SendText(_ context.Context, req *connect.Request[vadav1.SendTextRequest]) (
	*connect.Response[vadav1.SendTextResponse], error,
) {
	return answer(s, "SendText", req.Msg, sendTextAnswer())
}

// SendKeys answers a send_keys call with sendKeysAnswer.
func (s *panesService) SendKeys(_ context.Context, req *connect.Request[vadav1.SendKeysRequest]) (
	*connect.Response[vadav1.SendKeysResponse], error,
) {
	return answer(s, "SendKeys", req.Msg, sendKeysAnswer())
}

// MarkSeen answers a mark_seen call with markSeenAnswer.
func (s *panesService) MarkSeen(_ context.Context, req *connect.Request[vadav1.MarkSeenRequest]) (
	*connect.Response[vadav1.MarkSeenResponse], error,
) {
	return answer(s, "MarkSeen", req.Msg, markSeenAnswer())
}

// Rename answers a rename call with renameAnswer.
func (s *panesService) Rename(_ context.Context, req *connect.Request[vadav1.PanesRenameRequest]) (
	*connect.Response[vadav1.PanesRenameResponse], error,
) {
	return answer(s, "Rename", req.Msg, renameAnswer())
}

// PullQueued answers a pull_queued call with pullQueuedAnswer.
func (s *panesService) PullQueued(_ context.Context, req *connect.Request[vadav1.PullQueuedRequest]) (
	*connect.Response[vadav1.PullQueuedResponse], error,
) {
	return answer(s, "PullQueued", req.Msg, pullQueuedAnswer())
}

// Older answers an older call with olderAnswer.
func (s *panesService) Older(_ context.Context, req *connect.Request[vadav1.OlderRequest]) (
	*connect.Response[vadav1.OlderResponse], error,
) {
	return answer(s, "Older", req.Msg, olderAnswer())
}

// WatchConversation sends the deltas the test set, then ends, or holds until ctx ends when hold is set.
func (s *panesService) WatchConversation(
	ctx context.Context,
	req *connect.Request[vadav1.WatchConversationRequest],
	stream *connect.ServerStream[vadav1.WatchConversationResponse],
) error {
	if err := s.record("WatchConversation", req.Msg); err != nil {
		return err
	}
	s.started <- struct{}{}
	defer func() { s.stopped <- struct{}{} }()
	for _, delta := range s.deltas {
		if err := stream.Send(delta); err != nil {
			return err
		}
	}
	if s.hold {
		<-ctx.Done()
	}
	return nil
}

// newPanesHost returns the HostPanes of a host whose Panes handler serves svc.
func newPanesHost(svc vadav1connect.PanesHandler) *fakePanes {
	path, handler := vadav1connect.NewPanesHandler(svc)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	return &fakePanes{handler: mux, delivered: make(chan struct{})}
}

// refusingFleet is the controller's Fleet service for the pane tests. It delivers the Take streams the test queued, and
// records each report it accepts. A report that refuse returns an error for is refused with that error.
type refusingFleet struct {
	*takeServer
	refuse func(*fleetv1.ReportRequest) error
}

// Report refuses req when refuse says so, and otherwise records it as takeServer does.
func (f *refusingFleet) Report(ctx context.Context, req *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	if f.refuse != nil {
		if err := f.refuse(req.Msg); err != nil {
			return nil, err
		}
	}
	return f.takeServer.Report(ctx, req)
}

// newPaneController returns the controller of a pane test. It delivers each of streams on the Take stream it opens, in
// order, and refuses the reports that refuse returns an error for.
func newPaneController(refuse func(*fleetv1.ReportRequest) error, streams ...takeStream) *refusingFleet {
	server := &takeServer{
		streams: make(chan takeStream, len(streams)),
		reports: make(chan *fleetv1.ReportRequest, 16),
	}
	for _, stream := range streams {
		server.streams <- stream
	}
	return &refusingFleet{takeServer: server, refuse: refuse}
}

// startPaneHost runs Take for a host that serves panes, with the folders under roots, from stateDir, over controller. It
// returns the clock the host waits on, and the function that ends Take, with the channel its error comes on. The test's
// cleanup ends Take as well.
func startPaneHost(
	t *testing.T, panes node.HostPanes, roots []string, stateDir string, controller *refusingFleet,
) (*fakeClock, context.CancelFunc, <-chan error) {
	t.Helper()
	clock := newFakeClock()
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, controller),
		Panes:    panes,
		Roots:    roots,
		Build:    testBuild,
		StateDir: stateDir,
		Clock:    clock,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	t.Cleanup(cancel)
	return clock, cancel, done
}

// endPaneHost ends the Take that cancel ends, and checks that it returned nil.
func endPaneHost(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
}

// screenWork is the screen Work with id, which asks for the screen of pane %3.
func screenWork(id string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_Screen{Screen: &vadav1.ScreenRequest{Pane: "%3"}}}
}

// sendTextWork is the send_text Work with id, which sends hello to pane %3.
func sendTextWork(id string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_SendText{
		SendText: &vadav1.SendTextRequest{Pane: "%3", Text: "hello"},
	}}
}

// watchWork is the watch_conversation Work with id 5, which watches pane %3.
func watchWork() *fleetv1.Work {
	return &fleetv1.Work{Id: "5", Kind: &fleetv1.Work_WatchConversation{
		WatchConversation: &vadav1.WatchConversationRequest{Pane: "%3"},
	}}
}

// checkFolderWork is the check_folder Work with id, which resolves dir.
func checkFolderWork(id, dir string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_CheckFolder{CheckFolder: &fleetv1.CheckFolder{Dir: dir}}}
}

// watchDelta is the delta of a watch with sequence number seq.
func watchDelta(seq int64) *vadav1.WatchConversationResponse {
	return &vadav1.WatchConversationResponse{Transcript: "/t.jsonl", Seq: seq}
}

// pushOf is the report that pushes delta to the controller as the delta numbered seq of the watch 5.
func pushOf(seq uint64, delta *vadav1.WatchConversationResponse) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_PaneDelta{
		PaneDelta: &fleetv1.PaneDelta{Watch: "5", Seq: seq, Delta: delta},
	}}
}

// TestPaneWorkHostAnswersEachCallKind checks that each pane call Work reaches the host's Panes handler once, with its
// request, and that the handler's answer comes back in the Result, named by the Work's id and the host's build.
func TestPaneWorkHostAnswersEachCallKind(t *testing.T) {
	t.Parallel()
	conversation := &vadav1.ConversationRequest{Pane: "%3", Limit: 20}
	sendKeys := &vadav1.SendKeysRequest{Pane: "%3", ExpectedSession: "target", Keys: []string{"Enter"}}
	markSeen := &vadav1.MarkSeenRequest{Pane: "%3", ExpectedSession: "target"}
	rename := &vadav1.PanesRenameRequest{Pane: "%3", Title: "api work"}
	pullQueued := &vadav1.PullQueuedRequest{Pane: "%3", ExpectedSession: "target"}
	older := &vadav1.OlderRequest{Pane: "%3", Transcript: "/t.jsonl", Before: 7, Limit: 5}
	cases := []struct {
		name   string
		work   *fleetv1.Work
		method string
		req    proto.Message
		want   *fleetv1.Result
	}{
		{
			name:   "screen",
			work:   screenWork("1"),
			method: "Screen",
			req:    &vadav1.ScreenRequest{Pane: "%3"},
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_Screen{Screen: screenAnswer()},
			},
		},
		{
			name:   "conversation",
			work:   &fleetv1.Work{Id: "1", Kind: &fleetv1.Work_Conversation{Conversation: conversation}},
			method: "Conversation",
			req:    conversation,
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild,
				Answer: &fleetv1.Result_Conversation{Conversation: conversationAnswer()},
			},
		},
		{
			name: "send_text",
			work: &fleetv1.Work{Id: "1", GuardedPane: "%3", Kind: &fleetv1.Work_SendText{
				SendText: &vadav1.SendTextRequest{ExpectedSession: "target", Text: "hello"},
			}},
			method: "SendText",
			req:    &vadav1.SendTextRequest{Pane: "%3", ExpectedSession: "target", Text: "hello"},
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_SendText{SendText: sendTextAnswer()},
			},
		},
		{
			name:   "send_keys",
			work:   &fleetv1.Work{Id: "1", Kind: &fleetv1.Work_SendKeys{SendKeys: sendKeys}},
			method: "SendKeys",
			req:    sendKeys,
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_SendKeys{SendKeys: sendKeysAnswer()},
			},
		},
		{
			name:   "mark_seen",
			work:   &fleetv1.Work{Id: "1", Kind: &fleetv1.Work_MarkSeen{MarkSeen: markSeen}},
			method: "MarkSeen",
			req:    markSeen,
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_MarkSeen{MarkSeen: markSeenAnswer()},
			},
		},
		{
			name:   "rename",
			work:   &fleetv1.Work{Id: "1", Kind: &fleetv1.Work_Rename{Rename: rename}},
			method: "Rename",
			req:    rename,
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_Rename{Rename: renameAnswer()},
			},
		},
		{
			name:   "pull_queued",
			work:   &fleetv1.Work{Id: "1", Kind: &fleetv1.Work_PullQueued{PullQueued: pullQueued}},
			method: "PullQueued",
			req:    pullQueued,
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_PullQueued{PullQueued: pullQueuedAnswer()},
			},
		},
		{
			name:   "older",
			work:   &fleetv1.Work{Id: "1", Kind: &fleetv1.Work_Older{Older: older}},
			method: "Older",
			req:    older,
			want: &fleetv1.Result{
				Id: "1", Ok: true, Build: testBuild, Answer: &fleetv1.Result_Older{Older: olderAnswer()},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			panes := newPanesService()
			controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{tc.work}, hold: true})
			_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
			got := (<-controller.reports).GetResult()
			endPaneHost(t, cancel, done)
			if !proto.Equal(got, tc.want) {
				t.Errorf("result = %v, want %v", got, tc.want)
			}
			if counts := panes.callCounts(); !maps.Equal(counts, map[string]int{tc.method: 1}) {
				t.Errorf("handler calls = %v, want one %s call", counts, tc.method)
			}
			if req := panes.requestOf(tc.method); !proto.Equal(req, tc.req) {
				t.Errorf("handler request = %v, want %v", req, tc.req)
			}
		})
	}
}

// TestPaneWorkHostAnswersAFailedCallWithItsConnectError checks that a pane call the handler fails answers a failed Result
// with the Connect code name and the message the handler failed with.
func TestPaneWorkHostAnswersAFailedCallWithItsConnectError(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	panes.errs["SendText"] = connect.NewError(connect.CodeNotFound, errors.New("no pane %3"))
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{sendTextWork("1")}, hold: true})
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	got := (<-controller.reports).GetResult()
	endPaneHost(t, cancel, done)
	want := &fleetv1.Result{
		Id:         "1",
		Build:      testBuild,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND,
		Detail:     "no pane %3",
	}
	if !proto.Equal(got, want) {
		t.Errorf("result = %v, want %v", got, want)
	}
}

// TestPaneWorkHostAnswersAPaneCallOfAHostWithNoPanes checks that a host whose Config names no Panes fails a pane call as
// unimplemented, and does not call a handler.
func TestPaneWorkHostAnswersAPaneCallOfAHostWithNoPanes(t *testing.T) {
	t.Parallel()
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{screenWork("1")}, hold: true})
	_, cancel, done := startPaneHost(t, nil, nil, t.TempDir(), controller)
	got := (<-controller.reports).GetResult()
	endPaneHost(t, cancel, done)
	want := &fleetv1.Result{
		Id:         "1",
		Build:      testBuild,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED,
		Detail:     "this host serves no panes",
	}
	if !proto.Equal(got, want) {
		t.Errorf("result = %v, want %v", got, want)
	}
}

// TestPaneWorkHostAnswersARedeliveredSendFromItsDoneFile checks that a send whose Result the controller refuses is answered
// from its done file on the next Take stream, and that the handler is not called again. The done file holds the Result
// when the controller refuses it, so the Result is stored before it is sent. The next stream sends that Result before it
// delivers anything, and the controller stores it then, so the send is not delivered again.
func TestPaneWorkHostAnswersARedeliveredSendFromItsDoneFile(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	stateDir := t.TempDir()
	send := sendTextWork("4")
	refusedCh := make(chan *fleetv1.ReportRequest, 1)
	controller := newPaneController(refuseFirstReport(refusedCh),
		takeStream{works: []*fleetv1.Work{send}},
		takeStream{hold: true},
	)
	clock, cancel, done := startPaneHost(t, newPanesHost(panes), nil, stateDir, controller)
	first := (<-refusedCh).GetResult()

	want := &fleetv1.Result{
		Id: "4", Ok: true, Build: testBuild, Answer: &fleetv1.Result_SendText{SendText: sendTextAnswer()},
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "fleet", "done", "4"))
	if err != nil {
		t.Fatalf("read the done file of work 4: %v", err)
	}
	stored := &fleetv1.Result{}
	if err = proto.Unmarshal(data, stored); err != nil {
		t.Fatalf("decode the done file of work 4: %v", err)
	}
	if !proto.Equal(stored, want) {
		t.Errorf("done file = %v, want %v", stored, want)
	}

	next := <-clock.waits
	next.ch <- time.Time{}
	second := (<-controller.reports).GetResult()
	endPaneHost(t, cancel, done)

	if !proto.Equal(first, want) {
		t.Errorf("first answer = %v, want %v", first, want)
	}
	if !proto.Equal(second, want) {
		t.Errorf("answer on the next stream = %v, want the stored %v", second, want)
	}
	if counts := panes.callCounts(); !maps.Equal(counts, map[string]int{"SendText": 1}) {
		t.Errorf("handler calls = %v, want one SendText call", counts)
	}
}

// TestPaneWorkHostCarriesAReadOutAgainWhenItIsDeliveredAgain checks that a read keeps no done file, so a screen the
// controller delivers twice reaches the handler twice.
func TestPaneWorkHostCarriesAReadOutAgainWhenItIsDeliveredAgain(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	controller := newPaneController(nil,
		takeStream{works: []*fleetv1.Work{screenWork("2"), screenWork("2")}, hold: true},
	)
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	want := &fleetv1.Result{Id: "2", Ok: true, Build: testBuild, Answer: &fleetv1.Result_Screen{Screen: screenAnswer()}}
	for i := range 2 {
		if got := (<-controller.reports).GetResult(); !proto.Equal(got, want) {
			t.Errorf("answer %d = %v, want %v", i, got, want)
		}
	}
	endPaneHost(t, cancel, done)
	if counts := panes.callCounts(); !maps.Equal(counts, map[string]int{"Screen": 2}) {
		t.Errorf("handler calls = %v, want two Screen calls", counts)
	}
}

// TestPaneWatchPushHostPushesEachDeltaInOrder checks that a watch pushes each delta the handler streams as a PaneDelta of
// the watch's id, in the order the handler sends them, and answers its Result once the handler's stream ends.
func TestPaneWatchPushHostPushesEachDeltaInOrder(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	panes.deltas = []*vadav1.WatchConversationResponse{watchDelta(1), watchDelta(2), watchDelta(3)}
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{watchWork()}, hold: true})
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	for i, delta := range panes.deltas {
		if got := <-controller.reports; !proto.Equal(got, pushOf(uint64(i+1), delta)) {
			t.Errorf("report = %v, want the delta %v pushed as number %d", got, delta, i+1)
		}
	}
	got := (<-controller.reports).GetResult()
	endPaneHost(t, cancel, done)
	want := &fleetv1.Result{Id: "5", Ok: true, Build: testBuild}
	if !proto.Equal(got, want) {
		t.Errorf("result = %v, want %v", got, want)
	}
}

// TestPaneWatchPushHostEndsTheWatchOnceAPushIsRefused checks that when the controller refuses a push, the watch stops the
// handler's stream, sends no further delta, and answers its Result.
func TestPaneWatchPushHostEndsTheWatchOnceAPushIsRefused(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	panes.deltas = []*vadav1.WatchConversationResponse{watchDelta(1), watchDelta(2)}
	panes.hold = true
	pushed := make(chan *fleetv1.ReportRequest, 4)
	refuse := func(req *fleetv1.ReportRequest) error {
		if req.GetPaneDelta() == nil {
			return nil
		}
		pushed <- req
		return connect.NewError(connect.CodeNotFound, errors.New("no open watch for the pane delta"))
	}
	controller := newPaneController(refuse, takeStream{works: []*fleetv1.Work{watchWork()}, hold: true})
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	if got := <-pushed; !proto.Equal(got, pushOf(1, panes.deltas[0])) {
		t.Errorf("refused push = %v, want the first delta pushed", got)
	}
	got := (<-controller.reports).GetResult()
	<-panes.stopped
	if n := len(pushed); n != 0 {
		t.Errorf("%d pushes after the refused one, want none", n)
	}
	want := &fleetv1.Result{Id: "5", Ok: true, Build: testBuild}
	if !proto.Equal(got, want) {
		t.Errorf("result = %v, want %v", got, want)
	}
	endPaneHost(t, cancel, done)
}

// TestPaneWatchPushHostEndsTheWatchWhenTheAgentStops checks that a watch ends its handler's stream when the agent's ctx
// ends.
func TestPaneWatchPushHostEndsTheWatchWhenTheAgentStops(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	panes.hold = true
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{watchWork()}, hold: true})
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	<-panes.started
	endPaneHost(t, cancel, done)
	<-panes.stopped
}

// TestPaneWatchPushHostStartsNoSecondWatchAndKeepsTheStream checks that a watch the controller delivers again while it
// runs starts no second watch, and that the Take stream goes on past a running watch to answer the Work after it.
func TestPaneWatchPushHostStartsNoSecondWatchAndKeepsTheStream(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	panes.hold = true
	controller := newPaneController(nil, takeStream{
		works: []*fleetv1.Work{watchWork(), watchWork(), screenWork("6")},
		hold:  true,
	})
	_, cancel, done := startPaneHost(t, newPanesHost(panes), nil, t.TempDir(), controller)
	got := (<-controller.reports).GetResult()
	want := &fleetv1.Result{Id: "6", Ok: true, Build: testBuild, Answer: &fleetv1.Result_Screen{Screen: screenAnswer()}}
	if !proto.Equal(got, want) {
		t.Errorf("result after the running watch = %v, want %v", got, want)
	}
	<-panes.started
	if n := panes.callCounts()["WatchConversation"]; n != 1 {
		t.Errorf("watch calls = %d, want one", n)
	}
	endPaneHost(t, cancel, done)
	<-panes.stopped
}

// TestStartFolderCheckedHostAcceptsAFolderUnderARoot checks that a check_folder Work answers ok with the resolved folder
// when the folder is under one of the host's roots.
func TestStartFolderCheckedHostAcceptsAFolderUnderARoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	folder := filepath.Join(root, "api")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatalf("make folder %s: %v", folder, err)
	}
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatalf("resolve folder %s: %v", folder, err)
	}
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{checkFolderWork("1", folder)}, hold: true})
	_, cancel, done := startPaneHost(t, nil, []string{root}, t.TempDir(), controller)
	got := (<-controller.reports).GetResult()
	endPaneHost(t, cancel, done)
	want := &fleetv1.Result{Id: "1", Ok: true, Build: testBuild, Folder: resolved}
	if !proto.Equal(got, want) {
		t.Errorf("result = %v, want %v", got, want)
	}
}

// TestStartFolderCheckedHostRefusesAFolderOutsideTheRoots checks that a check_folder Work answers a failed Result, with
// the refusal, for a folder that no root of the host admits.
func TestStartFolderCheckedHostRefusesAFolderOutsideTheRoots(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{checkFolderWork("1", outside)}, hold: true})
	_, cancel, done := startPaneHost(t, nil, []string{root}, t.TempDir(), controller)
	got := (<-controller.reports).GetResult()
	endPaneHost(t, cancel, done)
	want := &fleetv1.Result{
		Id:         "1",
		Build:      testBuild,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT,
		Detail:     fmt.Sprintf("node: folder %s is not under the agent's root %s", outside, root),
	}
	if !proto.Equal(got, want) {
		t.Errorf("result = %v, want %v", got, want)
	}
}

// Folder validation precedes every remote Start. A check should only resolve
// the requested path, even if a heartbeat's folder listing is unavailable.
func TestStartFolderCheckDoesNotWalkProjects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{checkFolderWork("1", root)}, hold: true})
	cfg := fleetagent.Config{StateDir: t.TempDir(), Roots: []string{root}, Folders: func([]string) []string {
		t.Error("start enumerated every project on the host")
		return nil
	}}
	cancel, done := startRecordTake(t, cfg, controller)
	got := (<-controller.reports).GetResult()
	stopRecordTake(t, cancel, done)
	if !got.GetOk() || got.GetFolder() != root {
		t.Fatalf("check folder = %v", got)
	}
}

// A cancellation report can be held up while the controller continues delivering
// new work. A Start must be able to check its folder through that backlog.
func TestStartFolderCheckPassesBlockedReports(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	release := make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	blocked := make(chan struct{})
	controller := newPaneController(func(req *fleetv1.ReportRequest) error {
		if req.GetResult().GetId() == "1" {
			close(blocked)
			<-release
		}
		return nil
	}, takeStream{works: []*fleetv1.Work{screenWork("1"), screenWork("2"), screenWork("3"), checkFolderWork("4", root)}, hold: true})
	_, cancel, done := startPaneHost(t, newPanesHost(newPanesService()), []string{root}, t.TempDir(), controller)
	defer endPaneHost(t, cancel, done)
	defer open()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-blocked:
	case <-guard:
		t.Fatal("the first report did not start")
	}
	select {
	case rep := <-controller.reports:
		if got := rep.GetResult(); got.GetId() != "4" || !got.GetOk() || got.GetFolder() != root {
			t.Fatalf("expected folder result first, got %v", got)
		}
	case <-guard:
		t.Fatal("Start waited behind blocked reports")
	}
	open()
	for _, want := range []string{"1", "2", "3"} {
		if got := (<-controller.reports).GetResult().GetId(); got != want {
			t.Fatalf("ordered report %q, want %q", got, want)
		}
	}
}

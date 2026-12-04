package fleetagent_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
)

// followWorkID is the id of the follow Work of the follow tests, and writeWorkID the id of the write Work that the stdin
// test delivers to that follow.
const (
	followWorkID = "h1"
	writeWorkID  = "h2"
)

// followPush is the push a follow's Follow is given: it sends one Output and returns the ReportResponse of its Report.
type followPush = func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error)

// followFunc is what a followHost's Follow runs: the follow work, pushing its output through push.
type followFunc func(ctx context.Context, work *fleetv1.Work, push followPush) *fleetv1.Result

// settledWrite names a write that the host was told is settled: the follow it was written to, and its id.
type settledWrite struct {
	follow string
	write  string
}

// followFailed is the Result that settles a follow whose push failed, with the push's error as its detail.
func followFailed(id string, err error) *fleetv1.Result {
	return &fleetv1.Result{Id: id, ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED, Detail: err.Error()}
}

// followHost is the HostWork of the follow tests. Its Follow counts each call and runs follow, which the test sets. Its
// Answer answers any Work ok, and its SettleWrite sends the write it is told of on settled. Link is not called in these
// tests, so the embedded nil HostWork supplies it.
type followHost struct {
	fleetagent.HostWork
	follow  followFunc
	calls   atomic.Int32
	settled chan settledWrite
}

// Answer answers work ok, which is how the stdin test's write is answered.
func (h *followHost) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// Follow counts the call, and runs the follow the test set.
func (h *followHost) Follow(ctx context.Context, work *fleetv1.Work, push followPush) *fleetv1.Result {
	h.calls.Add(1)
	return h.follow(ctx, work, push)
}

// SettleWrite sends the write that is settled on settled.
func (h *followHost) SettleWrite(follow, write string) {
	h.settled <- settledWrite{follow: follow, write: write}
}

// followServer is the controller of the follow tests. It serves Take as takeServer does, and answers each Output report
// with reply, which is the answer a holder's tender reads. Each other report is answered as takeServer answers it.
type followServer struct {
	*takeServer
	reply *fleetv1.ReportResponse
}

// Report hands an Output report to reports and answers it with reply. Any other report is answered as takeServer answers
// it.
func (s followServer) Report(ctx context.Context, req *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	if req.Msg.GetOutput() == nil {
		return s.takeServer.Report(ctx, req)
	}
	s.reports <- req.Msg
	return connect.NewResponse(s.reply), nil
}

// newFollowServer returns the controller of the follow tests, which answers each Output with reply and serves the streams
// queued, in order.
func newFollowServer(reply *fleetv1.ReportResponse, streams ...takeStream) followServer {
	server := &takeServer{
		streams: make(chan takeStream, len(streams)),
		reports: make(chan *fleetv1.ReportRequest, 16),
	}
	for _, stream := range streams {
		server.streams <- stream
	}
	return followServer{takeServer: server, reply: reply}
}

// followWork is the follow Work with id, which follows the holder of session "s" from replay_from.
func followWork(id string, replayFrom int64) *fleetv1.Work {
	return &fleetv1.Work{
		Id:   id,
		Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{Session: "s", ReplayFrom: replayFrom}},
	}
}

// startFollowTake runs a Take of the test host through fleet, with host as its HostWork, stateDir as its state directory
// and clock as its clock, in its own goroutine. It returns the Take's cancel and the channel of its return value.
func startFollowTake(
	t *testing.T, fleet fleetv1connect.FleetClient, host fleetagent.HostWork, stateDir string, clock *fakeClock,
) (context.CancelFunc, <-chan error) {
	t.Helper()
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    fleet,
		Build:    testBuild,
		StateDir: stateDir,
		Clock:    clock,
		HostWork: host,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	return cancel, done
}

// TestSessionOutputPushedAgentReports delivers a follow whose holder pushes its stdout once. The push goes to the
// controller as a Report whose body is the Output, and the ReportResponse of that Report, with its need and hold, reaches
// the follow. The follow's Result is reported after its push.
func TestSessionOutputPushedAgentReports(t *testing.T) {
	t.Parallel()
	reply := &fleetv1.ReportResponse{Need: 9, Hold: true}
	responses := make(chan *fleetv1.ReportResponse, 1)
	host := &followHost{settled: make(chan settledWrite, 4), follow: func(
		ctx context.Context, work *fleetv1.Work, push followPush,
	) *fleetv1.Result {
		resp, err := push(ctx, &fleetv1.Output{Follow: work.GetId(), Offset: 0, Data: []byte("hello")})
		if err != nil {
			return followFailed(work.GetId(), err)
		}
		responses <- resp
		return &fleetv1.Result{Id: work.GetId(), Ok: true}
	}}
	server := newFollowServer(reply, takeStream{works: []*fleetv1.Work{followWork(followWorkID, 0)}, hold: true})
	cancel, done := startFollowTake(t, newTakeClient(t, server), host, t.TempDir(), newFakeClock())
	defer cancel()

	want := &fleetv1.Output{Follow: followWorkID, Offset: 0, Data: []byte("hello")}
	if got := (<-server.reports).GetOutput(); !proto.Equal(got, want) {
		t.Fatalf("report = %v, want the output %v of follow %s", got, want, followWorkID)
	}
	if got := <-responses; !proto.Equal(got, reply) {
		t.Errorf("the follow's push got %v, want the controller's answer %v", got, reply)
	}
	if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult(followWorkID)) {
		t.Errorf("report = %v, want the Result of follow %s", got, followWorkID)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
}

// TestSessionOutputPushedAgentRestart restarts the agent in the middle of a follow. The first Take is cancelled while the
// follow waits after its push, so the follow has no Result and its started file stays. The controller delivers the follow
// again on the next Take, from a new replay_from, and the follow runs again: its push starts at that replay_from.
func TestSessionOutputPushedAgentRestart(t *testing.T) {
	t.Parallel()
	server := newFollowServer(&fleetv1.ReportResponse{},
		takeStream{works: []*fleetv1.Work{followWork(followWorkID, 0)}, hold: true},
		takeStream{works: []*fleetv1.Work{followWork(followWorkID, 7)}, hold: true},
	)
	host := &followHost{settled: make(chan settledWrite, 4), follow: func(
		ctx context.Context, work *fleetv1.Work, push followPush,
	) *fleetv1.Result {
		if _, err := push(ctx, &fleetv1.Output{
			Follow: work.GetId(), Offset: work.GetFollow().GetReplayFrom(), Data: []byte("out"),
		}); err != nil {
			return followFailed(work.GetId(), err)
		}
		<-ctx.Done()
		return &fleetv1.Result{Id: work.GetId(), Ok: true}
	}}
	stateDir := t.TempDir()
	clock := newFakeClock()

	cancel, done := startFollowTake(t, newTakeClient(t, server), host, stateDir, clock)
	first := &fleetv1.Output{Follow: followWorkID, Offset: 0, Data: []byte("out")}
	if got := (<-server.reports).GetOutput(); !proto.Equal(got, first) {
		t.Fatalf("first push = %v, want %v", got, first)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("first Take: %v", err)
	}
	if names := recordNames(t, stateDir, "started"); len(names) != 1 || names[0] != followWorkID {
		t.Errorf("started directory holds %v after the restart, want the follow %s kept", names, followWorkID)
	}

	cancel, done = startFollowTake(t, newTakeClient(t, server), host, stateDir, clock)
	want := &fleetv1.Output{Follow: followWorkID, Offset: 7, Data: []byte("out")}
	if got := (<-server.reports).GetOutput(); !proto.Equal(got, want) {
		t.Errorf("push after the restart = %v, want %v from the follow's replay_from", got, want)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("second Take: %v", err)
	}
	if n := host.calls.Load(); n != 2 {
		t.Errorf("the host ran the follow %d times, want twice: before the restart and after it", n)
	}
}

// TestSessionOutputPushedAgentTakeDrops drops the Take stream while a follow runs. The follow goes on: its second push
// reaches the controller through Report while no stream is open. The follow that the next stream delivers joins the
// running one, so the host runs one follow only.
func TestSessionOutputPushedAgentTakeDrops(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	host := &followHost{settled: make(chan settledWrite, 4), follow: func(
		ctx context.Context, work *fleetv1.Work, push followPush,
	) *fleetv1.Result {
		if _, err := push(ctx, &fleetv1.Output{Follow: work.GetId(), Offset: 0, Data: []byte("first")}); err != nil {
			return followFailed(work.GetId(), err)
		}
		<-release
		if _, err := push(ctx, &fleetv1.Output{Follow: work.GetId(), Offset: 5, Data: []byte("second")}); err != nil {
			return followFailed(work.GetId(), err)
		}
		return &fleetv1.Result{Id: work.GetId(), Ok: true}
	}}
	// Each stream ends at once, which is the controller dropping it. The second delivers the follow again.
	server := newFollowServer(&fleetv1.ReportResponse{},
		takeStream{works: []*fleetv1.Work{followWork(followWorkID, 0)}},
		takeStream{works: []*fleetv1.Work{followWork(followWorkID, 0)}},
	)
	clock := newFakeClock()
	cancel, done := startFollowTake(t, newTakeClient(t, server), host, t.TempDir(), clock)
	defer cancel()

	first := &fleetv1.Output{Follow: followWorkID, Offset: 0, Data: []byte("first")}
	if got := (<-server.reports).GetOutput(); !proto.Equal(got, first) {
		t.Fatalf("first push = %v, want %v", got, first)
	}
	// The first stream has ended, and the Take waits to reconnect. The reconnect delivers the follow again, then ends.
	(<-clock.waits).ch <- time.Time{}
	// The second stream has ended too, and the Take waits to reconnect again. The redelivered follow was handled first.
	<-clock.waits
	close(release)

	second := &fleetv1.Output{Follow: followWorkID, Offset: 5, Data: []byte("second")}
	if got := (<-server.reports).GetOutput(); !proto.Equal(got, second) {
		t.Errorf("second push = %v, want %v, pushed with no stream open", got, second)
	}
	if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult(followWorkID)) {
		t.Errorf("report = %v, want the Result of follow %s", got, followWorkID)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if n := host.calls.Load(); n != 1 {
		t.Errorf("the host ran the follow %d times, want once: the redelivered follow joins the running one", n)
	}
}

// TestStdinWriteOnceAgentSettled delivers a write to a follow. Once the write's Result has been reported, the write's
// follow is told that the write is settled, so that its holder forgets the write's id. It is told once.
func TestStdinWriteOnceAgentSettled(t *testing.T) {
	t.Parallel()
	write := &fleetv1.Work{Id: writeWorkID, Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{
		Follow: followWorkID, WriteId: "w1", Data: []byte("y\n"),
	}}}
	server := newFollowServer(&fleetv1.ReportResponse{}, takeStream{works: []*fleetv1.Work{write}, hold: true})
	host := &followHost{settled: make(chan settledWrite, 4)}
	// acked signals each Report the controller accepts, so the Take is cancelled only once the write's Result is stored.
	acked := make(chan string, 4)
	cancel, done := startFollowTake(t, ackedClient{FleetClient: newTakeClient(t, server), acked: acked}, host,
		t.TempDir(), newFakeClock())
	defer cancel()

	if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult(writeWorkID)) {
		t.Fatalf("report = %v, want the Result of write %s", got, writeWorkID)
	}
	<-acked
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	// Take returns once the write's run has settled its item, so the settle of the reported write has been sent by now.
	if n := len(host.settled); n != 1 {
		t.Fatalf("%d writes settled, want the one write settled once", n)
	}
	if got := <-host.settled; got != (settledWrite{follow: followWorkID, write: "w1"}) {
		t.Errorf("settled write = %v, want write w1 of follow %s", got, followWorkID)
	}
}

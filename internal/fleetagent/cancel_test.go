package fleetagent_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// carryHostWork is the HostWork of the cancel tests. Its Answer of a command counts the carry-out and signals started, and then
// waits until release is closed or its ctx ends. When ctx ends first it signals ended, and it answers an ok Result, which the
// node must not send for a run that a cancel ended. Any other Work is answered at once. Link is not called in these tests, so
// the embedded nil HostWork supplies it.
type carryHostWork struct {
	fleetagent.HostWork
	carried atomic.Int64
	started chan struct{}
	ended   chan struct{}
	release chan struct{}
}

// newCarryHostWork returns a carryHostWork whose run waits for release.
func newCarryHostWork() *carryHostWork {
	return &carryHostWork{started: make(chan struct{}, 4), ended: make(chan struct{}, 4), release: make(chan struct{})}
}

// Answer answers work as carryHostWork describes.
func (h *carryHostWork) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	if work.GetCommand() != nil {
		h.carried.Add(1)
		h.started <- struct{}{}
		select {
		case <-h.release:
		case <-ctx.Done():
			h.ended <- struct{}{}
		}
	}
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// cancelRunWork returns the command host-work item with id, whose run the cancel tests start.
func cancelRunWork(id string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_Command{Command: &fleetv1.Command{
		Command: &fleetv1.CommandSpec{Dir: "/", Argv: []string{"true"}},
	}}}
}

// startCancelTake runs a Take of the test host over server, with host as its HostWork and clock as its clock, in its own
// goroutine. It returns the Take's cancel and the channel of its return value.
func startCancelTake(
	t *testing.T,
	server *takeServer,
	host fleetagent.HostWork,
	clock *fakeClock,
) (context.CancelFunc, <-chan error) {
	t.Helper()
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    clock,
		HostWork: host,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	return cancel, done
}

// TestFleetWorkDurableCancelStopsRun checks that a cancel which names a live run stops it, that the item is answered
// canceled in place of the Result the run returned, and that the cancel is answered ok. The run is started on a stream that
// ends, so the cancel comes on the stream the Take reopens, and the run is carried out once.
func TestFleetWorkDurableCancelStopsRun(t *testing.T) {
	t.Parallel()
	const runID, cancelID = "11", "12"
	cancelWork := &fleetv1.Work{Id: cancelID, Kind: &fleetv1.Work_Cancel{Cancel: &fleetv1.Cancel{Work: runID}}}
	server := &takeServer{streams: make(chan takeStream, 2), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: []*fleetv1.Work{cancelRunWork(runID)}}
	server.streams <- takeStream{works: []*fleetv1.Work{cancelWork}, hold: true}
	host := newCarryHostWork()
	clock := newFakeClock()
	stopTake, done := startCancelTake(t, server, host, clock)

	<-host.started
	(<-clock.waits).ch <- time.Time{}
	reports := map[string]*fleetv1.Result{}
	for range 2 {
		got := (<-server.reports).GetResult()
		reports[got.GetId()] = got
	}
	stopTake()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}

	stopped := reports[runID]
	if stopped == nil || stopped.GetOk() || stopped.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_CANCELED ||
		stopped.GetCode() != connect.CodeCanceled.String() || !strings.Contains(stopped.GetDetail(), "the controller cancelled") ||
		stopped.GetBuild() != testBuild {
		t.Errorf("answer to run %s = %v, want a canceled Result that says the controller cancelled it", runID, stopped)
	}
	if got := reports[cancelID]; !proto.Equal(got, &fleetv1.Result{Id: cancelID, Ok: true, Build: testBuild}) {
		t.Errorf("answer to cancel %s = %v, want an ok Result", cancelID, got)
	}
	if n := host.carried.Load(); n != 1 {
		t.Errorf("run %s was carried out %d times, want once", runID, n)
	}
}

// TestFleetWorkDurableCancelUnstartedItem checks that a cancel which names an item the node has not run answers that item
// canceled, without carrying anything out, and then answers the cancel ok. Both answers are sent in that order.
func TestFleetWorkDurableCancelUnstartedItem(t *testing.T) {
	t.Parallel()
	const itemID, cancelID = "21", "22"
	cancelWork := &fleetv1.Work{Id: cancelID, Kind: &fleetv1.Work_Cancel{Cancel: &fleetv1.Cancel{Work: itemID}}}
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: []*fleetv1.Work{cancelWork}, hold: true}
	host := newCarryHostWork()
	stopTake, done := startCancelTake(t, server, host, newFakeClock())

	item := (<-server.reports).GetResult()
	answer := (<-server.reports).GetResult()
	stopTake()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}

	if item.GetId() != itemID || item.GetOk() || item.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_CANCELED ||
		!strings.Contains(item.GetDetail(), "the controller cancelled") || item.GetBuild() != testBuild {
		t.Errorf("first report = %v, want a canceled Result of item %s", item, itemID)
	}
	if !proto.Equal(answer, &fleetv1.Result{Id: cancelID, Ok: true, Build: testBuild}) {
		t.Errorf("second report = %v, want the ok Result of cancel %s", answer, cancelID)
	}
	if n := host.carried.Load(); n != 0 {
		t.Errorf("the unstarted item was carried out %d times, want none", n)
	}
}

// TestFleetWorkDurableRunOutlivesStream checks that a run goes on after the Take stream that delivered it has ended: the
// run is not ended with its stream, and its Result is sent once it finishes.
func TestFleetWorkDurableRunOutlivesStream(t *testing.T) {
	t.Parallel()
	const runID = "31"
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	// The stream is not held, so the controller ends it once the run is delivered.
	server.streams <- takeStream{works: []*fleetv1.Work{cancelRunWork(runID)}}
	host := newCarryHostWork()
	clock := newFakeClock()
	stopTake, done := startCancelTake(t, server, host, clock)

	<-host.started
	// The stream has ended once the Take waits to reconnect. The run must not have ended with it.
	<-clock.waits
	close(host.release)
	select {
	case req := <-server.reports:
		if got := req.GetResult(); !proto.Equal(got, &fleetv1.Result{Id: runID, Ok: true, Build: testBuild}) {
			t.Errorf("report = %v, want the Result of run %s", got, runID)
		}
	case <-host.ended:
		t.Fatalf("run %s ended with its stream, want it to go on", runID)
	}
	stopTake()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if n := host.carried.Load(); n != 1 {
		t.Errorf("run %s was carried out %d times, want once", runID, n)
	}
}

// TestFleetWorkDurableRedeliveryJoinsRun checks that a Work delivered on a new stream while its run is live joins that run:
// the run is carried out once, and its Result is the one report of the item. The sentinel Work after the redelivery is
// answered synchronously on the stream, so its report shows the redelivery has been handled.
func TestFleetWorkDurableRedeliveryJoinsRun(t *testing.T) {
	t.Parallel()
	const runID, sentinelID = "41", "42"
	server := &takeServer{streams: make(chan takeStream, 2), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: []*fleetv1.Work{cancelRunWork(runID)}}
	// The sentinel has no kind, so this host answers it at once with a failed Result that names its kind.
	server.streams <- takeStream{
		works: []*fleetv1.Work{cancelRunWork(runID), {Id: sentinelID}},
		hold:  true,
	}
	host := newCarryHostWork()
	clock := newFakeClock()
	stopTake, done := startCancelTake(t, server, host, clock)

	<-host.started
	(<-clock.waits).ch <- time.Time{}
	if got := (<-server.reports).GetResult(); got.GetId() != sentinelID {
		t.Fatalf("first report = %v, want the sentinel %s answered after the redelivered run", got, sentinelID)
	}
	close(host.release)
	got := (<-server.reports).GetResult()
	stopTake()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if !proto.Equal(got, &fleetv1.Result{Id: runID, Ok: true, Build: testBuild}) {
		t.Errorf("report of run %s = %v, want its Result", runID, got)
	}
	if n := host.carried.Load(); n != 1 {
		t.Errorf("run %s was carried out %d times, want once", runID, n)
	}
}

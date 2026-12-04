package fleetagent_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
)

// blockedWorkID is the id of the host-work item of the concurrency test that does not finish until it is released, and
// quickWorkID the id of the one that is delivered after it.
const (
	blockedWorkID = "h1"
	quickWorkID   = "h2"
	launchWorkID  = "h3"
)

// blockingHostWork is the HostWork of the concurrency test. Its Answer of blockedWorkID signals started, and then waits
// until release is closed. Any other Work is answered at once. Follow is not called in these tests, so the embedded nil
// HostWork supplies it.
type blockingHostWork struct {
	fleetagent.HostWork
	started chan struct{}
	release chan struct{}
}

// Answer answers work as blockingHostWork describes.
func (h blockingHostWork) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	if work.GetId() == blockedWorkID {
		h.started <- struct{}{}
		<-h.release
	}
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// hostWorkResult is the ok Result that the host answers the host-work item id with: the id, and the build the host runs.
func hostWorkResult(id string) *fleetv1.Result {
	return &fleetv1.Result{Id: id, Ok: true, Build: testBuild}
}

// ackedClient is the controller client of the concurrency test. Each Report that the controller accepts is signaled on acked,
// with the id of its Result, so the test ends the Take only once the controller has stored each Result.
type ackedClient struct {
	fleetv1connect.FleetClient
	acked chan string
}

// Report makes the Report, and signals the id of its Result on acked when the controller accepts it.
func (c ackedClient) Report(ctx context.Context, req *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	resp, err := c.FleetClient.Report(ctx, req)
	if err == nil {
		c.acked <- req.Msg.GetResult().GetId()
	}
	return resp, err
}

// TestTakeHostWorkConcurrent delivers a host-work item that does not finish, and then a host-work item after it. The later
// item is answered and sent while the earlier one is still running. The test sees that through signals: the earlier item's
// Answer signals that it has started and waits for release, and the later item's Result is received before release is
// closed. Once the controller has accepted each Result, neither item keeps a started or done file.
func TestTakeHostWorkConcurrent(t *testing.T) {
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	blocked := &fleetv1.Work{Id: blockedWorkID, Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: "s"}}}
	quick := &fleetv1.Work{Id: quickWorkID, Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
	server.streams <- takeStream{works: []*fleetv1.Work{blocked, quick}, hold: true}
	host := blockingHostWork{started: make(chan struct{}), release: make(chan struct{})}
	stateDir := t.TempDir()
	acked := make(chan string, 2)
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    ackedClient{FleetClient: newTakeClient(t, server), acked: acked},
		Build:    testBuild,
		StateDir: stateDir,
		Clock:    newFakeClock(),
		HostWork: host,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()

	<-host.started
	if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult(quickWorkID)) {
		t.Fatalf("first report = %v, want the Result of work %s", got, quickWorkID)
	}
	close(host.release)
	if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult(blockedWorkID)) {
		t.Fatalf("second report = %v, want the Result of work %s", got, blockedWorkID)
	}
	// Both Results are accepted before the Take is cancelled: a Report cut short by the cancel would keep its records.
	for range 2 {
		<-acked
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	for _, dir := range []string{"started", "done"} {
		if names := recordNames(t, stateDir, dir); len(names) != 0 {
			t.Errorf("%s directory holds %v after the controller stored the results, want none", dir, names)
		}
	}
}

// TestTakeHostWorkUnimplemented delivers a launch to a host whose Take has no HostWork. The launch is answered failed with
// code unimplemented, its detail names the kind, and the Result carries the host's build.
func TestTakeHostWorkUnimplemented(t *testing.T) {
	// The host-work goroutine may log after the test has cancelled Take, so this run keeps the default discard logger:
	// a shared buffer read here would race with that log.
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	launch := &fleetv1.Work{Id: launchWorkID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{Session: "s"}}}
	server.streams <- takeStream{works: []*fleetv1.Work{launch}, hold: true}
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    newFakeClock(),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	got := (<-server.reports).GetResult()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if got.GetId() != launchWorkID || got.GetOk() ||
		got.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED ||
		!strings.Contains(got.GetDetail(), "launch") ||
		got.GetBuild() != testBuild {
		t.Errorf("answer = %v, want a failed unimplemented Result of work %s that names the launch kind",
			got, launchWorkID)
	}
}

// endingHostWork is the HostWork of the run tests. Its Answer of a command blocks until its ctx ends, then records the id of
// the command on ended, and returns its Result. Any other Work is answered at once. Link is not called in these tests, so the
// embedded nil HostWork supplies it.
type endingHostWork struct {
	fleetagent.HostWork
	ended chan string
}

// Answer answers work as endingHostWork describes.
func (h endingHostWork) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	if work.GetCommand() != nil {
		<-ctx.Done()
		h.ended <- work.GetId()
	}
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// startRunTake runs a Take of the test host over server, with host as its HostWork, in its own goroutine. It returns the
// Take's cancel and the channel of its return value.
func startRunTake(t *testing.T, server *takeServer, host fleetagent.HostWork) (context.CancelFunc, <-chan error) {
	t.Helper()
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    newFakeClock(),
		HostWork: host,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	return cancel, done
}

// TestHostWorkRunEnds checks that a host-work run that finishes on its own reports its Result, and that a cancel which names
// an item that has been given its Result sends no second Result for it: the cancel is answered ok, and nothing else is sent.
// The stream that delivers a cancel is opened after the item's Result has been reported.
func TestHostWorkRunEnds(t *testing.T) {
	t.Parallel()
	t.Run("cancel_after_result_sends_no_second_result", func(t *testing.T) {
		t.Parallel()
		quick := &fleetv1.Work{Id: "h1", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		cancelWork := &fleetv1.Work{Id: "h2", Kind: &fleetv1.Work_Cancel{Cancel: &fleetv1.Cancel{Work: "h1"}}}
		server := &takeServer{streams: make(chan takeStream, 2), reports: make(chan *fleetv1.ReportRequest, 16)}
		server.streams <- takeStream{works: []*fleetv1.Work{quick}}
		server.streams <- takeStream{works: []*fleetv1.Work{cancelWork}, hold: true}
		clock := newFakeClock()
		cfg := fleetagent.Config{
			Host:     testHost,
			Fleet:    newTakeClient(t, server),
			Build:    testBuild,
			StateDir: t.TempDir(),
			Clock:    clock,
			HostWork: endingHostWork{ended: make(chan string, 1)},
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- fleetagent.Take(ctx, cfg) }()
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h1")) {
			t.Fatalf("first report = %v, want the Result of work h1", got)
		}
		// The first stream has ended, and the Take waits to reconnect. The reconnect delivers the cancel, which finds h1 given.
		(<-clock.waits).ch <- time.Time{}
		got := (<-server.reports).GetResult()
		if got.GetId() != "h2" || !got.GetOk() || got.GetBuild() != testBuild {
			t.Fatalf("second report = %v, want the ok Result of the cancel h2 and no second Result of h1", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
	t.Run("finished_run_reports_result", func(t *testing.T) {
		t.Parallel()
		quick := &fleetv1.Work{Id: "h1", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
		server.streams <- takeStream{works: []*fleetv1.Work{quick}, hold: true}
		cancel, done := startRunTake(t, server, endingHostWork{ended: make(chan string, 1)})
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h1")) {
			t.Fatalf("report = %v, want the Result of work h1", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
}

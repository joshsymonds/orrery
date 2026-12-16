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

// answerCounter is a HostWork that signals the id of each work it answers on answered, before it answers the work through the
// HostWork it wraps. The test counts on answered how many works the host carried out.
type answerCounter struct {
	fleetagent.HostWork
	answered chan string
}

// Answer signals the id of work on answered, and answers work through the HostWork it wraps.
func (h answerCounter) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	h.answered <- work.GetId()
	return h.HostWork.Answer(ctx, work)
}

// requireSettledCopy checks that got is the already-settled answer to a copy of the Work id, which the controller had settled
// already: it is not ok, its result_code is already exists, it names the build the host runs, and it carries no answer of its
// own. So it sends nothing of the Result the controller stored.
func requireSettledCopy(t *testing.T, got *fleetv1.Result, id string) {
	t.Helper()
	if got.GetId() != id || got.GetOk() || got.GetAnswer() != nil ||
		got.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_ALREADY_EXISTS || got.GetBuild() != testBuild {
		t.Fatalf(
			"report = %v, want the already-settled Result of work %s: not ok, result_code already exists, no answer",
			got,
			id,
		)
	}
}

// TestAckedItemIsNotAnsweredAgain checks what a copy of a host-work item whose Result the controller has stored does. The
// controller settled the item and ignores a second Result for it, so a copy is answered with a compact already-settled Result,
// which is not ok and carries no answer of its own: the stored Result is not sent again. The copy is not carried out again, so
// the item runs once. A copy of an item the node has not acked, under another id, or under a spelling of an acked id that is
// not canonical, is a different item and is carried out.
func TestAckedItemIsNotAnsweredAgain(t *testing.T) {
	t.Parallel()
	// startAcked runs a Take whose first stream delivers the item h1 and whose second delivers second. It returns the Take's
	// cancel and its return value, the server, the channel that signals each id whose records are removed, the clock, and the
	// channel that signals each id the host carries out (see answerCounter).
	startAcked := func(t *testing.T, second []*fleetv1.Work) (
		context.CancelFunc, <-chan error, *takeServer, <-chan string, *fakeClock, <-chan string,
	) {
		t.Helper()
		quick := &fleetv1.Work{Id: "h1", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		server := &takeServer{streams: make(chan takeStream, 2), reports: make(chan *fleetv1.ReportRequest, 16)}
		server.streams <- takeStream{works: []*fleetv1.Work{quick}}
		server.streams <- takeStream{works: second, hold: true}
		removed := make(chan string, 16)
		answered := make(chan string, 16)
		clock := newFakeClock()
		cfg := fleetagent.Config{
			Host:     testHost,
			Fleet:    newTakeClient(t, server),
			Build:    testBuild,
			StateDir: t.TempDir(),
			Clock:    clock,
			HostWork: answerCounter{
				HostWork: endingHostWork{ended: make(chan string, 1)}, answered: answered,
			},
			RecordsRemoved: func(id string) { removed <- id },
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- fleetagent.Take(ctx, cfg) }()
		return cancel, done, server, removed, clock, answered
	}
	t.Run("repeated_copies_are_answered_settled", func(t *testing.T) {
		t.Parallel()
		quick := &fleetv1.Work{Id: "h1", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		probe := &fleetv1.Work{Id: "h3", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		cancel, done, server, removed, clock, answered := startAcked(t, []*fleetv1.Work{quick, quick, probe})
		defer cancel()
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h1")) {
			t.Fatalf("first report = %v, want the Result of work h1", got)
		}
		// The records of h1 are removed once its Result is stored, so the copies below follow the stored Result.
		if id := <-removed; id != "h1" {
			t.Fatalf("records removed for %s, want h1", id)
		}
		// The reconnect delivers two copies of h1, then h3. Each copy is answered already settled, and h3 is then reported.
		(<-clock.waits).ch <- time.Time{}
		requireSettledCopy(t, (<-server.reports).GetResult(), "h1")
		requireSettledCopy(t, (<-server.reports).GetResult(), "h1")
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h3")) {
			t.Fatalf("report after the copies of h1 = %v, want the Result of h3", got)
		}
		// h1 was carried out once, before the copies, and h3 once: a copy of h1 runs nothing.
		if n := len(answered); n != 2 {
			t.Fatalf("the host carried out %d works, want 2: h1 once and h3 once", n)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
	t.Run("repeated_copies_of_acked_cancel_are_answered_settled", func(t *testing.T) {
		t.Parallel()
		cancelWork := &fleetv1.Work{Id: "h2", Kind: &fleetv1.Work_Cancel{Cancel: &fleetv1.Cancel{Work: "h1"}}}
		probe := &fleetv1.Work{Id: "h3", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		cancel, done, server, removed, clock, answered := startAcked(t, []*fleetv1.Work{cancelWork, cancelWork, probe})
		defer cancel()
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h1")) {
			t.Fatalf("first report = %v, want the Result of work h1", got)
		}
		if id := <-removed; id != "h1" {
			t.Fatalf("records removed for %s, want h1", id)
		}
		(<-clock.waits).ch <- time.Time{}
		// The cancel of h1 is answered ok once. Its copy is answered already settled, and not canceled h1 again: then h3.
		if got := (<-server.reports).GetResult(); got.GetId() != "h2" || !got.GetOk() {
			t.Fatalf("report after the cancel = %v, want the ok Result of the cancel h2", got)
		}
		requireSettledCopy(t, (<-server.reports).GetResult(), "h2")
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h3")) {
			t.Fatalf("report after the copy of h2 = %v, want the Result of h3", got)
		}
		if n := len(answered); n != 2 {
			t.Fatalf("the host carried out %d works, want 2: h1 once and h3 once", n)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
	t.Run("noncanonical_and_unseen_ids_are_carried_out", func(t *testing.T) {
		t.Parallel()
		// h01 spells the number of the acked h1 without canonical digits, so it is another item. h9 was never seen.
		spelled := &fleetv1.Work{Id: "h01", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		unseen := &fleetv1.Work{Id: "h9", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		cancel, done, server, removed, clock, _ := startAcked(t, []*fleetv1.Work{spelled, unseen})
		defer cancel()
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h1")) {
			t.Fatalf("first report = %v, want the Result of work h1", got)
		}
		if id := <-removed; id != "h1" {
			t.Fatalf("records removed for %s, want h1", id)
		}
		(<-clock.waits).ch <- time.Time{}
		// The two items run on their own goroutines, so their reports may come in either order.
		got := map[string]bool{}
		for range 2 {
			r := (<-server.reports).GetResult()
			if !r.GetOk() {
				t.Fatalf("report = %v, want the ok Result of its item", r)
			}
			got[r.GetId()] = true
		}
		if !got["h01"] || !got["h9"] {
			t.Fatalf("reports for %v, want h01 and h9 each carried out once", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
}

// appliedWrites is the HostWork of the write-copy test. Its Answer of a write records the write's id on applied, which is how the
// test counts the applications of a write, and answers the write ok. Follow and SettleWrite are not used here, so the embedded nil
// HostWork supplies them.
type appliedWrites struct {
	fleetagent.HostWork
	applied chan string
}

// Answer records the write id of work as applied, and answers work ok.
func (h appliedWrites) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	h.applied <- work.GetWrite().GetWriteId()
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// A write can reach a restarted agent before its live follow has attached.
type attachingFollow struct{ *followHost }

func (h attachingFollow) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	if work.GetId() == blockedWorkID {
		return &fleetv1.Result{Id: work.GetId(), ResultCode: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND}
	}
	return h.followHost.Answer(ctx, work)
}

func TestWriteBeforeFollowDoesNotSettleRetry(t *testing.T) {
	t.Parallel()
	write := &fleetv1.Work_Write{Write: &fleetv1.Write{Follow: followWorkID, WriteId: "w1", Data: []byte("a\n")}}
	first := &fleetv1.Work{Id: blockedWorkID, Kind: write}
	retry := &fleetv1.Work{Id: quickWorkID, Kind: write}
	server := newFollowServer(&fleetv1.ReportResponse{}, takeStream{works: []*fleetv1.Work{first}},
		takeStream{works: []*fleetv1.Work{retry}, hold: true})
	host := attachingFollow{&followHost{settled: make(chan settledWrite, 2)}}
	clock := newFakeClock()
	reported := make(chan struct{}, 2)
	cfg := fleetagent.Config{Host: testHost, Fleet: newTakeClient(t, server), Build: testBuild,
		StateDir: t.TempDir(), Clock: clock, HostWork: host,
		AfterSettle: func(*fleetv1.Work) { reported <- struct{}{} },
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	got := (<-server.reports).GetResult()
	if got.GetOk() || got.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_NOT_FOUND {
		t.Fatalf("first write: %v, want no live follow", got)
	}
	<-reported
	if len(host.settled) != 0 {
		t.Error("the holder was told to forget a write that never reached it")
	}
	(<-clock.waits).ch <- time.Time{}
	if applied := (<-server.reports).GetResult(); !proto.Equal(applied, hostWorkResult(quickWorkID)) {
		t.Fatalf("retry: %v, want a newly applied write", applied)
	}
	<-reported
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(host.settled) != 1 || <-host.settled != (settledWrite{follow: followWorkID, write: "w1"}) {
		t.Fatal("only the successful retry must settle w1")
	}
}

// TestWriteCopyUnderLaterItemAppliedOnce delivers a write, and once its Result has been stored and reported, delivers a copy of it:
// a second write item with a higher id and the same write id, as a controller that restarts resends a prompt whose write is still
// in flight. The copy is answered ok as a duplicate, and the write is applied once.
func TestWriteCopyUnderLaterItemAppliedOnce(t *testing.T) {
	t.Parallel()
	write := func(id string) *fleetv1.Work {
		return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{
			Follow: "f1", WriteId: "w1", Data: []byte("a\n"),
		}}}
	}
	server := &takeServer{streams: make(chan takeStream, 2), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: []*fleetv1.Work{write("h1")}}
	server.streams <- takeStream{works: []*fleetv1.Work{write("h2")}, hold: true}
	host := appliedWrites{applied: make(chan string, 4)}
	// settled signals once the first write's Result is stored and sent, and its follow is told the write is settled.
	settled := make(chan struct{}, 2)
	clock := newFakeClock()
	cfg := fleetagent.Config{
		Host:        testHost,
		Fleet:       newTakeClient(t, server),
		Build:       testBuild,
		StateDir:    t.TempDir(),
		Clock:       clock,
		HostWork:    host,
		AfterSettle: func(*fleetv1.Work) { settled <- struct{}{} },
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()

	if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h1")) {
		t.Fatalf("first report = %v, want the ok Result of write h1", got)
	}
	<-settled
	(<-clock.waits).ch <- time.Time{}
	got := (<-server.reports).GetResult()
	want := &fleetv1.Result{
		Id: "h2", Ok: true, Build: testBuild,
		Answer: &fleetv1.Result_Write{Write: &fleetv1.WriteAnswer{Duplicate: true}},
	}
	if !proto.Equal(got, want) {
		t.Errorf("copy report = %v, want the ok duplicate Result %v of write h2", got, want)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if n := len(host.applied); n != 1 {
		t.Errorf("write w1 was applied %d times, want once", n)
	}
}

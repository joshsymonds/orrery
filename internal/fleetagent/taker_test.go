package fleetagent_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/node"
)

// carryLine is the text of the log line the agent writes each time it carries a Work out. A Work that the done files
// answer writes none.
const carryLine = "carrying out work"

// folderID is the id of the check_folder Work that the take tests deliver.
const folderID = "7"

// takeStream is one Take stream that the fake controller serves: the works it sends, and whether it holds the stream
// open after them. A stream that is not held ends at once, which is a break of the stream. ended, when set, is closed
// once a held stream ends, which is when the host closes it.
type takeStream struct {
	works     []*fleetv1.Work
	hold      bool
	ended     chan struct{}
	beforeEnd func()
}

// takeServer is the controller's Fleet service as a host's Take calls it. Take serves the next takeStream the test
// queued, and Report hands each request to reports. ReportSeen, ReportRead, ReportInput and WatchDesk are not served, so
// they fail.
type takeServer struct {
	streams chan takeStream
	reports chan *fleetv1.ReportRequest
}

// Take serves the next takeStream the test queued. It returns when ctx ends, or at once after the works of a stream
// that is not held.
func (s *takeServer) Take(
	ctx context.Context,
	_ *connect.Request[fleetv1.TakeRequest],
	stream *connect.ServerStream[fleetv1.TakeResponse],
) error {
	var next takeStream
	select {
	case <-ctx.Done():
		return nil
	case next = <-s.streams:
	}
	for _, work := range next.works {
		if err := stream.Send(&fleetv1.TakeResponse{Work: work}); err != nil {
			return err
		}
	}
	if next.beforeEnd != nil {
		next.beforeEnd()
	}
	if next.hold {
		<-ctx.Done()
		if next.ended != nil {
			close(next.ended)
		}
	}
	return nil
}

// Report hands the request to reports, and answers success.
func (s *takeServer) Report(_ context.Context, req *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	s.reports <- req.Msg
	return connect.NewResponse(&fleetv1.ReportResponse{}), nil
}

// ReportSeen is not served by the take test's controller, so it fails.
func (s *takeServer) ReportSeen(context.Context, *connect.Request[fleetv1.ReportSeenRequest]) (
	*connect.Response[fleetv1.ReportSeenResponse], error,
) {
	return nil, errors.New("fleetagent test: ReportSeen is not served")
}

// ReportRead is not served by the take test's controller, so it fails.
func (s *takeServer) ReportRead(context.Context, *connect.Request[fleetv1.ReportReadRequest]) (
	*connect.Response[fleetv1.ReportReadResponse], error,
) {
	return nil, errors.New("fleetagent test: ReportRead is not served")
}

// ReportInput is not served by the take test's controller, so it fails.
func (s *takeServer) ReportInput(context.Context, *connect.Request[fleetv1.ReportInputRequest]) (
	*connect.Response[fleetv1.ReportInputResponse], error,
) {
	return nil, errors.New("fleetagent test: ReportInput is not served")
}

// PaneSends is not served by the take test's controller, so it fails.
func (s *takeServer) PaneSends(context.Context, *connect.Request[fleetv1.PaneSendsRequest]) (
	*connect.Response[fleetv1.PaneSendsResponse], error,
) {
	return nil, errors.New("fleetagent test: PaneSends is not served")
}

// WatchDesk is not served by the take test's controller, so it fails.
func (s *takeServer) WatchDesk(
	context.Context,
	*connect.Request[fleetv1.WatchDeskRequest],
	*connect.ServerStream[fleetv1.WatchDeskResponse],
) error {
	return errors.New("fleetagent test: WatchDesk is not served")
}

// newTakeClient serves server over HTTP, and returns the client of it, so that each Take and Report reaches the server
// as the agent sends it.
func newTakeClient(t *testing.T, server fleetv1connect.FleetHandler) fleetv1connect.FleetClient {
	t.Helper()
	path, handler := fleetv1connect.NewFleetHandler(server)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fleetv1connect.NewFleetClient(srv.Client(), srv.URL)
}

// folderWork is the check_folder Work with folderID. The take tests' host has no roots, so it refuses the folder.
func folderWork() *fleetv1.Work {
	return &fleetv1.Work{Id: folderID, Kind: &fleetv1.Work_CheckFolder{CheckFolder: &fleetv1.CheckFolder{Dir: "/work"}}}
}

// folderResult is the Result that the host answers folderWork with: the refusal of a folder under none of its roots.
func folderResult(t *testing.T) *fleetv1.Result {
	t.Helper()
	_, err := node.CheckFolder(nil, "/work")
	if err == nil {
		t.Fatal("CheckFolder with no roots admits /work, want a refusal")
	}
	return &fleetv1.Result{
		Id:         folderID,
		Build:      testBuild,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT,
		Detail:     err.Error(),
	}
}

// takeWorks runs Take over stateDir against a fake controller that delivers works on one held stream. It returns the
// Results of the first n reports the host sends, and the log that the host's carrying out writes.
func takeWorks(t *testing.T, stateDir string, n int, works ...*fleetv1.Work) ([]*fleetv1.Result, string) {
	t.Helper()
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: works, hold: true}
	var logs bytes.Buffer
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: stateDir,
		Clock:    newFakeClock(),
		Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	results := make([]*fleetv1.Result, 0, n)
	for range n {
		select {
		case req := <-server.reports:
			results = append(results, req.GetResult())
		case err := <-done:
			t.Fatalf("Take ended before %d reports: %v", n, err)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	return results, logs.String()
}

// errRefused is the error that a refuseFirst controller answers a Report with.
var errRefused = errors.New("fleetagent test: the controller refuses the report")

// refuseFirstReport returns a refuse function for newPaneController that refuses the first report and accepts the rest. The
// refused report is sent on seen, when seen is not nil, so the test reads what the host sent before the refusal. A refused
// report never reaches the takeServer, so seen is its only record.
func refuseFirstReport(seen chan<- *fleetv1.ReportRequest) func(*fleetv1.ReportRequest) error {
	var refused atomic.Bool
	return func(req *fleetv1.ReportRequest) error {
		if !refused.CompareAndSwap(false, true) {
			return nil
		}
		if seen != nil {
			seen <- req
		}
		return errRefused
	}
}

// TestHostTakesRunsEachItemOnce checks that a Work whose Result the controller refuses is carried out once. The Result is
// stored before it is sent, so the next Take sends the stored Result again, which the controller now stores, and the Work is
// not carried out again.
func TestHostTakesRunsEachItemOnce(t *testing.T) {
	t.Parallel()
	refusedCh := make(chan *fleetv1.ReportRequest, 4)
	controller := newPaneController(refuseFirstReport(refusedCh),
		takeStream{works: []*fleetv1.Work{folderWork()}},
		takeStream{hold: true},
	)
	clock := newFakeClock()
	var logs bytes.Buffer
	stateDir := t.TempDir()
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, controller),
		Build:    testBuild,
		StateDir: stateDir,
		Clock:    clock,
		Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	refused := (<-refusedCh).GetResult()
	stored := &fleetv1.Result{}
	if ok, err := readRecord(stateDir, "done", folderID, stored); !ok || err != nil ||
		!proto.Equal(stored, folderResult(t)) {
		t.Errorf("done file at the refusal = %v (present %t, err %v), want the Result of work %s", stored, ok, err,
			folderID)
	}
	(<-clock.waits).ch <- time.Time{}
	resent := (<-controller.reports).GetResult()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	for i, got := range []*fleetv1.Result{refused, resent} {
		if !proto.Equal(got, folderResult(t)) {
			t.Errorf("report %d = %v, want the Result of work %s", i, got, folderID)
		}
	}
	if n := strings.Count(logs.String(), carryLine); n != 1 {
		t.Errorf("work %s was carried out %d times, want once", folderID, n)
	}
}

// TestHostTakesAnswersAgainAfterRestart checks that a host whose agent restarts sends the Result it stored before the
// restart, when the controller refused that Result, and carries nothing out again.
func TestHostTakesAnswersAgainAfterRestart(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	refusedCh := make(chan *fleetv1.ReportRequest, 4)
	first := newPaneController(refuseFirstReport(refusedCh),
		takeStream{works: []*fleetv1.Work{folderWork()}, hold: true})
	clock := newFakeClock()
	var firstLogs bytes.Buffer
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, first),
		Build:    testBuild,
		StateDir: stateDir,
		Clock:    clock,
		Logger:   slog.New(slog.NewTextHandler(&firstLogs, nil)),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	refused := (<-refusedCh).GetResult()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if !proto.Equal(refused, folderResult(t)) {
		t.Fatalf("first answer = %v, want the Result of work %s", refused, folderID)
	}

	second, secondLogs := takeWorks(t, stateDir, 1)
	if !proto.Equal(second[0], refused) {
		t.Errorf("answer after the restart = %v, want the stored %v", second[0], refused)
	}
	if n := strings.Count(firstLogs.String(), carryLine); n != 1 {
		t.Errorf("before the restart work %s was carried out %d times, want once", folderID, n)
	}
	if n := strings.Count(secondLogs, carryLine); n != 0 {
		t.Errorf("after the restart work %s was carried out %d times, want none", folderID, n)
	}
}

// TestHostTakesAnswersAnUnknownKind checks that a Work of a kind the host does not know is answered with a failed Result
// that names the kind.
func TestHostTakesAnswersAnUnknownKind(t *testing.T) {
	t.Parallel()
	results, _ := takeWorks(t, t.TempDir(), 1, &fleetv1.Work{Id: "9"})
	got := results[0]
	if got.GetId() != "9" || got.GetOk() || !strings.Contains(got.GetDetail(), "not known to this host") {
		t.Errorf("answer = %v, want a failed Result of work 9 that names the unknown kind", got)
	}
}

// TestHostTakesFailsAWorkItCannotStoreAndKeepsItsStream checks that a Work this build cannot carry out under an id it
// cannot store, as a newer controller sends a kind added after this build under a host-work id, is answered with a failed
// Result that names the id and this build, and that the host keeps its stream: the next Work is answered on it, and the
// stream is not closed.
func TestHostTakesFailsAWorkItCannotStoreAndKeepsItsStream(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{})
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: []*fleetv1.Work{{Id: "h1"}, {Id: "9"}}, hold: true, ended: ended}
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    newFakeClock(),
		Logger:   slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	var results []*fleetv1.Result
	for len(results) < 2 {
		select {
		case req := <-server.reports:
			results = append(results, req.GetResult())
		case <-ended:
			t.Fatalf("the host closed its stream after %d answers, want it kept open", len(results))
		case err := <-done:
			t.Fatalf("Take ended after %d answers: %v", len(results), err)
		}
	}
	first, second := results[0], results[1]
	if first.GetId() != "h1" || first.GetOk() || first.GetBuild() != testBuild ||
		!strings.Contains(first.GetDetail(), "this build cannot carry out work h1") {
		t.Errorf("answer to h1 = %v, want a failed Result of work h1 that says this build cannot carry it out", first)
	}
	if second.GetId() != "9" || second.GetOk() {
		t.Errorf("answer after h1 = %v, want the failed Result of work 9 on the same stream", second)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
}

// TestHostTakesReopensAfterABreak checks that when the Take stream breaks, the host waits on its clock and then opens a
// new stream, which delivers the Work the controller queued, and that the Work is answered on the new stream.
func TestHostTakesReopensAfterABreak(t *testing.T) {
	t.Parallel()
	server := &takeServer{streams: make(chan takeStream, 2), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{}
	server.streams <- takeStream{works: []*fleetv1.Work{folderWork()}, hold: true}
	clock := newFakeClock()
	var logs bytes.Buffer
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    clock,
		Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()

	next := <-clock.waits
	next.ch <- time.Time{}
	got := (<-server.reports).GetResult()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	if !proto.Equal(got, folderResult(t)) {
		t.Errorf("report after the reconnect = %v, want the Result of work %s", got, folderID)
	}
}

// TestHostTakesNeedsAStateDirectory checks that Take refuses at once to run without a state directory, since the done
// files would otherwise be kept in the working directory.
func TestHostTakesNeedsAStateDirectory(t *testing.T) {
	t.Parallel()
	if err := fleetagent.Take(t.Context(), fleetagent.Config{}); err == nil {
		t.Error("Take with no state directory returned nil, want an error")
	}
}

// A short outage should reconnect quickly. Repeated breaks back off, and a
// connection that lasted through the backoff window starts fresh.
func TestTakeReconnectBackoff(t *testing.T) {
	t.Parallel()
	delays := []int{100, 200, 400, 800, 1600, 3200, 5000, 5000, 100}
	server := &takeServer{streams: make(chan takeStream, len(delays))}
	var elapsed atomic.Int64
	for range len(delays) - 1 {
		server.streams <- takeStream{}
	}
	server.streams <- takeStream{beforeEnd: func() { elapsed.Add(int64(5 * time.Second)) }}
	clock := newFakeClock()
	now := func() time.Time { return time.Unix(0, elapsed.Load()) }
	cfg := fleetagent.Config{Host: testHost, Fleet: newTakeClient(t, server), StateDir: t.TempDir(), Clock: clock,
		Now: now}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	for i, want := range delays {
		next := <-clock.waits
		if next.d != time.Duration(want)*time.Millisecond {
			t.Errorf("retry %d = %v, want %dms", i, next.d, want)
		}
		if i == len(delays)-1 {
			break
		}
		elapsed.Add(int64(next.d))
		next.ch <- now()
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

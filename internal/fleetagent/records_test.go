package fleetagent_test

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// countingHostWork is the HostWork of the record tests. Each Work it answers or links counts as one carry-out of its id, and
// is answered ok at once.
type countingHostWork struct {
	fleetagent.HostWork
	mu      sync.Mutex
	carried map[string]int
}

// newCountingHostWork returns a countingHostWork that has carried out nothing.
func newCountingHostWork() *countingHostWork {
	return &countingHostWork{carried: make(map[string]int)}
}

// Answer counts the carry-out of work, and answers it ok.
func (h *countingHostWork) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	h.count(work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// Link counts the carry-out of work, and answers it ok without dialing.
func (h *countingHostWork) Link(
	_ context.Context, work *fleetv1.Work, _ func(context.Context) (net.Conn, error),
) *fleetv1.Result {
	h.count(work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// Follow counts the carry-out of work, and settles it ok at once, with no push.
func (h *countingHostWork) Follow(
	_ context.Context, work *fleetv1.Work, _ func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
) *fleetv1.Result {
	h.count(work.GetId())
	return &fleetv1.Result{Id: work.GetId(), Ok: true}
}

// count adds one carry-out of the Work id.
func (h *countingHostWork) count(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.carried[id]++
}

// countOf returns how many times the Work id was carried out.
func (h *countingHostWork) countOf(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.carried[id]
}

// total returns how many carry-outs the host has made in all.
func (h *countingHostWork) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.carried {
		n += c
	}
	return n
}

// blockingSendPanes is the Panes handler of the restart test. Its SendText counts each call, signals entered, and then waits
// until its ctx ends, so a send is in progress on the agent when the agent stops.
type blockingSendPanes struct {
	orreryv1connect.UnimplementedPanesHandler
	calls   atomic.Int32
	entered chan struct{}
}

// SendText counts the call, signals entered, and fails once its ctx ends.
func (p *blockingSendPanes) SendText(ctx context.Context, _ *connect.Request[orreryv1.SendTextRequest]) (
	*connect.Response[orreryv1.SendTextResponse], error,
) {
	p.calls.Add(1)
	p.entered <- struct{}{}
	<-ctx.Done()
	return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
}

// feedFleet is the controller of the redelivery test. Its Take sends each Work it is given on the one stream it holds open,
// in order. Each Report is recorded on reports, and refuse decides whether the controller refuses it.
type feedFleet struct {
	fleetv1connect.UnimplementedFleetHandler
	works   chan *fleetv1.Work
	reports chan *fleetv1.ReportRequest
	refuse  func(*fleetv1.ReportRequest) error
}

// Take sends each Work the test gives the feed, until ctx ends.
func (f *feedFleet) Take(
	ctx context.Context, _ *connect.Request[fleetv1.TakeRequest], stream *connect.ServerStream[fleetv1.TakeResponse],
) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case work := <-f.works:
			if err := stream.Send(&fleetv1.TakeResponse{Work: work}); err != nil {
				return err
			}
		}
	}
}

// Report records req, and answers it with the refusal of refuse, when refuse returns an error.
func (f *feedFleet) Report(_ context.Context, req *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	f.reports <- req.Msg
	if f.refuse != nil {
		if err := f.refuse(req.Msg); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&fleetv1.ReportResponse{}), nil
}

// noLinkDial is the LinkDial of the record tests, whose link kinds the countingHostWork answers without a dial.
func noLinkDial(context.Context, string) (net.Conn, error) {
	return nil, errors.New("fleetagent test: no link is dialed in the record tests")
}

// sessionsWork is the sessions Work with id, a host-work kind that the countingHostWork answers.
func sessionsWork(id string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
}

// fileWork is the file Work of operation, which the file operation names: its spec names a path and no more.
func fileWork(operation fleetv1.FileOperation) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_File{File: &fleetv1.File{File: &fleetv1.FileSpec{
		Operation: operation, Path: "/x",
	}}}}
}

// harmlessWorks returns one Work of each kind that is carried out again when it is delivered again, with ids from 11 on, in
// order. The folder check resolves under root.
func harmlessWorks(root string) []*fleetv1.Work {
	works := []*fleetv1.Work{
		{Kind: &fleetv1.Work_End{End: &fleetv1.End{}}},
		{Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}},
		{Kind: &fleetv1.Work_ProcessAlive{ProcessAlive: &fleetv1.ProcessAlive{}}},
		{Kind: &fleetv1.Work_HolderAlive{HolderAlive: &fleetv1.HolderAlive{}}},
		{Kind: &fleetv1.Work_ExitRecord{ExitRecord: &fleetv1.ExitRecord{}}},
		{Kind: &fleetv1.Work_KillLeftovers{KillLeftovers: &fleetv1.KillLeftovers{}}},
		fileWork(fleetv1.FileOperation_FILE_OPERATION_READ),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_STAT),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_LSTAT),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_READ_DIR),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS),
		{Kind: &fleetv1.Work_Screen{Screen: &orreryv1.ScreenRequest{Pane: "%3"}}},
		{Kind: &fleetv1.Work_Conversation{Conversation: &orreryv1.ConversationRequest{Pane: "%3"}}},
		{Kind: &fleetv1.Work_Older{Older: &orreryv1.OlderRequest{Pane: "%3"}}},
		{Kind: &fleetv1.Work_PullQueued{PullQueued: &orreryv1.PullQueuedRequest{Pane: "%3"}}},
		{Kind: &fleetv1.Work_CheckFolder{CheckFolder: &fleetv1.CheckFolder{Dir: root}}},
		{Kind: &fleetv1.Work_WatchConversation{WatchConversation: &orreryv1.WatchConversationRequest{Pane: "%3"}}},
		{Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{}}},
		{Kind: &fleetv1.Work_GateAttach{GateAttach: &fleetv1.GateAttach{}}},
		{Kind: &fleetv1.Work_Gone{Gone: &fleetv1.Gone{}}},
	}
	for i, work := range works {
		work.Id = strconv.Itoa(11 + i)
	}
	return works
}

// effectWorks returns one Work of each kind that changes the host, which is answered INTERRUPTED when the agent restarts
// during it, with ids from 51 on, in order.
func effectWorks() []*fleetv1.Work {
	works := []*fleetv1.Work{
		{Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{}}},
		{Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{}}},
		{Kind: &fleetv1.Work_Kill{Kill: &fleetv1.Kill{}}},
		{Kind: &fleetv1.Work_Clear{Clear: &fleetv1.Clear{}}},
		{Kind: &fleetv1.Work_StopOrphan{StopOrphan: &fleetv1.StopOrphan{}}},
		{Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{}}},
		{Kind: &fleetv1.Work_Command{Command: &fleetv1.Command{}}},
		fileWork(fleetv1.FileOperation_FILE_OPERATION_WRITE),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_SYMLINK),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_REMOVE),
		fileWork(fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL),
		{Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{}}},
		{Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{}}},
		{Kind: &fleetv1.Work_GateClear{GateClear: &fleetv1.GateClear{}}},
		{Kind: &fleetv1.Work_WakePane{WakePane: &fleetv1.WakePane{}}},
		{Kind: &fleetv1.Work_DeclinePane{DeclinePane: &fleetv1.DeclinePane{}}},
	}
	for i, work := range works {
		work.Id = strconv.Itoa(51 + i)
	}
	return works
}

// startRecordTake runs Take under cfg, with the host's name, the build of the record tests, and controller as its Fleet, in its
// own goroutine. It returns the Take's cancel and the channel of its return value. The test's cleanup cancels it as well.
func startRecordTake(
	t *testing.T, cfg fleetagent.Config, controller fleetv1connect.FleetHandler,
) (context.CancelFunc, <-chan error) {
	t.Helper()
	cfg.Host = testHost
	cfg.Build = testBuild
	cfg.Fleet = newTakeClient(t, controller)
	if cfg.Clock == nil {
		cfg.Clock = newFakeClock()
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	return cancel, done
}

// stopRecordTake ends the Take that cancel ends, and checks that it returned nil.
func stopRecordTake(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
}

// collectResults receives n reports of controller, and returns each Result by the id it names.
func collectResults(controller *refusingFleet, n int) map[string]*fleetv1.Result {
	got := make(map[string]*fleetv1.Result, n)
	for range n {
		result := (<-controller.reports).GetResult()
		got[result.GetId()] = result
	}
	return got
}

// seedStarted writes the started file of work under stateDir, as an earlier run of the agent leaves it when it begins to carry
// work out and does not answer it.
func seedStarted(t *testing.T, stateDir string, work *fleetv1.Work) {
	t.Helper()
	data, err := proto.Marshal(work)
	if err != nil {
		t.Fatalf("encode work %s: %v", work.GetId(), err)
	}
	dir := filepath.Join(stateDir, "fleet", "started")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make the started directory: %v", err)
	}
	if err = os.WriteFile(filepath.Join(dir, work.GetId()), data, 0o600); err != nil {
		t.Fatalf("write the started file of work %s: %v", work.GetId(), err)
	}
}

// readRecord decodes the record file of the Work id in dir (started or done) under stateDir into msg. It returns whether the
// file exists.
func readRecord(stateDir, dir, id string, msg proto.Message) (bool, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, "fleet", dir, id))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, proto.Unmarshal(data, msg)
}

// recordNames returns the names of the files in dir (started or done) under stateDir.
func recordNames(t *testing.T, stateDir, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(stateDir, "fleet", dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read the %s directory: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// recordSnapshot is what the host's records of one Work hold at the moment the Report of its Result is made.
type recordSnapshot struct {
	id       string
	started  *fleetv1.Work
	hasStart bool
	done     *fleetv1.Result
	hasDone  bool
	err      error
}

// snapshotRecords reads the started and done files of the Work id under stateDir, as the Report of its Result is made.
func snapshotRecords(stateDir, id string) recordSnapshot {
	snap := recordSnapshot{id: id, started: &fleetv1.Work{}, done: &fleetv1.Result{}}
	snap.hasStart, snap.err = readRecord(stateDir, "started", id, snap.started)
	if snap.err == nil {
		snap.hasDone, snap.err = readRecord(stateDir, "done", id, snap.done)
	}
	return snap
}

// TestNodeAnswersOnceRecordsBeforeSending checks that the started file of each Work holds the marshaled Work, and the done file
// holds its Result, when the Report of the Result is made, for a host-work kind, a pane call and a send alike.
func TestNodeAnswersOnceRecordsBeforeSending(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	snapshots := make(chan recordSnapshot, 3)
	controller := &refusingFleet{takeServer: &takeServer{
		streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16),
	}}
	controller.refuse = func(req *fleetv1.ReportRequest) error {
		snapshots <- snapshotRecords(stateDir, req.GetResult().GetId())
		return nil
	}
	works := []*fleetv1.Work{sessionsWork("1"), screenWork("2"), sendTextWork("3")}
	controller.streams <- takeStream{works: works, hold: true}
	host := newCountingHostWork()
	panes := newPanesService()
	cfg := fleetagent.Config{StateDir: stateDir, HostWork: host, Panes: newPanesHost(panes)}
	cancel, done := startRecordTake(t, cfg, controller)

	sent := make(map[string]*fleetv1.Work, len(works))
	for _, work := range works {
		sent[work.GetId()] = work
	}
	for range works {
		snap := <-snapshots
		got := (<-controller.reports).GetResult()
		if snap.err != nil {
			t.Errorf("read the records of work %s: %v", snap.id, snap.err)
		}
		if got.GetId() != snap.id {
			t.Errorf("report names work %s, snapshot names %s", got.GetId(), snap.id)
		}
		if !snap.hasStart || !proto.Equal(snap.started, sent[snap.id]) {
			t.Errorf("started file of work %s = %v (present %t), want the marshaled work", snap.id, snap.started,
				snap.hasStart)
		}
		if !snap.hasDone || !proto.Equal(snap.done, got) {
			t.Errorf("done file of work %s = %v (present %t) at the report, want its result %v", snap.id, snap.done,
				snap.hasDone, got)
		}
	}
	stopRecordTake(t, cancel, done)
	if n := host.countOf("1"); n != 1 {
		t.Errorf("host work 1 was carried out %d times, want once", n)
	}
	if counts := panes.callCounts(); !maps.Equal(counts, map[string]int{"Screen": 1, "SendText": 1}) {
		t.Errorf("handler calls = %v, want one Screen and one SendText", counts)
	}
}

// TestNodeAnswersOnceFromRecord checks that a Work delivered again while its Result is recorded is answered from the record,
// and not carried out again: the controller refuses the first Result, so the record stays, and the same Work is delivered on
// the same stream.
func TestNodeAnswersOnceFromRecord(t *testing.T) {
	t.Parallel()
	controller := &feedFleet{
		works:   make(chan *fleetv1.Work, 4),
		reports: make(chan *fleetv1.ReportRequest, 8),
		refuse:  refuseFirstReport(nil),
	}
	host := newCountingHostWork()
	cfg := fleetagent.Config{StateDir: t.TempDir(), HostWork: host}
	cancel, done := startRecordTake(t, cfg, controller)

	work := sessionsWork("8")
	controller.works <- work
	refused := (<-controller.reports).GetResult()
	controller.works <- work
	again := (<-controller.reports).GetResult()
	stopRecordTake(t, cancel, done)

	want := &fleetv1.Result{Id: "8", Ok: true, Build: testBuild}
	if !proto.Equal(refused, want) {
		t.Errorf("first answer = %v, want %v", refused, want)
	}
	if !proto.Equal(again, want) {
		t.Errorf("answer to the redelivered work = %v, want the recorded %v", again, want)
	}
	if n := host.countOf("8"); n != 1 {
		t.Errorf("work 8 was carried out %d times, want once", n)
	}
}

// TestNodeAnswersOnceResendsOnNewTake checks that a Result the controller refuses is sent again by the next Take, before that
// Take delivers anything, so the controller settles the Work the host already answered. A pane call is carried out once.
func TestNodeAnswersOnceResendsOnNewTake(t *testing.T) {
	t.Parallel()
	panes := newPanesService()
	refusedCh := make(chan *fleetv1.ReportRequest, 4)
	controller := newPaneController(refuseFirstReport(refusedCh),
		takeStream{works: []*fleetv1.Work{screenWork("3")}},
		takeStream{hold: true},
	)
	clock := newFakeClock()
	cfg := fleetagent.Config{StateDir: t.TempDir(), Clock: clock, Panes: newPanesHost(panes)}
	cancel, done := startRecordTake(t, cfg, controller)

	refused := (<-refusedCh).GetResult()
	(<-clock.waits).ch <- time.Time{}
	resent := (<-controller.reports).GetResult()
	stopRecordTake(t, cancel, done)

	want := &fleetv1.Result{Id: "3", Ok: true, Build: testBuild, Answer: &fleetv1.Result_Screen{Screen: screenAnswer()}}
	if !proto.Equal(refused, want) {
		t.Errorf("refused answer = %v, want %v", refused, want)
	}
	if !proto.Equal(resent, want) {
		t.Errorf("resent answer = %v, want the recorded %v", resent, want)
	}
	if counts := panes.callCounts(); !maps.Equal(counts, map[string]int{"Screen": 1}) {
		t.Errorf("handler calls = %v, want one Screen call", counts)
	}
}

// TestNodeAnswersOnceRemovesOnAck checks that the started and done files of each Work are removed once the controller has
// stored its Result. The two sends are answered on one stream, which ends once both are answered, so the Take waits to
// reconnect only after the second Report has returned.
func TestNodeAnswersOnceRemovesOnAck(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	panes := newPanesService()
	controller := newPaneController(nil, takeStream{works: []*fleetv1.Work{sendTextWork("4"), screenWork("5")}})
	clock := newFakeClock()
	cfg := fleetagent.Config{StateDir: stateDir, Clock: clock, Panes: newPanesHost(panes)}
	cancel, done := startRecordTake(t, cfg, controller)

	for range 2 {
		<-controller.reports
	}
	<-clock.waits
	stopRecordTake(t, cancel, done)

	for _, dir := range []string{"started", "done"} {
		if names := recordNames(t, stateDir, dir); len(names) != 0 {
			t.Errorf("%s directory holds %v after the controller stored the results, want none", dir, names)
		}
	}
}

// TestNodeAnswersOnceRestartRerunsHarmless checks that each kind that changes nothing, and that is started but not answered
// when the agent restarts, is carried out again when it is delivered again, and answered with its real Result.
func TestNodeAnswersOnceRestartRerunsHarmless(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	root := t.TempDir()
	works := harmlessWorks(root)
	for _, work := range works {
		seedStarted(t, stateDir, work)
	}
	host := newCountingHostWork()
	panes := newPanesService()
	cfg := fleetagent.Config{
		StateDir: stateDir,
		HostWork: host,
		Panes:    newPanesHost(panes),
		Folders:  func() ([]string, []string) { return nil, []string{root} },
		LinkDial: noLinkDial,
	}
	controller := newPaneController(nil, takeStream{works: works, hold: true})
	cancel, done := startRecordTake(t, cfg, controller)
	got := collectResults(controller, len(works))
	stopRecordTake(t, cancel, done)

	for _, work := range works {
		if r := got[work.GetId()]; !r.GetOk() || r.GetBuild() != testBuild {
			t.Errorf("answer to work %s = %v, want an ok result of build %s", work.GetId(), r, testBuild)
		}
	}
	// The host carries out six host-work kinds, six file reads and three links: fifteen carry-outs in all.
	if n := host.total(); n != 15 {
		t.Errorf("the host carried out %d host works and links, want 15, once each", n)
	}
	if counts := panes.callCounts(); !maps.Equal(counts, map[string]int{
		"Screen": 1, "Conversation": 1, "Older": 1, "PullQueued": 1, "WatchConversation": 1,
	}) {
		t.Errorf("handler calls = %v, want one call of each pane kind and one watch", counts)
	}
}

// TestNodeAnswersOnceRestartInterruptsEffects checks that each kind that changes the host, and that is started but not answered
// when the agent restarts, is answered INTERRUPTED, and that the host carries none of them out again.
func TestNodeAnswersOnceRestartInterruptsEffects(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	works := effectWorks()
	for _, work := range works {
		seedStarted(t, stateDir, work)
	}
	host := newCountingHostWork()
	cfg := fleetagent.Config{
		StateDir: stateDir,
		HostWork: host,
		Panes:    newPanesHost(newPanesService()),
		LinkDial: noLinkDial,
	}
	controller := newPaneController(nil, takeStream{hold: true})
	cancel, done := startRecordTake(t, cfg, controller)
	got := collectResults(controller, len(works))
	stopRecordTake(t, cancel, done)

	for _, work := range works {
		r := got[work.GetId()]
		if r.GetOk() || r.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_INTERRUPTED || r.GetBuild() != testBuild ||
			!strings.Contains(r.GetDetail(), "restarted during work "+work.GetId()) {
			t.Errorf("answer to work %s = %v, want a failed INTERRUPTED result that says the node restarted during it",
				work.GetId(), r)
		}
	}
	if n := host.total(); n != 0 {
		t.Errorf("the host carried out %d effects after the restart, want none", n)
	}
}

// TestNodeAnswersOnceRestartInterruptsSends checks that a send the agent began before it stopped is answered INTERRUPTED once
// the agent restarts, and that its text is sent once in all: the restarted agent sends nothing again.
func TestNodeAnswersOnceRestartInterruptsSends(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	panes := &blockingSendPanes{entered: make(chan struct{}, 4)}
	cfg := fleetagent.Config{StateDir: stateDir, Panes: newPanesHost(panes)}

	first := newPaneController(nil, takeStream{works: []*fleetv1.Work{sendTextWork("6")}, hold: true})
	cancel, done := startRecordTake(t, cfg, first)
	<-panes.entered
	stopRecordTake(t, cancel, done)
	if ok, err := readRecord(stateDir, "started", "6", &fleetv1.Work{}); !ok || err != nil {
		t.Errorf("started file of the send = present %t, err %v, want it kept for the restart", ok, err)
	}

	second := newPaneController(nil, takeStream{hold: true})
	cancel, done = startRecordTake(t, cfg, second)
	got := (<-second.reports).GetResult()
	stopRecordTake(t, cancel, done)
	if got.GetId() != "6" || got.GetOk() || got.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_INTERRUPTED {
		t.Errorf("answer after the restart = %v, want a failed INTERRUPTED result of work 6", got)
	}
	if n := panes.calls.Load(); n != 1 {
		t.Errorf("SendText was called %d times in all, want once", n)
	}
}

// TestNodeAnswersOnceUpdateKeepsUnitCheck checks that an install the agent started is recorded as started, and that after a
// restart it is not run again: the agent checks its unit, and the unit's end answers the Work, which then removes its records.
func TestNodeAnswersOnceUpdateKeepsUnitCheck(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)
	var started fleetv1.Work
	if ok, err := readRecord(stateDir, "started", updateID, &started); !ok || err != nil ||
		!proto.Equal(&started, updateWork()) {
		t.Errorf("started file of the install = %v (present %t, err %v), want the update work", &started, ok, err)
	}

	clock := newFakeClock()
	cfg.Clock = clock
	second := startAgent(t, cfg, updateWork())
	if asked := recv(t, second, sys.asked); asked != unitName {
		t.Errorf("UnitState was asked about %q, want %q", asked, unitName)
	}
	watch := recv(t, second, clock.waits)
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called %d times while unit %s is active, want none", n, unitName)
	}
	sys.state = "inactive"
	watch.ch <- time.Time{}
	got := nextResult(t, second)
	second.stop(t)
	checkEnded(t, got)
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called %d times after the restart, want none", n)
	}
}

package fleetagent_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// blockedWorkID is the id of the host-work item of the concurrency test that does not finish until it is released, and
// quickWorkID the id of the one that is delivered after it.
const (
	blockedWorkID = "h1"
	quickWorkID   = "h2"
	launchWorkID  = "h3"
)

// blockingHostWork is the HostWork of the concurrency test. Its Answer of blockedWorkID signals started, and then waits
// until release is closed. Any other Work is answered at once. Link is not called in these tests, so the embedded nil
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

// TestTakeHostWorkConcurrent delivers a host-work item that does not finish, and then a host-work item after it. The later
// item is answered and sent while the earlier one is still running. The test sees that through signals: the earlier item's
// Answer signals that it has started and waits for release, and the later item's Result is received before release is
// closed. Neither item keeps a done file.
func TestTakeHostWorkConcurrent(t *testing.T) {
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	blocked := &fleetv1.Work{Id: blockedWorkID, Kind: &fleetv1.Work_End{End: &fleetv1.End{Session: "s"}}}
	quick := &fleetv1.Work{Id: quickWorkID, Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
	server.streams <- takeStream{works: []*fleetv1.Work{blocked, quick}, hold: true}
	host := blockingHostWork{started: make(chan struct{}), release: make(chan struct{})}
	stateDir := t.TempDir()
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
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
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	for _, id := range []string{blockedWorkID, quickWorkID} {
		if _, err := os.Stat(filepath.Join(stateDir, "fleet", "done", id)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("host-work item %s left a done file, or cannot be inspected: %v", id, err)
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
	if got.GetId() != launchWorkID || got.GetOk() || got.GetCode() != connect.CodeUnimplemented.String() ||
		!strings.Contains(got.GetDetail(), "launch") || got.GetBuild() != testBuild {
		t.Errorf("answer = %v, want a failed unimplemented Result of work %s that names the launch kind",
			got, launchWorkID)
	}
}

// runWorkID is the id of the command host-work item of the run tests, whose run ends with its ctx.
const runWorkID = "h1"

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

// TestHostWorkRunEnds checks that a host-work run ends when its controller withdraws it or ends the Take stream that delivered
// it, and that a withdrawn run sends no Result. A Withdraw of no running run is ignored, and a run that finishes on its own
// reports its Result.
func TestHostWorkRunEnds(t *testing.T) {
	t.Parallel()
	command := &fleetv1.Work{Id: runWorkID, Kind: &fleetv1.Work_Command{Command: &fleetv1.Command{
		Command: &fleetv1.CommandSpec{Dir: "/", Argv: []string{"true"}},
	}}}
	t.Run("withdraw_ends_run", func(t *testing.T) {
		t.Parallel()
		withdraw := &fleetv1.Work{Id: "h2", Kind: &fleetv1.Work_Withdraw{Withdraw: &fleetv1.Withdraw{Work: runWorkID}}}
		quick := &fleetv1.Work{Id: "h3", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
		server.streams <- takeStream{works: []*fleetv1.Work{command, withdraw, quick}, hold: true}
		host := endingHostWork{ended: make(chan string, 1)}
		cancel, done := startRunTake(t, server, host)
		if got := <-host.ended; got != runWorkID {
			t.Fatalf("run ended for work %s, want %s", got, runWorkID)
		}
		// The withdrawn run answers after its ctx ends, and sends no Result. The Result of the later Work is the first report.
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h3")) {
			t.Fatalf("first report = %v, want the Result of work h3: the withdrawn run %s sends none", got, runWorkID)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
	t.Run("stream_end_ends_run", func(t *testing.T) {
		t.Parallel()
		server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
		// The stream is not held, so the controller ends it after the command.
		server.streams <- takeStream{works: []*fleetv1.Work{command}}
		host := endingHostWork{ended: make(chan string, 1)}
		cancel, done := startRunTake(t, server, host)
		if got := <-host.ended; got != runWorkID {
			t.Fatalf("run ended for work %s, want %s", got, runWorkID)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Take: %v", err)
		}
	})
	t.Run("withdraw_of_unknown_item_ignored", func(t *testing.T) {
		t.Parallel()
		withdraw := &fleetv1.Work{Id: "h1", Kind: &fleetv1.Work_Withdraw{Withdraw: &fleetv1.Withdraw{Work: "h9"}}}
		quick := &fleetv1.Work{Id: "h2", Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
		server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
		server.streams <- takeStream{works: []*fleetv1.Work{withdraw, quick}, hold: true}
		cancel, done := startRunTake(t, server, endingHostWork{ended: make(chan string, 1)})
		if got := (<-server.reports).GetResult(); !proto.Equal(got, hostWorkResult("h2")) {
			t.Fatalf("first report = %v, want the Result of work h2 after the ignored withdraw", got)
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

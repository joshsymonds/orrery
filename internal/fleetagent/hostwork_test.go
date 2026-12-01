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

package main

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// nodeReport is one report that the test controller's Fleet service received: the host it came from, and the request.
type nodeReport struct {
	host string
	req  *fleetv1.ReportRequest
}

// nodeReportKeeper is the controller's record of its hosts' reports, as the Fleet service calls it. Report hands each
// report to reports. Take holds the stream open with no work, so the Take loop arms no reconnect timer on the shared
// clock. The other Keeper methods are not reached by these tests.
type nodeReportKeeper struct {
	enginehost.Keeper
	reports chan nodeReport
}

// Report hands the report of host to reports.
func (k *nodeReportKeeper) Report(
	_ context.Context, host string, req *fleetv1.ReportRequest,
) (*fleetv1.ReportResponse, error) {
	k.reports <- nodeReport{host: host, req: req}
	return &fleetv1.ReportResponse{}, nil
}

// Take sends no work to host and returns nil once ctx ends, so the node's stream stays open for the whole test.
func (k *nodeReportKeeper) Take(ctx context.Context, _ string, _ func(*fleetv1.TakeResponse) error) error {
	<-ctx.Done()
	return nil
}

// nodeTimer is one timer that the node's reports wait on: the duration it asks for, and the channel that fires it.
type nodeTimer struct {
	d    time.Duration
	fire chan time.Time
}

// nodeReportClock is the clock of the node's reports and of its Take loop. A timer of fleetctl.HeartbeatInterval is handed
// to the test, which fires it when the next heartbeat is due, so that no heartbeat waits on the wall clock. The unit watch
// tick of an install lasts as long, so the test fires that tick the same way. Any other After is the reconnect wait of the
// Take loop, which passes at once, so a node whose Take stream ends opens its next Take without a test firing anything.
// Its duration is recorded on waits, which a test may wait on. Each caller of After has at most one timer pending, so the
// timers buffer never fills and After never blocks. A nil waits records nothing.
type nodeReportClock struct {
	timers chan nodeTimer
	waits  chan time.Duration
}

// After hands a heartbeat timer of d to the test and returns the channel it fires on. Any other d is a reconnect wait:
// After records d on waits without blocking, and returns a channel that has already fired.
func (c *nodeReportClock) After(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	if d != fleetctl.HeartbeatInterval {
		select {
		case c.waits <- d:
		default:
		}
		fire <- time.Time{}
		return fire
	}
	c.timers <- nodeTimer{d: d, fire: fire}
	return fire
}

// nodeReportWhoIs names the peers of the node's own connections to the relay at relayAddr, as tailscaled would: the
// relay is the device at relayAddr, and agent b is every other address. Each device has a stable id, which the
// forwarder needs to verify that the relay and the node are two devices of the owner. The relay's address is given, so
// the answer does not depend on which connection is asked about first.
func nodeReportWhoIs(relayAddr string) *relayWhoIs {
	return &relayWhoIs{
		relay: nodeAnswer(&tailcfg.Node{
			StableID:     "relay-device",
			ComputedName: "orreryd-box",
			Addresses:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		}),
		peer: nodeAnswer(&tailcfg.Node{
			StableID:     "b-device",
			Name:         "b.tail1234.ts.net.",
			ComputedName: "b",
		}),
		relayAddr: relayAddr,
	}
}

// startNodeReportController starts the test controller's relay, which admits agent b of hosts.toml, and whose Fleet
// service records each report in the returned keeper. The relay runs until the test ends.
func startNodeReportController(t *testing.T) (string, *nodeReportKeeper) {
	t.Helper()
	whois := nodeReportWhoIs("")
	keeper := &nodeReportKeeper{reports: make(chan nodeReport, 16)}
	handler := enginehost.NewHandler(enginehost.ServeConfig{Fleet: &enginehost.Fleet{Keeper: keeper}})
	relay, err := hostrelay.Listen(t.Context(), hostrelay.Config{
		Address: "127.0.0.1:0",
		Hosts:   []hosts.Host{{Name: "b", Address: "b.tail1234.ts.net:7443"}},
		WhoIs:   whois,
		Handler: handler,
		Secret:  nodeSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	relayAddr := relay.Addr().String()
	relayCtx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- relay.Serve(relayCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return relayAddr, keeper
}

// nodeStartedClock is the clock of a node that a test starts over a clock of its own. The node makes its first After
// call once its local sockets are bound and its reports run, so started closes then, and each call is answered by clock.
type nodeStartedClock struct {
	clock   holder.Clock
	started chan struct{}
	once    sync.Once
}

// newNodeStartedClock returns the clock of a node that a test starts, over clock.
func newNodeStartedClock(clock holder.Clock) *nodeStartedClock {
	return &nodeStartedClock{clock: clock, started: make(chan struct{})}
}

// After closes started on the node's first call, and returns what clock returns for d.
func (c *nodeStartedClock) After(d time.Duration) <-chan time.Time {
	c.once.Do(func() { close(c.started) })
	return c.clock.After(d)
}

// startNodeReports runs orrery node as agent b, with --relay at relayAddr and the fleet secret, and with clock as the
// clock of its reports. Its health reads an empty root, so no test reads the machine's files. It runs through parseNode
// and serveNode, as startNodeForward does, and returns once the node has started its reports. The node runs until the
// test ends.
func startNodeReports(t *testing.T, relayAddr string, clock *nodeReportClock) {
	t.Helper()
	startNodeReportsWith(t, relayAddr, clock, nil, nodeSeams{rootFS: fstest.MapFS{}})
}

// startNodeReportsWith runs orrery node as startNodeReports does, with the flags of extra added to its command line and
// the seams of seams. The stateDir, clock, build and runUnit seams are set by startNodeReportsWith, so seams sets the
// others.
func startNodeReportsWith(t *testing.T, relayAddr string, clock *nodeReportClock, extra []string, seams nodeSeams) {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "fleet-secret")
	exectest.WriteFile(t, secret, []byte(nodeSecret+"\n"), 0o600)
	args := []string{
		"--controller", nodeAgentController, "--relay", relayAddr,
		"--secret-file", secret,
	}
	cfg, err := parseNode(append(args, extra...))
	if err != nil {
		t.Fatalf("parseNode: %v", err)
	}
	cfg.daemonSocket = filepath.Join(t.TempDir(), "orreryd.sock")
	cfg.server = nodeTestTmux(t)
	cfg.serveSessions = true
	started := newNodeStartedClock(clock)
	seams.stateDir = t.TempDir()
	seams.clock = started
	// The node verifies its own connections to the relay through WhoIs, which the test answers, since no tailscaled runs
	// in a test.
	if seams.whois == nil {
		seams.whois = nodeReportWhoIs(relayAddr)
	}
	// The GPUs come from the seam when the caller leaves it nil, so no report test reads the host's nvidia-smi.
	if seams.gpus == nil {
		seams.gpus = func(context.Context) (hostload.GPUs, error) { return hostload.GPUs{}, nil }
	}
	// The node runs as the build that the take test queues its UpdateOrrery for, so an item for it is answered on the
	// target build. runUnit fails any install, so no test starts a real unit.
	seams.build = nodeTakeBuild
	seams.runUnit = func(context.Context, string, []string) error {
		return errors.New("node reports test runs no install")
	}
	cfg.seams = seams
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	getenv := envFrom(map[string]string{"HOME": t.TempDir(), "SHELL": shell})
	// The node outlives t.Context, which is cancelled before the cleanups run, so that a cleanup can still stop it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- serveNode(ctx, cfg, io.Discard, getenv) }()
	select {
	case <-started.started:
	case serveErr := <-done:
		cancel()
		t.Fatalf("orrery node: %v", serveErr)
	}
	t.Cleanup(func() {
		cancel()
		if serveErr := <-done; serveErr != nil {
			t.Errorf("orrery node: %v", serveErr)
		}
	})
}

// TestHostReportsThroughTheRelay checks that a node's heartbeat reaches the controller's relay as a Fleet.Report, and
// arrives under the name of the host it runs on. The node's clock is fired by the test, so the heartbeat is due when the
// test says so.
func TestHostReportsThroughTheRelay(t *testing.T) {
	t.Parallel()
	relayAddr, keeper := startNodeReportController(t)
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4)}
	startNodeReports(t, relayAddr, clock)

	next := <-clock.timers
	if next.d != fleetctl.HeartbeatInterval {
		t.Fatalf("the node waits %v, want %v", next.d, fleetctl.HeartbeatInterval)
	}
	next.fire <- time.Time{}
	for {
		got := <-keeper.reports
		if got.host != "b" {
			t.Fatalf("report arrived as host %q, want b", got.host)
		}
		if got.req.GetHeartbeat() != nil {
			return
		}
	}
}

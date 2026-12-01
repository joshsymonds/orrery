package main

import (
	"context"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// nodeUpdateOldBuild is the build that the node runs before the install that the update test queues.
const nodeUpdateOldBuild = "2222222222222222222222222222222222222222"

// nodeUnitRun is one call of the update test's RunUnit: the unit and the argv that the node asked to run.
type nodeUnitRun struct {
	unit string
	argv []string
}

// startNodeUpdate runs orrery node as agent b, with --relay at relayAddr, over stateDir, on build. Its RunUnit records
// each unit it is asked to run on runs and runs nothing, and its UnitState answers that the unit is active. It returns
// the function that stops the node and waits for orrery node to return. The node runs until the test ends, unless it is
// stopped first.
func startNodeUpdate(t *testing.T, relayAddr, stateDir, build string, runs chan<- nodeUnitRun) func() {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "fleet-secret")
	exectest.WriteFile(t, secret, []byte(nodeSecret+"\n"), 0o600)
	cfg, err := parseNode([]string{
		"--controller", nodeAgentController, "--relay", relayAddr, "--listen", "127.0.0.1:0",
		"--secret-file", secret,
	})
	if err != nil {
		t.Fatalf("parseNode: %v", err)
	}
	cfg.daemonSocket = filepath.Join(t.TempDir(), "orreryd.sock")
	cfg.serveSessions = true
	bound := make(chan struct{})
	cfg.seams = nodeSeams{
		// Serve asks WhoIs about the node's own listener, which names agent b's node under the test login.
		whoIs: nodeWhoIs{peer: nodeAnswer(&tailcfg.Node{Name: "b.tail1234.ts.net.", ComputedName: "b"})},
		listen: func(addr string) (net.Listener, error) {
			ln, listenErr := net.Listen("tcp", addr)
			if listenErr != nil {
				return nil, listenErr
			}
			close(bound)
			return ln, nil
		},
		stateDir: stateDir,
		clock:    &nodeReportClock{timers: make(chan nodeTimer, 4)},
		build:    build,
		runUnit: func(_ context.Context, unit string, argv []string) error {
			runs <- nodeUnitRun{unit: unit, argv: argv}
			return nil
		},
		unitState: func(context.Context, string) (string, error) { return "active", nil },
	}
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
	case <-bound:
	case serveErr := <-done:
		cancel()
		t.Fatalf("orrery node: %v", serveErr)
	}
	stop := sync.OnceFunc(func() {
		cancel()
		if serveErr := <-done; serveErr != nil {
			t.Errorf("orrery node: %v", serveErr)
		}
	})
	t.Cleanup(stop)
	return stop
}

// TestUpdateOrreryQueuedItemSettlesOnTargetBuild checks that an UpdateOrrery the controller queues for a host is run by
// the node in its transient unit, and that the item settles once the node restarts on the target build and answers it.
// The node runs no second install for the item.
func TestUpdateOrreryQueuedItemSettlesOnTargetBuild(t *testing.T) {
	t.Parallel()
	hostAddr, _ := listenNodeTakeDials(t)

	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	controller := fleetctl.New(fleetctl.Config{
		Store: st,
		Now:   func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) },
	})
	argv := []string{"install-orrery", nodeTakeBuild}
	id, queued, err := controller.QueueUpdate(t.Context(), "b", nodeTakeBuild, argv, nil)
	if err != nil {
		t.Fatalf("QueueUpdate: %v", err)
	}
	if !queued {
		t.Fatalf("QueueUpdate queued nothing for b")
	}
	keeper := &nodeTakeKeeper{Keeper: controller, settled: make(chan *fleetv1.Result, 16)}
	relayAddr := startNodeTakeController(t, hostAddr, keeper)

	stateDir := t.TempDir()
	runs := make(chan nodeUnitRun, 4)
	stopFirst := startNodeUpdate(t, relayAddr, stateDir, nodeUpdateOldBuild, runs)
	run := <-runs
	stopFirst()
	if want := "orrery-update-" + id; run.unit != want {
		t.Errorf("the node ran unit %q, want %q", run.unit, want)
	}
	if !slices.Equal(run.argv, argv) {
		t.Errorf("the node ran argv %v, want %v", run.argv, argv)
	}

	// The install's switch restarts the node on the target build, which the controller takes the item to again.
	startNodeUpdate(t, relayAddr, stateDir, nodeTakeBuild, runs)
	got := <-keeper.settled
	if got.GetId() != id || !got.GetOk() || got.GetBuild() != nodeTakeBuild {
		t.Errorf("settled Result = %v, want an ok Result of item %s on build %s", got, id, nodeTakeBuild)
	}
	unsettled, err := st.UnsettledWork(t.Context(), "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if len(unsettled) != 0 {
		t.Errorf("b has %d unsettled items after its Result, want none", len(unsettled))
	}
	if n := len(runs); n != 0 {
		t.Errorf("the node ran %d more units after the restart, want none", n)
	}
}

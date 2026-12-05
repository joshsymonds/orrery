package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// controllerNodeFleet returns the fleet that a startSessions takes to reach the controller's node, a test node for the
// controller's name, name. In production that node runs on the controller's machine and is reached through the fleet
// protocol like any host's node, so a test that runs the controller's work starts the node here: a Keeper over st that
// hears name, and a node.Agent that answers each Work the Keeper queues for name and reports its Result. The node's
// holders start the claude and the shell opts names, under opts' holder scope, and keep their sessions under the state
// directory getenv names, as startSessions' did. The node admits every folder, since the tests' repositories lie in
// their own directories.
func controllerNodeFleet(
	t *testing.T, st *store.Store, name string, opts options, getenv func(string) string,
) *enginehost.Fleet {
	t.Helper()
	keeper := newTestKeeper(st, []string{name}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, name)
	runNodeOn(t, keeper, name, opts, getenv)
	return &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper}
}

// runNodeOn runs the node of name on keeper, a Keeper that hears name, until the test ends: a node.Agent answers each Work
// the Keeper queues for name and reports its Result, and takes the Works of name once its Take is open. The node's holders
// start the claude and the shell opts names, and keep their sessions under the state directory getenv names.
func runNodeOn(t *testing.T, keeper *fleetctl.Keeper, name string, opts options, getenv func(string) string) {
	t.Helper()
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    opts.sessionShell,
		Claude:   opts.claude,
		Environ:  os.Environ(),
		StateDir: stateDir,
		Scope:    opts.holderScope,
		CronHook: true,
	})
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holders,
		StateDir: stateDir,
		Roots:    []string{string(filepath.Separator)},
	})
	if err != nil {
		t.Fatalf("new node of %s: %v", name, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	var replies sync.WaitGroup
	take := make(chan error, 1)
	go func() {
		take <- keeper.Take(ctx, name, func(resp *fleetv1.TakeResponse) error {
			work := resp.GetWork()
			replies.Add(1)
			go func() {
				defer replies.Done()
				// A Result of a follow or a run that ends with the test is still reported, to the Keeper the store keeps.
				result := answerWork(ctx, keeper, name, agent, work)
				if err := reportPassResult(context.WithoutCancel(ctx), keeper, name, result); err != nil {
					t.Errorf("report the result of %s: %v", name, err)
				}
				if write := work.GetWrite(); write != nil {
					agent.SettleWrite(write.GetFollow(), write.GetWriteId())
				}
			}()
			return nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-take; err != nil {
			t.Errorf("node Take of %s returned %v, want nil", name, err)
		}
		replies.Wait()
	})
	awaitTakeOpen(t, keeper, name, nil)
}

// answerWork returns the Result of work on the node agent: a follow runs through agent.Follow, with each push of the
// holder's stdout reported to the Keeper for name, as the node's fleetagent sends it, and each other kind is answered by
// agent.Answer.
func answerWork(
	ctx context.Context, keeper *fleetctl.Keeper, name string, agent *node.Agent, work *fleetv1.Work,
) *fleetv1.Result {
	if work.GetFollow() == nil {
		return agent.Answer(ctx, work)
	}
	push := func(ctx context.Context, out *fleetv1.Output) (*fleetv1.ReportResponse, error) {
		return keeper.Report(ctx, name, &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Output{Output: out}})
	}
	return agent.Follow(ctx, work, push)
}

// startSocketNode runs the node of the controller's name over the session socket of the orreryd serving socket, as orrery
// node does on the controller's machine: its Fleet client dials that socket, which admits the call as the controller's
// host by name, and it takes the Works queued for the name until the test ends. The node's holders start the claude and
// the shell opts names, and keep their sessions under the state directory getenv names.
func startSocketNode(t *testing.T, socket, name string, opts options, getenv func(string) string) {
	t.Helper()
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    opts.sessionShell,
		Claude:   opts.claude,
		Environ:  os.Environ(),
		StateDir: stateDir,
		Scope:    opts.holderScope,
		CronHook: true,
	})
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holders,
		StateDir: stateDir,
		Roots:    []string{string(filepath.Separator)},
	})
	if err != nil {
		t.Fatalf("new node of %s: %v", name, err)
	}
	fleet := fleetv1connect.NewFleetClient(cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL)
	ctx, cancel := context.WithCancel(t.Context())
	take := make(chan error, 1)
	go func() {
		take <- fleetagent.Take(ctx, fleetagent.Config{
			Host: name, Fleet: fleet, StateDir: stateDir, HostWork: agent, Clock: idleClock{},
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-take; err != nil {
			t.Errorf("node Take of %s returned %v, want nil", name, err)
		}
	})
}

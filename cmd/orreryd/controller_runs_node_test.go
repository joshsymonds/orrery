package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// controllerNodeFleet returns the fleet that a startSessions takes to reach the controller's node, a test node for the
// controller's name, name. In production that node runs on the controller's machine and is reached through the fleet
// protocol like any host's node, so a test that runs the controller's work starts the node here: a Keeper over st that
// hears name, and a node.Agent that answers each Work the Keeper queues for name and reports its Result. The node's
// holders keep their sessions under the state directory getenv names, as startSessions' does, and the node admits every
// folder, since the tests' repositories lie in their own directories.
func controllerNodeFleet(t *testing.T, st *store.Store, name string, getenv func(string) string) *enginehost.Fleet {
	t.Helper()
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	keeper := newTestKeeper(st, []string{name}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, name)
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holderhost.NewLocal(holderhost.LocalConfig{StateDir: stateDir, CronHook: true}),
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
				if err := reportPassResult(ctx, keeper, name, agent.Answer(ctx, work)); err != nil {
					t.Errorf("report the result of %s: %v", name, err)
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
	return &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper}
}

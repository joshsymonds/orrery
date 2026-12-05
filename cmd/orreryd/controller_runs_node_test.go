package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostload"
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
	runAgentOn(t, keeper, name, newNodeAgent(t, opts.sessionShell, opts.claude, opts.holderScope, getenv))
}

// newNodeAgent returns the node agent of a test node. Its holders start the claude and the shell named, under the holder
// scope named, and keep their sessions under the state directory getenv names. The node admits every folder, since the
// tests' repositories lie in their own directories.
func newNodeAgent(t *testing.T, shell, claude, scope string, getenv func(string) string) *node.Agent {
	t.Helper()
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    shell,
		Claude:   claude,
		Environ:  os.Environ(),
		StateDir: stateDir,
		Scope:    scope,
		CronHook: true,
	})
	agent, err := node.NewAgent(node.AgentConfig{
		Holders:  holders,
		StateDir: stateDir,
		Roots:    []string{string(filepath.Separator)},
	})
	if err != nil {
		t.Fatalf("new node agent: %v", err)
	}
	return agent
}

// runAgentOn runs agent as the node of name on keeper, a Keeper that hears name. It reports the node's health, and takes the
// Works of name once its Take is open: the agent answers each Work and reports its Result. The returned stop ends the Take
// and waits for the Results in flight, so a test can stop the node before the store under the Keeper closes. stop is also
// the test's cleanup, so a node the test never stops still ends before the test does.
func runAgentOn(t *testing.T, keeper *fleetctl.Keeper, name string, agent *node.Agent) (stop func()) {
	t.Helper()
	reportHealth(t, keeper, name)
	// The Take runs until stop, not until t.Context ends: t.Context ends before the cleanups run, and the steps and sessions
	// that a test's cleanups stop still need the node to answer them.
	ctx, cancel := context.WithCancel(context.Background())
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
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-take; err != nil {
			t.Errorf("node Take of %s returned %v, want nil", name, err)
		}
		replies.Wait()
	})
	t.Cleanup(stop)
	awaitTakeOpen(t, keeper, name, nil)
	return stop
}

// reportHealth stores the health of host through keeper, with the readings this machine's load and state sample as the node
// of cmd/orrery reports them, so the controller reads host's load and state as it reads any host's. Readings that cannot
// be sampled are reported unread, with the reason, as the node does.
func reportHealth(t *testing.T, keeper *fleetctl.Keeper, host string) {
	t.Helper()
	fsys, cpus := os.DirFS("/"), runtime.NumCPU()
	health := &fleetv1.Health{
		Time:     timestamppb.New(routingNow()),
		Protocol: fleetctl.ProtocolVersion,
	}
	load, loadErr := hostload.Read(fsys, cpus)
	state, stateErr := hostload.ReadState(fsys, hostload.GateSliceDir(os.Getuid()), cpus)
	switch {
	case loadErr != nil:
		health.ReadingsUnread = loadErr.Error()
	case stateErr != nil:
		health.ReadingsUnread = stateErr.Error()
	default:
		health.Readings = &fleetv1.HostReadings{
			LoadPercent:       load.LoadPercent,
			MemoryPercent:     load.MemoryPercent,
			PressureSomeAvg10: state.PressureSomeAvg10,
			PressureRead:      state.PressureRead,
			MemTotal:          state.MemTotal,
			MemAvailable:      state.MemAvailable,
			Cpus:              int64(state.CPUs),
			GateSliceCpuUsec:  state.GateSliceCPUUsec,
			GateSliceMemory:   state.GateSliceMemory,
			Scopes:            maps.Clone(state.Scopes),
		}
	}
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Health{Health: health}}
	if _, err := keeper.Report(t.Context(), host, req); err != nil {
		t.Fatalf("report the health of %s: %v", host, err)
	}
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

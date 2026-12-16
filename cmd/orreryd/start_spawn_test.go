package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Synthetic ids of the legacy grant of host b that TestStartSpawnLegacyBrokerGrantWatch seeds. Host b is the remote host of
// remote_grants_test.go, whose agent the relay admits, so the grant names b for its host and its client's host.
const (
	spawnLegacyGrant  = "spawn-legacy-grant"
	spawnLegacyPool   = "spawn-legacy-pool"
	spawnLegacyMember = "spawn-legacy-member"
	spawnLegacyPID    = 4322
)

// spawnProbe is the process view of the remote host that the legacy broker follows. Each ask it answers is recorded with
// its error, so a test can check that no ask of the host was refused.
type spawnProbe struct {
	grants.HostProcesses
	errs chan error
}

// ProcessAlive asks the host through the real remote probe, and records the error of the answer.
func (p spawnProbe) ProcessAlive(ctx context.Context, pid int, start int64) (bool, error) {
	alive, err := p.HostProcesses.ProcessAlive(ctx, pid, start)
	select {
	case p.errs <- err:
	default:
	}
	return alive, err
}

// spawnLegacyRig is the remote grant rig of remote_grants_test.go, over st, with the node agent of host b not started. A
// Take opened before the test's queue would take the ask at once, so the test starts the agent after it has seen the ask
// queued. The returned start starts the agent's Take and Report, and waits until the host takes the controller's calls.
func spawnLegacyRig(t *testing.T, st *store.Store) (remoteGrantRig, func()) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	sh, err = filepath.Abs(sh)
	if err != nil {
		t.Fatalf("absolute path of sh: %v", err)
	}
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	stateB := filepath.Join(root, "state-b")
	if err := os.Mkdir(stateB, 0o700); err != nil {
		t.Fatalf("make state directory of b: %v", err)
	}
	clock := newFakeClock()
	keeper := newTestKeeper(st, []string{remoteGrantAgent}, remoteGrantNow, clock.After)
	relay, _ := serveGrantRelay(t, enginehost.NewHandler(enginehost.ServeConfig{
		Fleet: &enginehost.Fleet{Keeper: keeper, Work: keeper},
	}))
	remote := fleethost.New(fleethost.Config{
		Name: remoteGrantAgent, Keeper: keeper, Clock: clock, Logger: slog.New(slog.DiscardHandler),
	})
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root}
	agent := &relayAgent{cfg: relayAgentConfig{
		name: remoteGrantAgent, relay: relay, secret: remoteGrantSecret,
		holders: holderhost.NewLocal(holderhost.LocalConfig{
			Shell: sh, Claude: sh, Environ: environ, StateDir: stateB,
		}),
		stateDir: stateB,
		roots:    []string{root},
		clock:    clock,
	}}
	t.Cleanup(func() { agent.stop(t) })
	start := func() {
		agent.start(t)
		awaitTakeOpen(t, keeper, remoteGrantAgent, nil, nil)
	}
	return remoteGrantRig{remote: remote, clock: clock, asks: &atomic.Int64{}}, start
}

// spawnSeedLegacyGrant stores a legacy grant of host b whose client is a process of b, so the broker's watch asks b whether
// the client lives.
func spawnSeedLegacyGrant(t *testing.T, st *store.Store) {
	t.Helper()
	pools := fmt.Sprintf(
		`[{"name":%q,"host":%q,"cap":1,"members":[%q],"wake":["/bin/true"],"wakeLimit":60000000000,`+
			`"status":["/bin/true"],"statusLimit":60000000000,"admit":["/bin/true"],"admitLimit":60000000000}]`,
		spawnLegacyPool, remoteGrantAgent, spawnLegacyMember,
	)
	row := store.GrantRow{
		ID: spawnLegacyGrant, Project: "spawn-project", Host: remoteGrantAgent, ClientHost: remoteGrantAgent,
		ClientPlaced: true, ClientPID: spawnLegacyPID, ClientStart: 1, Pools: pools,
		Members: []store.GrantMember{{Host: remoteGrantAgent, Pool: spawnLegacyPool, Member: spawnLegacyMember}},
		Granted: time.Unix(spawnStamp, 0),
	}
	if err := st.AddGrant(t.Context(), row); err != nil {
		t.Fatalf("add the legacy grant: %v", err)
	}
}

// spawnUnsettledOf returns the Work the store holds unsettled for host b.
func spawnUnsettledOf(t *testing.T, st *store.Store) []store.InboxItem {
	t.Helper()
	items, err := st.UnsettledWork(t.Context(), remoteGrantAgent)
	if err != nil {
		t.Fatalf("read the unsettled work of %s: %v", remoteGrantAgent, err)
	}
	return items
}

// TestStartSpawnLegacyBrokerGrantWatch checks the watch routing of the unruled broker, which the ruled start replaces. The
// broker restores a legacy grant of remote host b and asks b nothing at restore. Its watch asks b once its timer fires,
// and the ask is queued for b before any Take. The node agent of b then takes it, answers it through the real remote
// probe without an error, and the ask settles.
func TestStartSpawnLegacyBrokerGrantWatch(t *testing.T) {
	st := remoteGrantStore(t)
	spawnSeedLegacyGrant(t, st)
	rig, startAgent := spawnLegacyRig(t, st)
	errs := make(chan error, 4)
	b := grants.NewBroker(grants.Config{
		Host: remoteGrantHostName,
		Hosts: map[string]grants.HostProcesses{
			remoteGrantAgent: spawnProbe{
				HostProcesses: otherMachine{HostProcesses: rig.remote, asks: rig.asks}, errs: errs,
			},
		},
		Store:       st,
		Environ:     os.Environ(),
		Logger:      slog.New(slog.DiscardHandler),
		Alive:       func(int, int64) bool { return false },
		HolderAlive: func(string) bool { return false },
		AfterFunc:   rig.clock.afterFunc,
	})
	t.Cleanup(b.Close)

	if err := b.Restore(t.Context()); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if asked := rig.asks.Load(); asked != 0 {
		t.Fatalf("restore asked %s %d times, want none: the watch asks once its timer fires", remoteGrantAgent, asked)
	}
	fire := <-rig.clock.armed
	fire.fire()

	var queued []store.InboxItem
	waittest.Until(t, nil, "the watch's ask queued for "+remoteGrantAgent, func() bool {
		queued = spawnUnsettledOf(t, st)
		return len(queued) > 0
	})
	for _, item := range queued {
		if !item.Taken.IsZero() {
			t.Fatalf("work %d of %s was taken before any Take, want it queued", item.ID, remoteGrantAgent)
		}
	}
	if asked := rig.asks.Load(); asked != 1 {
		t.Fatalf("the watch asked %s %d times, want once", remoteGrantAgent, asked)
	}

	startAgent()
	waittest.Until(t, nil, "the answer of "+remoteGrantAgent+" settled", func() bool {
		return len(spawnUnsettledOf(t, st)) == 0
	})
	guard, stopGuard := waittest.Guard(t)
	defer stopGuard()
	select {
	case err := <-errs:
		if err != nil {
			t.Fatalf("the ask of %s was refused: %v", remoteGrantAgent, err)
		}
	case <-guard:
		t.Fatalf("the ask of %s was never answered", remoteGrantAgent)
	}
}

package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
)

// sweepWiringHost is the invented name of the host that becomes ready.
const sweepWiringHost = "sweep-wiring-host"

// readySweepKeeper stands for the fleetctl Keeper of a test. It takes the OnReady hooks sweepOnReady sets, and fire calls
// each one as the Keeper calls them when a host becomes ready. Its other methods are never called, so they come from
// the embedded nil Keeper.
type readySweepKeeper struct {
	enginehost.Keeper

	hooks []func(host string)
}

// OnReady records fn, as the Keeper's OnReady does.
func (k *readySweepKeeper) OnReady(fn func(host string)) {
	k.hooks = append(k.hooks, fn)
}

// fire calls each recorded hook with host, as the Keeper does when host becomes ready.
func (k *readySweepKeeper) fire(host string) {
	for _, fn := range k.hooks {
		fn(host)
	}
}

// sweepWiringSweeper stands for the Steps' sweep. Each SweepWorktrees call sends its host on hosts, which the test
// waits on.
type sweepWiringSweeper struct {
	hosts chan string
}

// SweepWorktrees sends host on hosts and returns an empty sweep.
func (s sweepWiringSweeper) SweepWorktrees(ctx context.Context, host string) (enginehost.WorktreeSweep, error) {
	select {
	case s.hosts <- host:
	case <-ctx.Done():
	}
	return enginehost.WorktreeSweep{}, nil
}

// TestStepWorktreeSweepKeeperReadyCallsSweep checks that a Keeper's ready for a host calls the sweep of that host's step
// worktrees with the host.
func TestStepWorktreeSweepKeeperReadyCallsSweep(t *testing.T) {
	t.Parallel()
	keeper := &readySweepKeeper{}
	sweeper := sweepWiringSweeper{hosts: make(chan string, 1)}

	sweepOnReady(
		t.Context(), options{fleet: &enginehost.Fleet{Keeper: keeper}}, sweeper, slog.New(slog.DiscardHandler),
	)
	keeper.fire(sweepWiringHost)

	if got := <-sweeper.hosts; got != sweepWiringHost {
		t.Errorf("sweep called with host %q, want %q", got, sweepWiringHost)
	}
}

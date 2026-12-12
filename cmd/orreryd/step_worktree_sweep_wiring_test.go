package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The host, the epic and the stamp are invented.
const (
	sweepWiringHost  = "sweep-wiring-host"
	sweepWiringEpic  = "sweep-wiring-epic"
	sweepWiringStamp = int64(1_700_000_000)
)

// readySweepKeeper stands for the fleetctl Keeper of a test. It takes the OnReady hooks wakeOnTake sets, and fire calls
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

// createSweepWiringEpic stores an accepted epic that is stored on sweepWiringHost.
func createSweepWiringEpic(t *testing.T, st *store.Store) {
	t.Helper()
	created := time.Unix(sweepWiringStamp, 0)
	repo, base := buildWiringRepo(t)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID:          sweepWiringEpic,
		Repository:  repo,
		Base:        base,
		Host:        sweepWiringHost,
		Title:       "Synthetic sweep wiring epic",
		Approved:    "approved text",
		Intent:      "plan the next tasks",
		Care:        "serious",
		Approach:    "one planner turn",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the sweep runs when a host is ready", Evidence: "wiring test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}
}

// TestStepWorktreeSweepKeeperReadyCallsFlowWakeAndSweep checks that a Keeper's ready for a host calls both the flow
// wake of the epics stored on that host and the sweep of that host's step worktrees, and that the sweep is called with
// the host.
func TestStepWorktreeSweepKeeperReadyCallsFlowWakeAndSweep(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openLimitStore(t)
	createSweepWiringEpic(t, st)
	host := newSessionHost(slog.New(slog.DiscardHandler))
	rec := &flowWakeWiringRecorder{}
	host.flowWake.set(rec.record)
	keeper := &readySweepKeeper{}
	sweeper := sweepWiringSweeper{hosts: make(chan string, 1)}

	host.wakeOnTake(ctx, options{fleet: &enginehost.Fleet{Keeper: keeper}}, st, sweeper, slog.New(slog.DiscardHandler))
	keeper.fire(sweepWiringHost)

	requireFlowWakeWiringCalls(t, rec, [][]string{{sweepWiringEpic}})
	if got := <-sweeper.hosts; got != sweepWiringHost {
		t.Errorf("sweep called with host %q, want %q", got, sweepWiringHost)
	}
}

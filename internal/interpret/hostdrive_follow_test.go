package interpret

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestRestartDrivesEpicWhileWriterLives: orreryd is killed after a drive has launched a writer and before the drive's
// call has ended. The writer's follow lasts as long as its session, so it cannot stand for the drive after the restart:
// the epic's next pass must start its work while the writer still runs.
func TestRestartDrivesEpicWhileWriterLives(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, path := openNodeStore(t)
	createDriveEpic(t, s, driveFlowB, "", repo, base)
	const writerHost, writerSession = "worker", "held-writer"
	follow := func(ctx context.Context, keeper *fleetctl.Keeper) (string, error) {
		return keeper.Follow(ctx, writerHost, &fleetv1.Work{Kind: &fleetv1.Work_Follow{
			Follow: &fleetv1.Follow{Session: writerSession},
		}})
	}

	// The drive launches the writer, whose follow is stored, and is still under way when orreryd is killed.
	before := fleetctl.New(fleetctl.Config{Store: s, Hosts: []string{writerHost}, Now: runClock})
	killed := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, killed.runner)
	read, err := s.EpicFlow(ctx, driveFlowB)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	launched := make(chan string, 1)
	started, err := killed.runner.driveHost(ctx, read, "run build", func(ctx context.Context) error {
		id, followErr := follow(ctx, before)
		launched <- id
		if followErr != nil {
			return followErr
		}
		<-ctx.Done()
		return context.Cause(ctx)
	})
	if err != nil || !started {
		t.Fatalf("driveHost = started %v, err %v, want a drive started", started, err)
	}
	writer := <-launched
	if writer == "" {
		t.Fatal("the drive stored no follow for its writer")
	}

	// orreryd starts again over the same store: it re-adopts the writer through the follow it finds, then runs its flow.
	restarted := newDriveRig(t, s, nil, nil)
	stopAtCleanup(t, restarted.runner)
	after := fleetctl.New(fleetctl.Config{
		Store: s, Hosts: []string{writerHost}, Now: runClock,
		Owned: func(_ string, owner fleetctl.Owner, _ *fleetv1.Work, result *fleetv1.Result) {
			restarted.runner.SettleOwned(ctx, owner, result)
		},
	})
	if err = after.CancelOrphans(ctx); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	readopted, err := follow(ctx, after)
	if err != nil || readopted != writer {
		t.Fatalf("follow after the restart = %q, err %v, want the writer's %q", readopted, err, writer)
	}
	feed := after.Feed(writerHost, readopted, 0)
	t.Cleanup(func() {
		if closeErr := feed.Close(); closeErr != nil {
			t.Errorf("close the writer's feed: %v", closeErr)
		}
	})
	restarted.runner.endOrphanedCalls(ctx)

	if call := ownedCallRow(t, path, driveFlowB, 1); call.outcome != store.HostCallFailed ||
		call.detail != orphanedCallDetail {
		t.Errorf("killed drive's call = outcome %q detail %q, want failed with %q",
			call.outcome, call.detail, orphanedCallDetail)
	}
	restarted.pass(ctx, driveFlowB)
	restarted.pass(ctx, driveFlowB)
	if checks := restarted.checks.checksOf(driveFlowB); len(checks) != 1 || checks[0].Path != "lint" {
		t.Errorf("checks after the restart = %+v, want the lint check its flow starts while the writer runs", checks)
	}
	select {
	case <-feed.Done():
		t.Error("the writer's follow settled, want its session left running")
	default:
	}
}

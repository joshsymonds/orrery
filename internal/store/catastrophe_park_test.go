package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// startRelease creates claimEpic clean with the release steps given, starts its release and starts its release node
// run, so the release runs.
func startRelease(t *testing.T, s *Store, steps []EpicReleaseStep) {
	t.Helper()
	ctx := context.Background()
	row := fullEpic(claimEpic)
	row.Phase = PhaseClean
	row.ReleaseSteps = steps
	createEpic(t, s, row)
	if err := s.StartRelease(ctx, claimEpic, claimedAt()); err != nil {
		t.Fatalf("StartRelease: %v", err)
	}
	runs := []NodeRun{{Path: "release", ID: "id-release", Node: "release", Kind: "release", Attempt: 1}}
	if err := s.StartNodes(ctx, claimEpic, runs, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
}

// releaseOwnerStops stops the release of claimEpic as an owner stop leaves it. ClaimTurn then claims no turn for the
// epic, so the park wakes no planner turn.
func releaseOwnerStops(t *testing.T, s *Store, park string) {
	t.Helper()
	ctx := context.Background()
	startRelease(t, s, []EpicReleaseStep{
		{Step: "push tag", Target: "origin", Undo: "delete tag"},
		{Step: "publish", Target: "registry", Undo: "none"},
	})
	if _, err := s.StopEpic(ctx, claimEpic, Maker{By: MakerOwner}, claimedAt()); err != nil {
		t.Fatalf("StopEpic: %v", err)
	}
	if err := s.StopRelease(ctx, claimEpic, "release", 1, park, claimedAt()); err != nil {
		t.Fatalf("StopRelease: %v", err)
	}
	if _, err := s.ClaimTurn(ctx, claimEpic, claimedAt()); !errors.Is(err, ErrNotClaimable) {
		t.Errorf("ClaimTurn of an epic whose release the owner stopped err = %v, want ErrNotClaimable", err)
	}
}

// freeTurnParks frees the one turn of a new claimEpic with park, which parks the epic as the orchestrator class.
func freeTurnParks(t *testing.T, s *Store, park string) {
	t.Helper()
	ctx := context.Background()
	createEpic(t, s, fullEpic(claimEpic))
	turn, err := s.ClaimTurn(ctx, claimEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.FreeTurn(ctx, claimEpic, turn.Seq, TurnFree{Reason: park, Park: park}, failedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
}

// TestCatastropheOrchestratorParkTellsItsSteererAndOpensNoQuestion checks that an orchestrator catastrophe park, driven
// through the store entry point that parks it (a planner turn that frees with a park), stores its class and reason and
// opens no park question. It adds no planner park trigger, and its reason is the one untold tell, for the steerer. A
// park that ends a turn leaves that turn untold in Attention, as the owner has not yet heard of it.
func TestCatastropheOrchestratorParkTellsItsSteererAndOpensNoQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const park = "no role file"
	freeTurnParks(t, s, park)

	epic, err := s.Epic(ctx, claimEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if epic.Parked != park || epic.ParkClass != ParkClassOrchestrator {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassOrchestrator, park)
	}
	if len(epic.Questions) != 0 {
		t.Errorf("questions = %+v, want none: an orchestrator park opens no question", epic.Questions)
	}

	attention, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	idx := slices.IndexFunc(attention, func(entry EpicAttention) bool { return entry.Epic == claimEpic })
	if idx < 0 {
		t.Fatalf("Attention = %+v, want an entry for %s", attention, claimEpic)
	}
	entry := attention[idx]
	if len(entry.Open) != 0 {
		t.Errorf("open questions = %+v, want none", entry.Open)
	}
	if len(entry.Tells) != 1 || entry.Tells[0].Audience != TellSteerer || entry.Tells[0].Question != nil ||
		!strings.HasPrefix(entry.Tells[0].Text, park) {
		t.Errorf("tells = %+v, want one untold tell for the steerer that gives %q", entry.Tells, park)
	}
	if entry.Latest.Seq != 1 || entry.Latest.State != "free" || entry.Latest.Told {
		t.Errorf("latest turn = %+v, want the free turn that parked it, untold", entry.Latest)
	}

	history, err := s.EpicHistory(ctx, claimEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	for _, trigger := range history.Triggers {
		if strings.HasPrefix(trigger.ID, parkTriggerPrefix) {
			t.Errorf("trigger %s = %+v, want no planner park trigger", trigger.ID, trigger)
		}
	}
}

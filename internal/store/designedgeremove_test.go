package store_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestDesignEdgeRemoved asserts that RemoveDesignEdge deletes a stored edge, so the design and HeldEpics read it no
// more, that it leaves the contract's other edges as they are, and that the edge can be added again after.
func TestDesignEdgeRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	newDesign(t, s, heldDesign)
	proposeAcceptInDesign(t, s, idleContract, "Idle contract", contractProposedAt)
	proposeAcceptInDesign(t, s, runningContract, "Running contract", contractProposedAt+20)
	proposeAcceptInDesign(t, s, heldContract, "Held contract", contractProposedAt+40)
	for _, after := range []string{idleContract, runningContract} {
		if err := s.AddDesignEdge(
			ctx,
			heldDesign,
			heldContract,
			after,
			"",
			time.Unix(contractProposedAt+60, 0),
		); err != nil {
			t.Fatalf("AddDesignEdge after %s: %v", after, err)
		}
	}

	maker := store.Maker{By: store.MakerConversation, Session: contractWriter}
	if err := s.RemoveDesignEdge(
		ctx, heldDesign, heldContract, idleContract, maker, time.Unix(contractProposedAt+80, 0),
	); err != nil {
		t.Fatalf("RemoveDesignEdge: %v", err)
	}
	record, err := s.Design(ctx, heldDesign)
	if err != nil {
		t.Fatalf("Design: %v", err)
	}
	for _, contract := range record.Contracts {
		if contract.ID == heldContract && !slices.Equal(contract.After, []string{runningContract}) {
			t.Errorf("%s starts after %v once its edge to %s is removed, want only %s", heldContract, contract.After,
				idleContract, runningContract)
		}
	}

	if err = s.AddDesignEdge(
		ctx, heldDesign, heldContract, idleContract, "", time.Unix(contractProposedAt+100, 0),
	); err != nil {
		t.Fatalf("AddDesignEdge of the removed edge: %v", err)
	}
}

// TestDesignEdgeRemoveRefused asserts that RemoveDesignEdge refuses an edge that is not stored with ErrNoDesignEdge and
// a message naming both contracts, and an unknown design with ErrNoDesign.
func TestDesignEdgeRemoveRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	newDesign(t, s, heldDesign)
	proposeAcceptInDesign(t, s, idleContract, "Idle contract", contractProposedAt)
	proposeAcceptInDesign(t, s, heldContract, "Held contract", contractProposedAt+20)
	maker := store.Maker{By: store.MakerConversation, Session: contractWriter}
	at := time.Unix(contractProposedAt+40, 0)

	err := s.RemoveDesignEdge(ctx, heldDesign, heldContract, idleContract, maker, at)
	if !errors.Is(err, store.ErrNoDesignEdge) {
		t.Fatalf("RemoveDesignEdge of an edge never stored = %v, want ErrNoDesignEdge", err)
	}
	for _, id := range []string{heldContract, idleContract} {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("refusal %q does not name contract %s", err, id)
		}
	}

	err = s.RemoveDesignEdge(ctx, "orrery-7a8b9c0/design-unknown", heldContract, idleContract, maker, at)
	if !errors.Is(err, store.ErrNoDesign) {
		t.Errorf("RemoveDesignEdge in an unknown design = %v, want ErrNoDesign", err)
	}
}

// TestDesignEdgeRemovedFromHeldEpic asserts that removing an edge of a contract whose epic is held appends the decision
// held-unordered by the maker, naming the removed predecessor, and that the write moves the held epic's revision, so
// the epics-changed listeners are called with it and the interpreter passes it again.
func TestDesignEdgeRemovedFromHeldEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	newDesign(t, s, heldDesign)
	proposeAcceptInDesign(t, s, idleContract, "Idle contract", contractProposedAt)
	proposeAcceptInDesign(t, s, heldContract, "Held contract", contractProposedAt+20)
	if err := s.AddDesignEdge(
		ctx, heldDesign, heldContract, idleContract, "", time.Unix(contractProposedAt+40, 0),
	); err != nil {
		t.Fatalf("AddDesignEdge: %v", err)
	}
	if err := s.CreateContractEpic(ctx, contractEpicRow(heldContract, contractProposedAt+60), 1); err != nil {
		t.Fatalf("CreateContractEpic: %v", err)
	}
	var mu sync.Mutex
	var moved [][]string
	stop := s.ListenEpicsChanged(func(epics []string) {
		mu.Lock()
		defer mu.Unlock()
		moved = append(moved, epics)
	})
	defer stop()

	maker := store.Maker{By: store.MakerConversation, Session: contractWriter}
	if err := s.RemoveDesignEdge(
		ctx, heldDesign, heldContract, idleContract, maker, time.Unix(contractProposedAt+80, 0),
	); err != nil {
		t.Fatalf("RemoveDesignEdge: %v", err)
	}

	mu.Lock()
	woken := slices.ContainsFunc(moved, func(epics []string) bool { return slices.Contains(epics, heldContract) })
	mu.Unlock()
	if !woken {
		t.Errorf("epics-changed calls = %v, want one naming held epic %s", moved, heldContract)
	}
	row, err := s.Epic(ctx, heldContract)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if row.Phase != store.PhaseHeld {
		t.Errorf("epic phase = %q, want %q: the removal starts nothing itself", row.Phase, store.PhaseHeld)
	}
	found := false
	for _, decision := range row.Decisions {
		if decision.ID == "held-unordered" && decision.Maker == maker && strings.Contains(decision.Text, idleContract) {
			found = true
		}
	}
	if !found {
		t.Errorf("decisions = %+v, want held-unordered by %+v naming %s", row.Decisions, maker, idleContract)
	}
	held, err := s.HeldEpics(ctx)
	if err != nil {
		t.Fatalf("HeldEpics: %v", err)
	}
	for _, epic := range held {
		if epic.ID == heldContract && len(epic.Predecessors) != 0 {
			t.Errorf("held epic %s predecessors = %+v, want none once its only edge is removed", heldContract,
				epic.Predecessors)
		}
	}
}

// TestDesignEdgeRemovedFromStartedEpicRecordsNothing asserts that removing an edge of a contract whose epic is not held
// appends no decision to it.
func TestDesignEdgeRemovedFromStartedEpicRecordsNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	newDesign(t, s, heldDesign)
	proposeAcceptInDesign(t, s, runningContract, "Running contract", contractProposedAt)
	proposeAcceptInDesign(t, s, heldContract, "Started contract", contractProposedAt+20)
	if err := s.CreateContractEpic(ctx, contractEpicRow(heldContract, contractProposedAt+40), 1); err != nil {
		t.Fatalf("CreateContractEpic: %v", err)
	}
	if err := s.AddDesignEdge(
		ctx, heldDesign, heldContract, runningContract, "", time.Unix(contractProposedAt+60, 0),
	); err != nil {
		t.Fatalf("AddDesignEdge: %v", err)
	}
	before, err := s.Epic(ctx, heldContract)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}

	maker := store.Maker{By: store.MakerConversation, Session: contractWriter}
	if err = s.RemoveDesignEdge(
		ctx, heldDesign, heldContract, runningContract, maker, time.Unix(contractProposedAt+80, 0),
	); err != nil {
		t.Fatalf("RemoveDesignEdge: %v", err)
	}
	after, err := s.Epic(ctx, heldContract)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if after.Phase == store.PhaseHeld {
		t.Fatalf("epic phase = %q, want a started epic", after.Phase)
	}
	if len(after.Decisions) != len(before.Decisions) {
		t.Errorf("decisions = %+v, want the %d it had: the epic is not held", after.Decisions, len(before.Decisions))
	}
}

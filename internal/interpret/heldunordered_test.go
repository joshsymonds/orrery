package interpret

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// heldUnorder removes the edge that heldStartEpic starts after after, as design_order with remove set removes it.
func heldUnorder(t *testing.T, s *store.Store, after string) {
	t.Helper()
	maker := store.Maker{By: store.MakerConversation, Session: heldStartWriter}
	if err := s.RemoveDesignEdge(
		context.Background(), heldStartDesign, heldStartEpic, after, maker, runClock(),
	); err != nil {
		t.Fatalf("RemoveDesignEdge after %s: %v", after, err)
	}
}

// heldStartedBecause fails the test unless heldStartEpic has started from heldStartCommit with a held-start decision
// whose text holds why.
func heldStartedBecause(t *testing.T, s *store.Store, why string) {
	t.Helper()
	row := heldStartEpicRow(t, s)
	if row.Phase != runPhase || row.Base != heldStartCommit {
		t.Fatalf("epic phase = %q, base = %q, want %q and %q", row.Phase, row.Base, runPhase, heldStartCommit)
	}
	for _, decision := range row.Decisions {
		if decision.ID == "held-start" && strings.Contains(decision.Text, why) {
			return
		}
	}
	t.Errorf("decisions = %+v, want a held-start decision that says %q", row.Decisions, why)
}

// TestDesignHeldEpicStartsOnceUnshippedEdgeRemoved asserts that a held epic whose one shipped predecessor stays and
// whose only unshipped predecessor's edge is removed is started by the held pass that the removal's write wakes, with
// no tick, from origin's default branch, and that its held-start decision says every contract it starts after shipped.
func TestDesignHeldEpicStartsOnceUnshippedEdgeRemoved(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor, heldStartOther)
	heldStartRelease(t, s, heldStartPredecessor)
	origin := &heldOrigin{commit: heldStartCommit}
	run := startHeldRun(t, s, origin, nil)
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Fatalf("epic phase = %q while %s has not shipped, want %q", got, heldStartOther, store.PhaseHeld)
	}

	heldUnorder(t, s, heldStartOther)
	// The removal's write moves the held epic, which wakes the runner: its pass starts the epic's drive.
	run.awaitPass()
	waitDrives(run.runner)
	run.stop()

	heldStartedBecause(t, s, "once every contract it starts after had shipped")
	if n := origin.fetches.Load(); n != 1 {
		t.Errorf("origin main fetches = %d, want 1: the pass the removal woke", n)
	}
}

// TestDesignHeldEpicWithNoEdgeLeftStarts asserts that a held epic whose only edge is removed, its predecessor
// unshipped, starts at the next held pass, saying it had no starts-after edge left.
func TestDesignHeldEpicWithNoEdgeLeftStarts(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	origin := &heldOrigin{commit: heldStartCommit}
	run := startHeldRun(t, s, origin, make(chan time.Time))

	heldUnorder(t, s, heldStartPredecessor)
	run.pass()
	run.stop()

	heldStartedBecause(t, s, "once it had no starts-after edge left")
}

// TestDesignHeldQuestionOfRemovedPredecessorOvertaken asserts that a held question that names a stopped-short
// predecessor does not stay open once that predecessor's edge is removed: with the other predecessor under way, the
// next pass overtakes it, asks nothing new and keeps the epic held, and once the other predecessor ships the epic
// starts.
func TestDesignHeldQuestionOfRemovedPredecessorOvertaken(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor, heldStartOther)
	if err := s.EndEpic(
		context.Background(),
		heldStartOther,
		store.PhaseStopped,
		"Stopped.",
		nil,
		runClock(),
	); err != nil {
		t.Fatalf("EndEpic %s stopped: %v", heldStartOther, err)
	}
	origin := &heldOrigin{commit: heldStartCommit}
	run := startHeldRun(t, s, origin, make(chan time.Time))
	asked := heldOpenQuestion(t, s)
	if !strings.Contains(asked.Text, stoppedShortOpening+heldStartOther) {
		t.Fatalf("held question = %q, want one that names %s as stopped short", asked.Text, heldStartOther)
	}

	heldUnorder(t, s, heldStartOther)
	run.pass()
	open, err := s.OpenQuestions(context.Background(), heldStartEpic)
	if err != nil {
		t.Fatalf("OpenQuestions: %v", err)
	}
	if len(open) != 0 {
		t.Errorf("open questions = %+v once the stopped-short predecessor's edge is removed, want none", open)
	}
	held := heldQuestions(t, s)
	if len(held) != 1 || held[0].Seq != asked.Seq || held[0].State != store.QuestionOvertaken {
		t.Errorf("held questions = %+v, want only Q%d, overtaken", held, asked.Seq)
	}
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Errorf("epic phase = %q while %s is under way, want %q", got, heldStartPredecessor, store.PhaseHeld)
	}

	heldStartRelease(t, s, heldStartPredecessor)
	run.pass()
	run.stop()
	heldStartedBecause(t, s, "once every contract it starts after had shipped")
}

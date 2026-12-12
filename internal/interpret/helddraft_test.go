package interpret

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// heldDraftWorld stores the design of the held-start tests with heldStartPredecessor still a draft, first written at
// the run clock's time, and heldStartEpic accepted after it, the edge recorded while the predecessor is a draft. The
// epic of heldStartEpic is held, since a draft has no epic to ship.
func heldDraftWorld(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateDesign(ctx, store.Design{
		ID: heldStartDesign, Title: "Held starts", Conversation: heldStartWriter, Created: runClock(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	if err := s.DraftContract(ctx, store.ContractDraft{
		ID: heldStartPredecessor, Design: heldStartDesign, Repository: runRepo, Title: "Draft predecessor",
		Body: "{}", Words: "Draft the contract", Writer: heldStartWriter, Created: runClock(), Updated: runClock(),
	}); err != nil {
		t.Fatalf("DraftContract %s: %v", heldStartPredecessor, err)
	}
	heldStartAccepted(t, s, heldStartEpic)
	if err := s.AddDesignEdge(ctx, heldStartDesign, heldStartEpic, heldStartPredecessor, "", runClock()); err != nil {
		t.Fatalf("AddDesignEdge after the draft %s: %v", heldStartPredecessor, err)
	}
	heldStartCreateEpic(t, s, heldStartEpic, "")
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Fatalf("epic %s phase = %q, want %q: its predecessor is a draft, with no epic that ships",
			heldStartEpic, got, store.PhaseHeld)
	}
}

// TestDesignHeldEpicWaitsOnADraftPredecessorUntilItsEpicShips asserts that an epic accepted after a predecessor that is
// still a draft is held through every stage of that predecessor: while it is a draft, when the held question names it
// as a draft with no epic; once it is proposed and accepted and its epic is under way, when the question is overtaken;
// and that the epic starts from origin's default branch only once the predecessor's epic has released.
func TestDesignHeldEpicWaitsOnADraftPredecessorUntilItsEpicShips(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldDraftWorld(t, s)
	origin := &heldOrigin{commit: heldStartCommit}
	run := startHeldRun(t, s, origin, make(chan time.Time))
	run.pass()

	question := heldOpenQuestion(t, s)
	says := heldStartPredecessor + " is still a draft, first written " + heldSince(runClock()) +
		", with no contract proposed and no epic"
	if !strings.Contains(question.Text, says) {
		t.Errorf("held question text = %q, want it to say %q", question.Text, says)
	}
	if n := origin.fetches.Load(); n != 0 {
		t.Fatalf("origin main fetches = %d while the predecessor is a draft, want none", n)
	}

	// The draft is proposed under its id and accepted, and its epic is made: the edge still names it, so the held epic
	// waits on that epic, which is under way.
	heldStartAccepted(t, s, heldStartPredecessor)
	heldStartCreateEpic(t, s, heldStartPredecessor, runBase)
	run.pass()
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Fatalf("epic phase = %q once the predecessor's epic is under way, want %q", got, store.PhaseHeld)
	}
	open, err := s.OpenQuestions(context.Background(), heldStartEpic)
	if err != nil {
		t.Fatalf("OpenQuestions %s: %v", heldStartEpic, err)
	}
	if len(open) != 0 {
		t.Errorf(
			"open questions = %+v once the predecessor's epic is under way, want the held question overtaken",
			open,
		)
	}
	if n := origin.fetches.Load(); n != 0 {
		t.Fatalf("origin main fetches = %d while the predecessor's epic is under way, want none", n)
	}

	heldStartRelease(t, s, heldStartPredecessor)
	run.pass()
	run.stop()
	if row := heldStartEpicRow(t, s); row.Phase != runPhase || row.Base != heldStartCommit {
		t.Errorf("epic phase = %q, base = %q once the predecessor shipped, want %q and %q",
			row.Phase, row.Base, runPhase, heldStartCommit)
	}
}

// TestDesignHeldEpicAskedOnceWhileItsDraftPredecessorIsRewritten asserts that a held epic whose predecessor is a draft
// is asked one held question, and no more when the draft is written again: the question names when the draft was
// first written, which a later write does not move.
func TestDesignHeldEpicAskedOnceWhileItsDraftPredecessorIsRewritten(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldDraftWorld(t, s)
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	run.pass()
	heldOpenQuestion(t, s)

	later := runClock().Add(time.Hour)
	if err := s.DraftContract(context.Background(), store.ContractDraft{
		ID: heldStartPredecessor, Design: heldStartDesign, Repository: runRepo, Title: "Draft predecessor, revised",
		Body: "{}", Words: "Revise the draft", Writer: heldStartWriter, Created: later, Updated: later,
	}); err != nil {
		t.Fatalf("DraftContract %s again: %v", heldStartPredecessor, err)
	}
	run.pass()
	run.stop()

	heldOpenQuestion(t, s)
	if got := len(heldQuestions(t, s)); got != 1 {
		t.Errorf("held questions = %d, want 1: a draft written again has not stopped short anew", got)
	}
}

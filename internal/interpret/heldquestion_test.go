package interpret

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// heldNoEpicWorld stores the design of the held-question tests whose predecessor has no epic: heldStartPredecessor is
// proposed, then accepted when accept is set, then set aside when setAside is set, and heldStartEpic starts after it.
// Its epic is held, since its predecessor has no shipped epic.
func heldNoEpicWorld(t *testing.T, s *store.Store, accept, setAside bool) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateDesign(ctx, store.Design{
		ID: heldStartDesign, Title: "Held starts", Conversation: heldStartWriter, Created: runClock(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	if err := s.ProposeContractInDesign(ctx, heldStartDesign, heldStartPredecessor, store.ContractVersion{
		Version: 1, Repository: runRepo, Title: "Contract " + heldStartPredecessor, Care: "serious", Body: "{}",
		Words: "Propose the contract", Writer: heldStartWriter, At: runClock().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContractInDesign %s: %v", heldStartPredecessor, err)
	}
	if accept {
		if err := s.AcceptContract(ctx, heldStartPredecessor, store.ContractChange{
			Words: "Accept the contract", At: runClock().Unix() + 1,
		}); err != nil {
			t.Fatalf("AcceptContract %s: %v", heldStartPredecessor, err)
		}
	}
	heldStartAccepted(t, s, heldStartEpic)
	if err := s.AddDesignEdge(ctx, heldStartDesign, heldStartEpic, heldStartPredecessor, "", runClock()); err != nil {
		t.Fatalf("AddDesignEdge after %s: %v", heldStartPredecessor, err)
	}
	if setAside {
		if err := s.SetAsideContract(ctx, heldStartPredecessor, store.ContractChange{
			Words: "Set the contract aside", At: runClock().Unix() + 2,
		}); err != nil {
			t.Fatalf("SetAsideContract %s: %v", heldStartPredecessor, err)
		}
	}
	heldStartCreateEpic(t, s, heldStartEpic, "")
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Fatalf("epic %s phase = %q, want %q: its predecessor has no epic that ships",
			heldStartEpic, got, store.PhaseHeld)
	}
}

// heldPredecessorAt moves the epic of heldStartPredecessor to phase at at, as EndEpic writes any phase.
func heldPredecessorAt(t *testing.T, s *store.Store, phase string, at time.Time) {
	t.Helper()
	if err := s.EndEpic(context.Background(), heldStartPredecessor, phase, "Moved to "+phase+".", nil, at); err != nil {
		t.Fatalf("EndEpic %s %s: %v", heldStartPredecessor, phase, err)
	}
}

// heldQuestions returns the questions of heldStartEpic labeled held, in seq order.
func heldQuestions(t *testing.T, s *store.Store) []store.EpicQuestion {
	t.Helper()
	var held []store.EpicQuestion
	for _, question := range heldStartEpicRow(t, s).Questions {
		if question.Label == store.HeldLabel {
			held = append(held, question)
		}
	}
	return held
}

// heldOpenQuestion checks that heldStartEpic is still held and has exactly one open question, a held question, and
// returns it.
func heldOpenQuestion(t *testing.T, s *store.Store) store.EpicQuestion {
	t.Helper()
	if phase := heldStartEpicRow(t, s).Phase; phase != store.PhaseHeld {
		t.Errorf("epic phase = %q, want %q: a predecessor that stopped short keeps the epic held",
			phase, store.PhaseHeld)
	}
	open, err := s.OpenQuestions(context.Background(), heldStartEpic)
	if err != nil {
		t.Fatalf("OpenQuestions %s: %v", heldStartEpic, err)
	}
	if len(open) != 1 || open[0].Label != store.HeldLabel {
		t.Fatalf("open questions = %+v, want exactly one question labeled %q", open, store.HeldLabel)
	}
	return open[0]
}

// heldSince returns at as a held question names when a predecessor entered its state.
func heldSince(at time.Time) string {
	return at.UTC().Format(time.RFC3339)
}

// TestDesignHeldEpicAskedWhenAPredecessorStopsShort asserts that a held epic whose predecessor has stopped short of
// shipping, in any of the ways it can, gets one held question over two passes that names the predecessor and what it
// is now, and stays held with nothing fetched. The second pass reads the same state again and asks nothing more.
func TestDesignHeldEpicAskedWhenAPredecessorStopsShort(t *testing.T) {
	t.Parallel()
	endedAt := runClock().Add(time.Minute)
	cases := []struct {
		name  string
		world func(t *testing.T, s *store.Store)
		says  string
	}{
		{
			name:  "contract proposed with no epic",
			world: func(t *testing.T, s *store.Store) { t.Helper(); heldNoEpicWorld(t, s, false, false) },
			says:  "its contract proposed since " + heldSince(runClock()) + " and no epic",
		},
		{
			name:  "contract accepted with no epic",
			world: func(t *testing.T, s *store.Store) { t.Helper(); heldNoEpicWorld(t, s, true, false) },
			says:  "its contract accepted since " + heldSince(runClock().Add(time.Second)) + " and no epic",
		},
		{
			name:  "contract set aside",
			world: func(t *testing.T, s *store.Store) { t.Helper(); heldNoEpicWorld(t, s, false, true) },
			says:  "its contract set_aside since " + heldSince(runClock().Add(2*time.Second)) + " and no epic",
		},
		{
			name: "epic stopped",
			world: func(t *testing.T, s *store.Store) {
				t.Helper()
				heldStartWorld(t, s, heldStartPredecessor)
				heldPredecessorAt(t, s, store.PhaseStopped, endedAt)
			},
			says: "its epic stopped since " + heldSince(endedAt),
		},
		{
			name: "epic ended with gaps",
			world: func(t *testing.T, s *store.Store) {
				t.Helper()
				heldStartWorld(t, s, heldStartPredecessor)
				if err := s.EndEpicWithGaps(context.Background(), heldStartPredecessor, "Ended with gaps.",
					store.GapsQuestion{
						Gaps: []string{"R2: no check ran"}, Recommended: store.ChoiceRelease,
						Why: "the check covers docs only",
					}, nil, endedAt); err != nil {
					t.Fatalf("EndEpicWithGaps %s: %v", heldStartPredecessor, err)
				}
			},
			says: "its epic ended_with_gaps since " + heldSince(endedAt),
		},
		{
			name: "epic closed abandoned",
			world: func(t *testing.T, s *store.Store) {
				t.Helper()
				heldStartWorld(t, s, heldStartPredecessor)
				if _, err := s.CloseEpic(
					context.Background(), heldStartPredecessor, "abandoned", "", store.CloserOwner,
					store.Maker{By: store.MakerOwner}, endedAt,
				); err != nil {
					t.Fatalf("CloseEpic %s: %v", heldStartPredecessor, err)
				}
			},
			says: "its epic closed_abandoned since " + heldSince(endedAt),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openRunStore(t)
			tc.world(t, s)
			origin := &heldOrigin{commit: heldStartCommit}
			run := startHeldRun(t, s, origin, make(chan time.Time))
			run.pass()
			run.stop()

			question := heldOpenQuestion(t, s)
			if !strings.Contains(question.Text, heldStartPredecessor+" has its contract ") ||
				!strings.Contains(question.Text, tc.says) {
				t.Errorf("held question text = %q, want it to name %s and say %s", question.Text,
					heldStartPredecessor, tc.says)
			}
			if got := len(heldQuestions(t, s)); got != 1 {
				t.Errorf("held questions = %d, want 1: a pass that reads the same state asks nothing more", got)
			}
			if n := origin.fetches.Load(); n != 0 {
				t.Errorf("origin main fetches = %d, want none while the epic is held", n)
			}
		})
	}
}

// TestDesignHeldEpicNotAskedWhileItsPredecessorIsUnderWay asserts that a held epic whose predecessor's epic is live
// gets no question over two passes.
func TestDesignHeldEpicNotAskedWhileItsPredecessorIsUnderWay(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	run.pass()
	run.stop()

	if got := heldStartEpicRow(t, s).Questions; len(got) != 0 {
		t.Errorf("questions = %+v, want none while the predecessor's epic is live", got)
	}
}

// TestDesignHeldEpicAskedAgainWhenAPredecessorChanges asserts that a predecessor that moves from one state short of
// shipping to another, while the held question is open, gets the epic a new held question that names the new state,
// and that the first question is overtaken in its write, so one held question stays open.
func TestDesignHeldEpicAskedAgainWhenAPredecessorChanges(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldPredecessorAt(t, s, store.PhaseStopped, runClock().Add(time.Minute))
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	first := heldOpenQuestion(t, s)

	closedAt := runClock().Add(2 * time.Minute)
	heldPredecessorAt(t, s, store.PhaseClosedAbandoned, closedAt)
	run.pass()
	run.stop()

	second := heldOpenQuestion(t, s)
	if second.Seq == first.Seq {
		t.Fatalf("open held question is Q%d still, want a new one", first.Seq)
	}
	if want := "its epic closed_abandoned since " + heldSince(closedAt); !strings.Contains(second.Text, want) {
		t.Errorf("new held question text = %q, want it to say %s", second.Text, want)
	}
	held := heldQuestions(t, s)
	if len(held) != 2 || held[0].State != store.QuestionOvertaken {
		t.Errorf("held questions = %+v, want the first overtaken and the second open", held)
	}
}

// TestDesignHeldEpicNotAskedAgainWhenAPredecessorUnderWayMoves asserts that a held epic with one stopped-short
// predecessor and one under way is not asked again when the one under way moves between live phases: its held question
// stays open, nothing is overtaken, and the question it was asked still names both predecessors.
func TestDesignHeldEpicNotAskedAgainWhenAPredecessorUnderWayMoves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor, heldStartOther)
	heldPredecessorAt(t, s, store.PhaseStopped, runClock().Add(time.Minute))
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	first := heldOpenQuestion(t, s)
	if !strings.Contains(first.Text, heldStartOther) || !strings.Contains(first.Text, heldStartPredecessor) {
		t.Fatalf("held question text = %q, want it to name both predecessors", first.Text)
	}

	for i, phase := range []string{"clean", runPhase} {
		if err := s.EndEpic(ctx, heldStartOther, phase, "Moved to "+phase+".", nil,
			runClock().Add(time.Duration(2+i)*time.Minute)); err != nil {
			t.Fatalf("EndEpic %s %s: %v", heldStartOther, phase, err)
		}
		run.pass()
	}
	run.stop()

	held := heldQuestions(t, s)
	if len(held) != 1 || held[0].Seq != first.Seq || held[0].State != store.QuestionOpen {
		t.Fatalf("held questions = %+v, want Q%d alone and still open", held, first.Seq)
	}
}

// TestDesignHeldEpicAskedAgainAfterAnOvertake asserts that a held question is not asked again while the predecessor stays
// as it was, that once the predecessor is under way again the question is overtaken and no new one is asked, and that the
// predecessor's stopping anew, in the phase it stopped in before, gets the epic a new held question. A held question
// offers no other, and its other choices start or close the epic, so the question here is overtaken, not answered.
func TestDesignHeldEpicAskedAgainAfterAnOvertake(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldPredecessorAt(t, s, store.PhaseStopped, runClock().Add(time.Minute))
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	first := heldOpenQuestion(t, s)
	run.pass()
	if got := len(heldQuestions(t, s)); got != 1 {
		t.Errorf("held questions after a pass that read the same state = %d, want 1", got)
	}

	heldPredecessorAt(t, s, runPhase, runClock().Add(2*time.Minute))
	run.pass()
	if got := len(heldQuestions(t, s)); got != 1 {
		t.Errorf("held questions while the predecessor is under way = %d, want 1", got)
	}

	stoppedAgain := runClock().Add(3 * time.Minute)
	heldPredecessorAt(t, s, store.PhaseStopped, stoppedAgain)
	run.pass()
	run.stop()

	second := heldOpenQuestion(t, s)
	if want := "its epic stopped since " + heldSince(stoppedAgain); !strings.Contains(second.Text, want) {
		t.Errorf("new held question text = %q, want it to say %s", second.Text, want)
	}
	held := heldQuestions(t, s)
	if len(held) != 2 || held[0].Seq != first.Seq || held[0].State != store.QuestionOvertaken {
		t.Errorf("held questions = %+v, want Q%d overtaken and the second open", held, first.Seq)
	}
}

// TestDesignHeldEpicQuestionOvertakenWhenItsPredecessorIsUnderWay asserts that an open held question is overtaken,
// with a tell that says no predecessor has stopped short, once the predecessor is under way again, and that nothing
// new is asked then.
func TestDesignHeldEpicQuestionOvertakenWhenItsPredecessorIsUnderWay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldPredecessorAt(t, s, store.PhaseStopped, runClock().Add(time.Minute))
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	heldOpenQuestion(t, s)

	heldPredecessorAt(t, s, runPhase, runClock().Add(2*time.Minute))
	run.pass()
	run.stop()

	held := heldQuestions(t, s)
	if len(held) != 1 || held[0].State != store.QuestionOvertaken {
		t.Fatalf("held questions = %+v, want the one question overtaken", held)
	}
	history, err := s.EpicHistory(ctx, heldStartEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	told := false
	for _, tell := range history.Tells {
		if strings.Contains(tell.Text, "is overtaken and takes no answer: no predecessor has stopped short") {
			told = true
		}
	}
	if !told {
		t.Errorf("tells = %+v, want one that the held question is overtaken as no predecessor stopped short",
			history.Tells)
	}
}

// TestDesignHeldEpicAnswerStart asserts that once the owner answers start to the held question, the next pass starts
// the epic from the commit origin main returns, although its predecessor has not shipped.
func TestDesignHeldEpicAnswerStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	heldNoEpicWorld(t, s, false, true)
	origin := &heldOrigin{commit: heldStartCommit}
	run := startHeldRun(t, s, origin, make(chan time.Time))
	question := heldOpenQuestion(t, s)

	if _, err := s.AnswerQuestion(
		ctx, heldStartEpic, "owner-start", "", question.Seq, store.ChoiceStart, store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatalf("AnswerQuestion start: %v", err)
	}
	if n := origin.fetches.Load(); n != 0 {
		t.Fatalf("origin main fetches before the pass after the answer = %d, want none", n)
	}
	run.pass()
	run.stop()

	row := heldStartEpicRow(t, s)
	if row.Base != heldStartCommit || row.StoredBase != heldStartCommit {
		t.Errorf("base = %q, stored base = %q, want both %q: the commit origin main returned", row.Base,
			row.StoredBase, heldStartCommit)
	}
	if row.Phase != runPhase {
		t.Errorf("epic phase = %q, want %q", row.Phase, runPhase)
	}
	if n := origin.fetches.Load(); n != 1 {
		t.Errorf("origin main fetches = %d, want 1: the pass after the answer", n)
	}
	wantWhy := fmt.Sprintf("as the answer start to its held question Q%d chose", question.Seq)
	if !slices.ContainsFunc(row.Decisions, func(decision store.EpicDecision) bool {
		return decision.ID == "held-start" && strings.Contains(decision.Text, wantWhy)
	}) {
		t.Errorf("decisions = %+v, want a held-start decision saying it started %s", row.Decisions, wantWhy)
	}
}

// TestDesignHeldEpicPredecessorSetAside asserts that when a predecessor's contract is set aside, the held epic is asked
// one held question over two passes and stays held.
func TestDesignHeldEpicPredecessorSetAside(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldNoEpicWorld(t, s, true, true)
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	run.pass()
	run.pass()
	run.stop()

	heldOpenQuestion(t, s)
}

// TestDesignHeldEpicPredecessorClosedUnshipped asserts that when a predecessor's epic is closed abandoned, the held
// epic is asked one held question over two passes and stays held.
func TestDesignHeldEpicPredecessorClosedUnshipped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	if _, err := s.CloseEpic(
		ctx, heldStartPredecessor, "abandoned", "", store.CloserOwner, store.Maker{By: store.MakerOwner}, runClock(),
	); err != nil {
		t.Fatalf("CloseEpic %s: %v", heldStartPredecessor, err)
	}
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	run.pass()
	run.pass()
	run.stop()

	heldOpenQuestion(t, s)
}

// TestDesignHeldEpicPredecessorEndedWithGaps asserts that when a predecessor's epic ends with gaps, the held epic is
// asked one held question over two passes and stays held.
func TestDesignHeldEpicPredecessorEndedWithGaps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	if err := s.EndEpicWithGaps(ctx, heldStartPredecessor, "Ended with gaps.", store.GapsQuestion{
		Gaps: []string{"R2: no check ran"}, Recommended: store.ChoiceRelease, Why: "the check covers docs only",
	}, nil, runClock()); err != nil {
		t.Fatalf("EndEpicWithGaps %s: %v", heldStartPredecessor, err)
	}
	run := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	run.pass()
	run.pass()
	run.stop()

	heldOpenQuestion(t, s)
}

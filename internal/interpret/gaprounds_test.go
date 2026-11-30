package interpret

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// gapBoundRerunPath returns the path of the rerun that the rerun_review action of planner turn turn starts.
func gapBoundRerunPath(turn int64) string {
	return fmt.Sprintf("%s/R%d.1/rerun", concludeNodeKind, turn)
}

// gapBoundRerunCostly returns the answers of the rerun at path of test_parsimony's review, whose two tries both end
// end for reason, so the rerun gives no verdict, and its gap names reason.
func gapBoundRerunCostly(path, end, reason string) []reviewLoopEnd {
	return []reviewLoopEnd{
		{path: path, part: "reviewer 1", end: end, status: "failed", reason: reason},
		{path: path, part: "reviewer 1 try 2", end: end, status: "failed", reason: reason},
	}
}

// gapBoundNoTurn completes no planner turn, so a pass leaves each planner turn to the test.
func gapBoundNoTurn(*testing.T, *store.Store) []string {
	return nil
}

// gapBoundCountGapCauses returns how many of causes are the cause of a gap trigger of test_parsimony's reviewer.
func gapBoundCountGapCauses(causes []string) int {
	count := 0
	for _, cause := range causes {
		if strings.HasPrefix(cause, "gap reviewer:"+reviewers.TestParsimony+": ") {
			count++
		}
	}
	return count
}

// gapBoundWantTurns fails the test unless the gap turns of the test epic are turns 1 to n of test_parsimony's reviewer,
// and nothing more.
func gapBoundWantTurns(t *testing.T, s *store.Store, n int) []store.GapTurn {
	t.Helper()
	turns, err := s.GapTurns(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("GapTurns: %v", err)
	}
	gap := "reviewer:" + reviewers.TestParsimony
	if len(turns) != n {
		t.Fatalf("gap turns = %+v, want turns 1 to %d of %s and no other", turns, n, gap)
	}
	for i, turn := range turns {
		if turn.Gap != gap || turn.Turn != int64(i+1) {
			t.Fatalf("gap turns = %+v, want turns 1 to %d of %s and no other", turns, n, gap)
		}
	}
	return turns
}

// gapBoundRerunRound answers the pending gap round of the test epic with a turn that reruns test_parsimony's review,
// drives the rerun to its end with both tries ending end for reason, and returns the causes the turn claimed.
func gapBoundRerunRound(t *testing.T, s *store.Store, runner *Runner, end, reason string) []string {
	t.Helper()
	turn, causes := gapTurnClaim(t, s, gapTurnRerunPlan())
	gapTurnCarryOut(t, s)
	path := gapBoundRerunPath(turn)
	reviewLoopDrive(t, s, runner, gapBoundRerunCostly(path, end, reason), gapBoundNoTurn)
	if run := runAt(t, s, path); run.State != store.NodeEnded {
		t.Fatalf("rerun run after turn %d = %+v, want it ended", turn, run)
	}
	return causes
}

// gapBoundStill is the start of the line a gap's cause carries when the previous gap round gave it a turn and changed
// nothing.
const gapBoundStill = noProgressPrefix + "gap round G"

// TestReviewerGapStaysLiveUntilDeclaredGapRounds: a test_parsimony reviewer that gives no verdict reaches the
// conclusion, which starts G1 with its gap trigger. Turns 1 and 2 each rerun the review, which gives no verdict again,
// each time ending another way, and each rerun is followed by another gap round: G3 starts after the second, since a
// gap has no bound on its turns, and no cause says the gap made no progress, since each rerun changed the gap's
// signature. Turn 3
// declares the gap, and the epic then ends ended_with_gaps, with one gaps question that holds the planner's reason and
// every turn's reason.
func TestReviewerGapStaysLiveUntilDeclaredGapRounds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openNodeStore(t)
	createReviewLoopEpic(t, s)
	runner := gapTurnRunner(t, s, &reviewLoopSteps{store: s}, kinds.Reviewer{Name: reviewers.TestParsimony})
	claimed := reviewLoopDrive(t, s, runner, gapTurnCostlyScript(), gapTurnPlanBefore)
	for round, end := range []string{"overtime", "silent"} {
		gapTurnWantPending(t, s, "gap reviewer:"+reviewers.TestParsimony+": ")
		if plan := runAt(t, s, fmt.Sprintf("conclude/G%d/fix", round+1)); plan.State != store.NodeRunning {
			t.Fatalf("gap round %d plan = %+v, want it running", round+1, plan)
		}
		claimed = append(claimed, gapBoundRerunRound(t, s, runner, end, "the reviewer "+end)...)
	}
	if plan := runAt(t, s, "conclude/G3/fix"); plan.State != store.NodeRunning {
		t.Fatalf("third gap round plan = %+v, want it running", plan)
	}
	if phase := epicOf(t, s).Phase; phase == phaseEndedWithGaps {
		t.Fatalf("epic phase = %q while its gap is live", phase)
	}

	const declared = "the reviewer needs the owner's call on the test"
	_, causes := gapTurnClaim(t, s, store.EpicPlan{
		Decisions: []string{}, Outline: "declare the gap", Outcome: "complete",
		Unresolvable: []store.GapDeclaration{{
			Gap: "reviewer:" + reviewers.TestParsimony, Reason: declared, Recommended: store.ChoiceCorrect,
		}},
	})
	claimed = append(claimed, causes...)
	reviewLoopDrive(t, s, runner, nil, gapBoundNoTurn)
	if phase := epicOf(t, s).Phase; phase != phaseEndedWithGaps {
		t.Errorf("epic phase = %q, want %q", phase, phaseEndedWithGaps)
	}
	for _, run := range runsOf(t, s) {
		if strings.HasPrefix(run.Path, "conclude/G4") {
			t.Errorf("node run %s started after the planner declared the gap", run.Path)
		}
	}

	turns := gapBoundWantTurns(t, s, 3)
	if got := gapBoundCountGapCauses(claimed); got != 3 {
		t.Errorf("planner turns claimed with a gap trigger = %d, want 3", got)
	}
	for _, cause := range claimed {
		if strings.Contains(cause, gapBoundStill) {
			t.Errorf("claimed cause %q says no progress, but each rerun changed the gap's signature", cause)
		}
	}
	questions, err := s.OpenQuestions(ctx, runEpic)
	if err != nil {
		t.Fatalf("OpenQuestions: %v", err)
	}
	if len(questions) != 1 || questions[0].Label != store.GapsLabel {
		t.Fatalf("open questions = %+v, want one gaps question", questions)
	}
	wants := make([]string, 0, 1+len(turns))
	wants = append(wants, "planner: "+declared)
	for _, turn := range turns {
		wants = append(wants, fmt.Sprintf("gap round G%d: %s", turn.Turn, turn.Reason))
	}
	for _, want := range wants {
		if !strings.Contains(questions[0].Text, want) {
			t.Errorf("gaps question %q does not hold %q", questions[0].Text, want)
		}
	}
}

// TestGapRoundThatChangesNothingSaysSoGapRounds: a gap round whose turn reruns the reviewer, a return the planner's
// check accepts, whose rerun ends the way the first review did at the same stored base, made no progress, whatever the
// wording of its reason: the next gap round's trigger for the gap says so on the line after the gap's own, naming G1,
// the base, the signature and what G1's turns did. A rerun that ends another way changes the signature, and the round
// after it says nothing of the kind. A rerun that then ends as the first two did again matches both earlier turns, so
// a gap that cycles at one stored base is stalled too.
func TestGapRoundThatChangesNothingSaysSoGapRounds(t *testing.T) {
	t.Parallel()
	s, _ := openNodeStore(t)
	createReviewLoopEpic(t, s)
	runner := gapTurnRunner(t, s, &reviewLoopSteps{store: s}, kinds.Reviewer{Name: reviewers.TestParsimony})
	reviewLoopDrive(t, s, runner, gapTurnCostlyScript(), gapTurnPlanBefore)
	gapTurnWantPending(t, s, "gap reviewer:"+reviewers.TestParsimony+": ")
	base := epicOf(t, s).StoredBase

	gapBoundRerunRound(t, s, runner, "failed", "another wording of the crash")
	if plan := runAt(t, s, "conclude/G2/fix"); plan.State != store.NodeRunning {
		t.Fatalf("second gap round plan = %+v, want it running", plan)
	}
	pending := gapTurnPending(t, s)
	if len(pending) != 1 {
		t.Fatalf("pending gap triggers = %+v, want one", pending)
	}
	lines := strings.Split(pending[0].Cause, "\n")
	want := gapBoundStill + "1 gave this gap a turn at this same stored base " + base +
		" with this same signature (end failed), so the gap is as it was then; since then: G1 reran " +
		reviewers.TestParsimony + "."
	if len(lines) < 3 || !strings.HasPrefix(lines[0], "gap reviewer:"+reviewers.TestParsimony+": ") ||
		!strings.HasPrefix(lines[1], want) || !strings.Contains(lines[1], "ask a question") || lines[2] != "verdicts:" {
		t.Fatalf("second round's cause = %q, want its gap line, the line %q..., then its verdicts", pending[0].Cause,
			want)
	}

	gapBoundRerunRound(t, s, runner, "overtime", "ran long")
	pending = gapTurnPending(t, s)
	if len(pending) != 1 || strings.Contains(pending[0].Cause, gapBoundStill) {
		t.Fatalf("third round's triggers = %+v, want one that does not say no progress after a new signature", pending)
	}

	gapBoundRerunRound(t, s, runner, "failed", "the crash once more")
	pending = gapTurnPending(t, s)
	if len(pending) != 1 || !strings.Contains(pending[0].Cause, gapBoundStill+"1, G2 gave this gap a turn") {
		t.Fatalf("fourth round's triggers = %+v, want one naming G1 and G2, whose signature it has again", pending)
	}
}

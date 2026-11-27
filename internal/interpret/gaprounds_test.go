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
// failed for reason, so the rerun gives no verdict, and its gap names reason.
func gapBoundRerunCostly(path, reason string) []reviewLoopEnd {
	return []reviewLoopEnd{
		{path: path, part: "reviewer 1", end: "failed", status: "failed", reason: reason},
		{path: path, part: "reviewer 1 try 2", end: "failed", status: "failed", reason: reason},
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
// drives the rerun to its end with both tries failing for reason, and returns the causes the turn claimed.
func gapBoundRerunRound(t *testing.T, s *store.Store, runner *Runner, reason string) []string {
	t.Helper()
	turn, causes := gapTurnClaim(t, s, gapTurnRerunPlan())
	gapTurnCarryOut(t, s)
	path := gapBoundRerunPath(turn)
	reviewLoopDrive(t, s, runner, gapBoundRerunCostly(path, reason), gapBoundNoTurn)
	if run := runAt(t, s, path); run.State != store.NodeEnded {
		t.Fatalf("rerun run after turn %d = %+v, want it ended", turn, run)
	}
	return causes
}

// gapBoundStill is the start of the line a gap's cause carries when the previous gap round gave it a turn and changed
// nothing.
const gapBoundStill = kinds.NoProgressPrefix + "gap round G"

// TestReviewerGapStaysLiveUntilDeclaredGapRounds: a test_parsimony reviewer that gives no verdict reaches the
// conclusion, which starts G1 with its gap trigger. Turns 1 and 2 each rerun the review, which gives no verdict again,
// each time for another reason, and each rerun is followed by another gap round: G3 starts after the second, since a
// gap has no bound on its turns, and no cause says the gap made no progress, since each rerun changed the gap. Turn 3
// declares the gap, and the epic then ends ended_with_gaps, with one gaps question that holds the planner's reason and
// every turn's reason.
func TestReviewerGapStaysLiveUntilDeclaredGapRounds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openNodeStore(t)
	createReviewLoopEpic(t, s)
	runner := gapTurnRunner(t, s, &reviewLoopSteps{store: s}, kinds.Reviewer{Name: reviewers.TestParsimony})
	claimed := reviewLoopDrive(t, s, runner, gapTurnCostlyScript(), gapTurnPlanBefore)
	for round := 1; round <= 2; round++ {
		gapTurnWantPending(t, s, "gap reviewer:"+reviewers.TestParsimony+": ")
		if plan := runAt(t, s, fmt.Sprintf("conclude/G%d/fix", round)); plan.State != store.NodeRunning {
			t.Fatalf("gap round %d plan = %+v, want it running", round, plan)
		}
		claimed = append(
			claimed,
			gapBoundRerunRound(t, s, runner, fmt.Sprintf("lint gate crashed on try %d", round))...)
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
			t.Errorf("claimed cause %q says no progress, but each rerun changed the gap", cause)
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
		wants = append(wants, fmt.Sprintf("turn %d: %s", turn.Turn, turn.Reason))
	}
	for _, want := range wants {
		if !strings.Contains(questions[0].Text, want) {
			t.Errorf("gaps question %q does not hold %q", questions[0].Text, want)
		}
	}
}

// TestGapRoundThatChangesNothingSaysSoGapRounds: a gap round whose turn reruns the reviewer, a return the planner's
// check accepts, but whose rerun gives the same gap at the same stored base, the reason differing only in its steps'
// ids, made no progress: the next gap round's trigger for the gap says so on the line after the gap's own, naming G1
// and what the planner may do. A round whose rerun gives the gap for another reason made progress, and the round after
// it says nothing of the kind.
func TestGapRoundThatChangesNothingSaysSoGapRounds(t *testing.T) {
	t.Parallel()
	s, _ := openNodeStore(t)
	createReviewLoopEpic(t, s)
	runner := gapTurnRunner(t, s, &reviewLoopSteps{store: s}, kinds.Reviewer{Name: reviewers.TestParsimony})
	reviewLoopDrive(t, s, runner, gapTurnCostlyScript(), gapTurnPlanBefore)
	gapTurnWantPending(t, s, "gap reviewer:"+reviewers.TestParsimony+": ")

	gapBoundRerunRound(t, s, runner, gapTurnFailure)
	if plan := runAt(t, s, "conclude/G2/fix"); plan.State != store.NodeRunning {
		t.Fatalf("second gap round plan = %+v, want it running", plan)
	}
	pending := gapTurnPending(t, s)
	if len(pending) != 1 {
		t.Fatalf("pending gap triggers = %+v, want one", pending)
	}
	lines := strings.Split(pending[0].Cause, "\n")
	if len(lines) < 3 || !strings.HasPrefix(lines[0], "gap reviewer:"+reviewers.TestParsimony+": ") ||
		!strings.HasPrefix(lines[1], gapBoundStill+"1 gave this gap a turn") ||
		!strings.Contains(lines[1], "declare it in unresolvable") || lines[2] != "verdicts:" {
		t.Fatalf("second round's cause = %q, want its gap line, the line that G1 made no progress, then its verdicts",
			pending[0].Cause)
	}

	gapBoundRerunRound(t, s, runner, "the linter ran out of memory")
	if plan := runAt(t, s, "conclude/G3/fix"); plan.State != store.NodeRunning {
		t.Fatalf("third gap round plan = %+v, want it running", plan)
	}
	pending = gapTurnPending(t, s)
	if len(pending) != 1 || strings.Contains(pending[0].Cause, gapBoundStill) {
		t.Fatalf("third round's triggers = %+v, want one that does not say no progress after a changed gap", pending)
	}
}

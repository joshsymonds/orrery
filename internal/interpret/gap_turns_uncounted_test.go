package interpret

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// uncountedClock is the fake clock of TestGapTurnsUncounted. It reads the time it was last moved to, and tick moves it on
// by a minute, so each step of the test is stamped at a time of its own.
type uncountedClock struct {
	at time.Time
}

// now returns the clock's time.
func (c *uncountedClock) now() time.Time {
	return c.at
}

// tick moves the clock on by a minute.
func (c *uncountedClock) tick() {
	c.at = c.at.Add(time.Minute)
}

// uncountedRunner returns a runner over s that starts the steps of the enabled reviewers through steps, and reads the
// clock for each time it stamps.
func uncountedRunner(
	t *testing.T, s *store.Store, steps *reviewLoopSteps, clock *uncountedClock, enabled ...kinds.Reviewer,
) *Runner {
	t.Helper()
	return New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Steps: steps,
		Reviewers: &gapTurnReviewers{reviewWorkReviewers: &reviewWorkReviewers{}, enabled: enabled},
		Ending:    s, Getenv: reviewWorkGetenv(t), Now: clock.now,
	})
}

// uncountedDrive passes runner over the test epic until a pass changes nothing. Each pass is stamped a minute after the
// last, answers the steps of script, and completes the planner turn the epic waits on, unless a gap trigger waits for its
// own turn (gapTurnPlanBefore).
func uncountedDrive(
	t *testing.T, s *store.Store, runner *Runner, clock *uncountedClock, script []reviewLoopEnd,
) {
	t.Helper()
	before := reviewLoopFlowOf(t, s)
	for range reviewLoopPasses {
		clock.tick()
		runner.Pass(context.Background())
		reviewLoopAnswer(t, s, script)
		gapTurnPlanBefore(t, s)
		after := reviewLoopFlowOf(t, s)
		if reflect.DeepEqual(after, before) {
			return
		}
		before = after
	}
	t.Fatalf("the flow still changes after %d passes", reviewLoopPasses)
}

// uncountedTurn claims the planner turn the test epic waits on at the clock's time, renders the prompt it is given with
// the gap history it is woken for, and completes the turn with plan. It returns the turn's seq, the cause of each trigger
// it claimed, and its prompt.
func uncountedTurn(
	t *testing.T, s *store.Store, clock *uncountedClock, plan store.EpicPlan,
) (int64, []string, string) {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, runEpic, clock.now())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	triggers, err := s.TurnTriggers(ctx, runEpic, turn.Seq)
	if err != nil {
		t.Fatalf("TurnTriggers of turn %d: %v", turn.Seq, err)
	}
	causes := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		causes = append(causes, trigger.Cause)
	}
	row, err := s.Epic(ctx, runEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	gaps, err := planner.GapHistory(ctx, s, row, triggers)
	if err != nil {
		t.Fatalf("GapHistory of turn %d: %v", turn.Seq, err)
	}
	prompt, err := planner.Prompt(row, turn.Seq, triggers, nil, nil, planner.Held{Gaps: gaps})
	if err != nil {
		t.Fatalf("Prompt of turn %d: %v", turn.Seq, err)
	}
	if err = s.CompleteTurn(ctx, runEpic, turn.Seq, plan, clock.now()); err != nil {
		t.Fatalf("CompleteTurn of turn %d: %v", turn.Seq, err)
	}
	return turn.Seq, causes, prompt
}

// uncountedCarryOut carries out each pending planner action of the test epic at the clock's time.
func uncountedCarryOut(t *testing.T, s *store.Store, clock *uncountedClock) {
	t.Helper()
	ctx := context.Background()
	actions, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	for _, action := range actions {
		if _, err = s.CarryOutAction(ctx, action, clock.now()); err != nil {
			t.Fatalf("CarryOutAction: %v", err)
		}
	}
}

// uncountedLine returns the line of prompt that starts with prefix, and fails the test when no line does.
func uncountedLine(t *testing.T, prompt, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	t.Fatalf("prompt has no line starting %q:\n%s", prefix, prompt)
	return ""
}

// uncountedWantParts fails the test unless line holds each of parts.
func uncountedWantParts(t *testing.T, line string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(line, part) {
			t.Errorf("line %q does not hold %q", line, part)
		}
	}
}

// TestGapTurnsUncounted: a test_parsimony reviewer that gives no verdict gets a gap round for each planner turn that moves
// its epic, and no count stops them. Rounds G1 to G5 are each given, none refused by the store. Turns 1 to 4 each rerun
// the review, which moves the epic, so the next round is given. Turn 5 does nothing, so the epic has not moved since it,
// and no sixth round starts. The epic rests in review, and the stall check parks it. Each gap turn's prompt lists the
// gap's earlier turns, what each did, and what changed since the last of them.
func TestGapTurnsUncounted(t *testing.T) {
	t.Parallel()
	s, _ := openNodeStore(t)
	createReviewLoopEpic(t, s)
	clock := &uncountedClock{at: runClock().Add(time.Hour)}
	runner := uncountedRunner(t, s, &reviewLoopSteps{store: s}, clock, kinds.Reviewer{Name: reviewers.TestParsimony})
	uncountedDrive(t, s, runner, clock, gapTurnCostlyScript())

	const rounds = 5
	gap := "reviewer:" + reviewers.TestParsimony
	seqs := make([]int64, 0, rounds)
	prompts := make([]string, 0, rounds)
	gapCauses := 0
	for round := 1; round <= rounds; round++ {
		gapTurnWantPending(t, s, "gap "+gap+": ")
		if plan := runAt(t, s, fmt.Sprintf("conclude/G%d/fix", round)); plan.State != store.NodeRunning {
			t.Fatalf("gap round %d plan = %+v, want it running", round, plan)
		}
		plan := gapTurnRerunPlan()
		if round == rounds {
			plan = store.EpicPlan{Decisions: []string{}, Outline: "nothing to change", Outcome: "complete"}
		}
		seq, causes, prompt := uncountedTurn(t, s, clock, plan)
		seqs = append(seqs, seq)
		prompts = append(prompts, prompt)
		gapCauses += gapBoundCountGapCauses(causes)
		if round == rounds {
			uncountedDrive(t, s, runner, clock, nil)
			continue
		}
		uncountedCarryOut(t, s, clock)
		path := gapBoundRerunPath(seq)
		uncountedDrive(t, s, runner, clock, gapBoundRerunCostly(path))
		if run := runAt(t, s, path); run.State != store.NodeEnded {
			t.Fatalf("rerun run of turn %d = %+v, want it ended", seq, run)
		}
	}

	gapBoundWantTurns(t, s, rounds)
	if gapCauses != rounds {
		t.Errorf("planner turns claimed with a gap trigger = %d, want %d", gapCauses, rounds)
	}
	for round := 1; round <= rounds; round++ {
		if run := runAt(t, s, fmt.Sprintf("conclude/G%d/fix", round)); run.State != store.NodeEnded {
			t.Errorf("gap round %d plan = %+v, want it ended", round, run)
		}
	}
	for _, run := range runsOf(t, s) {
		if strings.HasPrefix(run.Path, fmt.Sprintf("%s/G%d/", concludeNodeKind, rounds+1)) {
			t.Errorf("node run %s started after the gap's last turn moved nothing", run.Path)
		}
	}
	if phase := epicOf(t, s).Phase; phase == phaseEndedWithGaps {
		t.Errorf("epic phase = %q, want the epic to rest in review", phase)
	}
	if park := epicOf(t, s).ParkClass; park != store.ParkClassStall {
		t.Errorf("park class = %q, want the stall park %q", park, store.ParkClassStall)
	}

	if strings.Contains(prompts[0], "\n## Gap turns\n") {
		t.Errorf("round 1 prompt has a Gap turns section with no earlier turn:\n%s", prompts[0])
	}
	for round := 2; round <= rounds; round++ {
		prompt := prompts[round-1]
		if !strings.Contains(prompt, "\n## Gap turns\n") {
			t.Fatalf("round %d prompt has no Gap turns section:\n%s", round, prompt)
		}
		for earlier := 1; earlier < round; earlier++ {
			line := uncountedLine(t, prompt, fmt.Sprintf("gap %s turn %d (", gap, earlier))
			uncountedWantParts(t, line,
				fmt.Sprintf("planner turns %d; actions rerun_review %s; tasks planned none;",
					seqs[earlier-1], reviewers.TestParsimony),
				"node runs moved ", gapBoundRerunPath(seqs[earlier-1]),
			)
		}
		// The last earlier turn is round-1. Its rerun_review is the action the since line counts, so the actions move
		// from round-2 to round-1.
		line := uncountedLine(t, prompt, fmt.Sprintf("since gap %s turn %d ", gap, round-1))
		uncountedWantParts(t, line, "the epic has moved: ", fmt.Sprintf("actions %d to %d", round-2, round-1))
	}
}

package planner

import (
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// The llm-cutover epic of the test is invented. Its release stopped at a judge, a release_step park, and its planner asked
// Q2 to Q4 on that park. Each of their choices holds the epic to a wait for main on one file of the runner's repository:
// cutoverWaitsTimes names a check of 10 minutes and a max of 2 hours, and cutoverWaitsDefaults names neither.
const (
	cutoverPark          = "the llm-cutover release stopped at its judge"
	cutoverUntil         = `"until":[{"repository":"/work/synthetic-repo","ref":"main","path":"docs/contract.md"}]`
	cutoverWaitsTimes    = `{"for":"main",` + cutoverUntil + `,"check":"10m","max":"2h"}`
	cutoverWaitsDefaults = `{"for":"main",` + cutoverUntil + `}`
)

// The lines a hold choice of the cutover questions gives in the steerer's question event and the owner's notice: the
// line of a choice with cutoverWaitsTimes, and of one with cutoverWaitsDefaults, which takes the defaults.
const (
	timesHoldLine   = "  hold: Hold the epic until the wait's conditions hold. (waits for main, check 10m0s, max 2h0m0s)"
	defaultHoldLine = "  hold: Hold the epic until the wait's conditions hold. (waits for main, check 30m0s, max 8h0m0s)"
)

// cutoverQuestion returns a question that asks whether to hold the epic: a choice hold that declares waits, a choice plain
// that declares none, and hold recommended.
func cutoverQuestion(label, waits string) store.EpicQuestionInput {
	return store.EpicQuestionInput{
		Label: label, Text: "Hold the epic until its cutover lands?",
		Choices: []store.EpicChoice{
			{ID: "hold", Does: "Hold the epic until the wait's conditions hold.", Waits: waits},
			{ID: "plain", Does: "Go on without a wait."},
		},
		Recommended: "hold", Why: "Synthetic reason.", Confidence: "medium",
	}
}

// cutoverWait returns the standing wait a hold answered as decision seq of the runner epic stores: its check and max, and
// its conditions, starting at claimedAt.
func cutoverWait(decision string, seq int64, check, longest time.Duration) store.Wait {
	return store.Wait{
		Epic: runnerEpicID, Seq: seq, For: "main",
		Until:    []store.WaitCondition{{Repository: runnerRepo, Ref: "main", Path: "docs/contract.md"}},
		Decision: decision, Start: claimedAt(), Check: check, Max: longest,
		NextCheck: claimedAt().Add(check), Deadline: claimedAt().Add(longest), Seen: []string{}, State: "standing",
	}
}

// answerHold has the steerer answer question seq of the runner epic with hold, as decision id, naming times, and fails the
// test when the answer is refused.
func answerHold(t *testing.T, s *store.Store, seq int64, id string, times store.WaitTimes) {
	t.Helper()
	if _, err := s.AnswerQuestionWaiting(
		t.Context(), runnerEpicID, id, "Hold it.", seq, "hold", times, store.Maker{}, claimedAt(),
	); err != nil {
		t.Fatalf("AnswerQuestionWaiting of Q%d: %v", seq, err)
	}
}

// checkStandingWait checks that the runner epic holds the standing wait want.
func checkStandingWait(t *testing.T, s *store.Store, want store.Wait) {
	t.Helper()
	got, found, err := s.StandingWait(t.Context(), runnerEpicID)
	if err != nil || !found {
		t.Fatalf("StandingWait = found %t, error %v, want a standing wait", found, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("standing wait = %+v, want %+v", got, want)
	}
}

// checkAnswered checks that question seq of the runner epic is answered with choice.
func checkAnswered(t *testing.T, s *store.Store, seq int64, choice string) {
	t.Helper()
	for _, question := range epicOf(t, s).Questions {
		if question.Seq == seq {
			if question.State != "answered" || question.Choice != choice {
				t.Errorf("Q%d = state %q choice %q, want answered with %q",
					seq, question.State, question.Choice, choice)
			}
			return
		}
	}
	t.Errorf("the runner epic has no Q%d", seq)
}

// checkCutoverPark checks that the runner epic is still parked by its release_step park.
func checkCutoverPark(t *testing.T, s *store.Store) {
	t.Helper()
	if epic := epicOf(t, s); epic.Parked != cutoverPark || epic.ParkClass != store.ParkClassReleaseStep {
		t.Errorf("park of epic = %q %q, want %q %q",
			epic.ParkClass, epic.Parked, store.ParkClassReleaseStep, cutoverPark)
	}
}

// assertQuiet checks that the planner's passes so far started no step and claimed no turn beyond turns, and that the runner
// epic holds questions questions: a standing wait before its first check wakes nothing and asks nothing.
func assertQuiet(t *testing.T, s *store.Store, steps *fakeSteps, turns, questions int) {
	t.Helper()
	if n := len(steps.started()); n != 0 {
		t.Errorf("steps started = %d while the wait stands, want none", n)
	}
	epic := epicOf(t, s)
	if len(epic.Turns) != turns {
		t.Errorf("turns of the epic = %d while the wait stands, want %d", len(epic.Turns), turns)
	}
	if len(epic.Questions) != questions {
		t.Errorf("questions of the epic = %d while the wait stands, want %d", len(epic.Questions), questions)
	}
}

// deliveredEvent returns the text of the one delivery of the event with id, and fails the test when it is not delivered
// once.
func deliveredEvent(t *testing.T, deliver *fakeCallerDeliver, id string) string {
	t.Helper()
	var texts []string
	for _, req := range deliver.delivered {
		if req.PromptID == id {
			texts = append(texts, req.Text)
		}
	}
	if len(texts) != 1 {
		t.Fatalf("deliveries of event %s = %d, want 1", id, len(texts))
	}
	return texts[0]
}

// noticeNames reports whether one of the notices router shows has a body with line in it.
func noticeNames(t *testing.T, router *fakeAttentionRouter, line string) bool {
	t.Helper()
	for _, n := range router.notices {
		if strings.Contains(shownOf(t, n).desk.Body, line) {
			return true
		}
	}
	return false
}

// TestWaitChoiceHolds replays Q2 to Q4 of the invented llm-cutover epic, held on a release_step park, and the steerer's
// answers to them. It checks that each answer is recorded with its decision and carries its wait, which takes the answer's
// times, else the choice's, else the defaults. It checks that an answer to a choice that waits adds no trigger and leaves
// the park, that passes of the planner before the first check start no step, claim no turn and ask no question, that the
// steerer's question event and the owner's notice name each choice's wait, and that an other answer adds its trigger
// alone. The clock is claimedAt throughout, and the timer is a fake that never fires.
func TestWaitChoiceHolds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "steerer", callerEpicQuestionPlan())
	addCallerEngine(t, s, "steerer", store.KindEngine)
	if err := s.ParkEpic(ctx, runnerEpicID, store.ParkClassReleaseStep, cutoverPark, claimedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	turn := claimAttentionTurn(t, s)
	cutover := store.PlannerTurnResult{
		Questions: []store.EpicQuestionInput{
			cutoverQuestion("cutover-rollout", cutoverWaitsTimes),
			cutoverQuestion("cutover-judge", cutoverWaitsTimes),
			cutoverQuestion("cutover-ticks", cutoverWaitsDefaults),
		},
		Outcome: "wait",
	}
	if err := s.CompleteTurn(ctx, runnerEpicID, turn, cutover, claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	deliver := &fakeCallerDeliver{}
	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))
	for _, check := range []struct {
		seq  string
		line string
	}{{"Q2", timesHoldLine}, {"Q3", timesHoldLine}, {"Q4", defaultHoldLine}} {
		event := deliveredEvent(t, deliver, "epic:"+runnerEpicID+":"+check.seq)
		if !strings.Contains(event, check.line) {
			t.Errorf("question event of %s = %q, want the line %q", check.seq, event, check.line)
		}
	}

	steps := newFakeSteps()
	timers := newHandTimers(&steps.changeNotice)
	var reads atomic.Int64
	cfg := runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads))
	cfg.NewTimer = timers.newTimer
	runner := New(cfg)

	// Q2's choice names a check and a max, and the answer names others: the answer's times are stored.
	answerHold(t, s, 2, "D2", store.WaitTimes{Check: 5 * time.Minute, Max: time.Hour})
	checkStandingWait(t, s, cutoverWait("D2", 1, 5*time.Minute, time.Hour))
	if got := decisionOf(t, s, "D2"); got != "Hold it." {
		t.Errorf("decision D2 = %q, want the answer's text", got)
	}
	checkAnswered(t, s, 2, "hold")
	checkCutoverPark(t, s)
	passRunner(t, runner, 3)
	runner.WaitTurns()
	assertQuiet(t, s, steps, 2, 4)

	// Q3 is escalated to the owner before it is answered, so the owner's notice of it names the wait its choice holds.
	if _, err := s.EscalateQuestion(
		ctx, runnerEpicID, 3, "the steerer will not guess the judge", store.Maker{}, claimedAt(),
	); err != nil {
		t.Fatalf("EscalateQuestion of Q3: %v", err)
	}
	router := &fakeAttentionRouter{}
	attentionOver(s, router).pass(ctx)
	if !noticeNames(t, router, timesHoldLine) {
		t.Errorf("owner's notices name no wait with line %q", timesHoldLine)
	}

	// Q3's choice names a check and a max and its answer names none: the choice's times are stored.
	answerHold(t, s, 3, "D3", store.WaitTimes{})
	checkStandingWait(t, s, cutoverWait("D3", 2, 10*time.Minute, 2*time.Hour))

	// Q4's choice names no time and its answer names none: the defaults are stored.
	answerHold(t, s, 4, "D4", store.WaitTimes{})
	checkStandingWait(t, s, cutoverWait("D4", 3, store.DefaultWaitCheck, store.DefaultWaitMax))
	checkCutoverPark(t, s)
	passRunner(t, runner, 3)
	runner.WaitTurns()
	assertQuiet(t, s, steps, 2, 4)

	// An other answer to Q1 adds its answer trigger. The turn it wakes claims that trigger and no other, so the answers to
	// the choices that wait added none, and the standing wait is kept.
	if _, err := s.AnswerQuestion(
		ctx, runnerEpicID, "D5", "Keep the store in SQLite.", 1, store.ChoiceOther, store.Maker{}, claimedAt(),
	); err != nil {
		t.Fatalf("AnswerQuestion of Q1 with other: %v", err)
	}
	woken, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn after the other answer: %v", err)
	}
	triggers, err := s.TurnTriggers(ctx, runnerEpicID, woken.Seq)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	ids := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		ids = append(ids, trigger.ID)
	}
	if want := []string{"answer:D5"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("triggers of the turn the other answer woke = %q, want %q", ids, want)
	}
	checkStandingWait(t, s, cutoverWait("D4", 3, store.DefaultWaitCheck, store.DefaultWaitMax))
}

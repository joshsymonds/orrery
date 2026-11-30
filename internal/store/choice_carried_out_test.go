package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// carriedOutRow is one row of TestChoiceCarriedOut. It answers one choice of one question kind and checks the effect the
// answer has in the store. choice is the choice it answers. label is the engine label of the row's question, and class
// the park class of its park question, each "" when the row covers none: a planner question and an orchestrator's ask
// carry no engine label, and a row of another kind has no park class.
type carriedOutRow struct {
	name   string
	label  string
	class  ParkClass
	choice string
	check  func(t *testing.T)
}

// carriedOutRows is the table TestChoiceCarriedOut runs: one row for each choice each question kind the engine builds
// offers, with the park classes that open a park question answered retry.
func carriedOutRows() []carriedOutRow {
	return []carriedOutRow{
		{name: "planner/declared", choice: "first", check: checkPlannerDeclared},
		{name: "planner/other", choice: ChoiceOther, check: checkPlannerOther},
		{name: "planner/waits", choice: "hold", check: checkPlannerWaits},
		{name: "planner/releases/resumes", choice: "resume", check: checkPlannerReleaseResumes},
		{name: "planner/releases/refused", choice: "resume", check: checkPlannerReleaseRefused},
		{name: "park/retry/branch", label: ParkLabel, class: ParkClassBranch, choice: ChoiceRetry,
			check: checkParkRetryBranch},
		{name: "park/retry/ref_move", label: ParkLabel, class: ParkClassRefMove, choice: ChoiceRetry,
			check: checkParkRetryRefMove},
		{name: "park/retry/orchestrator", label: ParkLabel, class: ParkClassOrchestrator, choice: ChoiceRetry,
			check: checkParkRetryOrchestrator},
		{name: "park/retry/handed_over", label: ParkLabel, class: ParkClassHandedOver, choice: ChoiceRetry,
			check: checkParkRetryHandedOver},
		{
			name:   "park/retry/unclassed",
			label:  ParkLabel,
			class:  "",
			choice: ChoiceRetry,
			check:  checkParkRetryUnclassed,
		},
		{name: "park/other", label: ParkLabel, class: ParkClassBranch, choice: ChoiceOther, check: checkParkOther},
		{name: "park/stall", class: ParkClassStall, check: checkParkStall},
		{name: "wait-deadline/wait", label: WaitDeadlineLabel, choice: ChoiceWait, check: checkWaitDeadlineWait},
		{name: "wait-deadline/retry", label: WaitDeadlineLabel, choice: ChoiceRetry, check: checkWaitDeadlineRetry},
		{name: "wait-deadline/close", label: WaitDeadlineLabel, choice: ChoiceClose, check: checkWaitDeadlineClose},
		{name: "wait-deadline/other", label: WaitDeadlineLabel, choice: ChoiceOther, check: checkWaitDeadlineOther},
		{name: "gaps/release", label: GapsLabel, choice: ChoiceRelease, check: checkGapsRelease},
		{name: "gaps/correct", label: GapsLabel, choice: ChoiceCorrect, check: checkGapsCorrect},
		{name: "gaps/close", label: GapsLabel, choice: ChoiceClose, check: checkGapsClose},
		{name: "gaps/other", label: GapsLabel, choice: ChoiceOther, check: checkGapsOtherRefused},
		{name: "held/start", label: HeldLabel, choice: ChoiceStart, check: checkHeldStart},
		{name: "held/close", label: HeldLabel, choice: ChoiceClose, check: checkHeldClose},
		{name: "orchestrator/ask/edit", choice: "edit", check: checkOrchestratorAsk("edit")},
		{name: "orchestrator/ask/end", choice: "end", check: checkOrchestratorAsk("end")},
		{name: "orchestrator/ask/other", choice: ChoiceOther, check: checkOrchestratorAsk(ChoiceOther)},
	}
}

// TestChoiceCarriedOut answers each choice each question kind the engine builds offers, and checks that the answer does
// what the choice says in the store. The epics are invented and the clock is fixed. The completeness subtest fails when a
// park class that opens a park question, or an engine label, has no row.
func TestChoiceCarriedOut(t *testing.T) {
	t.Parallel()
	for _, row := range carriedOutRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			row.check(t)
		})
	}
	t.Run("completeness", func(t *testing.T) {
		t.Parallel()
		for _, gap := range uncoveredCarriedOut(carriedOutRows()) {
			t.Errorf("no row of TestChoiceCarriedOut covers %s", gap)
		}
		// The check must name a gap when a row is missing, or it proves nothing.
		without := withoutCarriedOut(carriedOutRows(), "park/retry/handed_over")
		if gaps := uncoveredCarriedOut(without); !slices.Contains(gaps, "park class handed_over") {
			t.Errorf("uncoveredCarriedOut without park/retry/handed_over = %v, want it to name park class handed_over",
				gaps)
		}
	})
}

// parkClassesDeclared are the park classes park.go declares, and the empty class of a park stored before 00050_park_class.sql.
func parkClassesDeclared() []ParkClass {
	return []ParkClass{
		ParkClassReleaseOwnerStop, ParkClassBranch, ParkClassRefMove, ParkClassOrchestrator, ParkClassHandedOver,
		ParkClassStall, ParkClassNode, ParkClassTask, ParkClassLoop, ParkClassNotBuilt, ParkClassReleaseStep, "",
	}
}

// opensParkQuestion reports whether a park of class opens a park question that this table answers: a question class or the
// empty class. release_owner_stop opens none, and neither does a planner class such as stall.
func opensParkQuestion(class ParkClass) bool {
	if class == ParkClassReleaseOwnerStop {
		return false
	}
	return class.OpensQuestion()
}

// engineLabels are the labels of the questions the engine asks by its own label.
func engineLabels() []string {
	return []string{ParkLabel, GapsLabel, WaitDeadlineLabel, HeldLabel}
}

// uncoveredCarriedOut returns what rows leave uncovered: each engine label no row carries, and each park class that opens
// a park question no row answers retry. Each is named as its covers text, and an empty result is full coverage.
func uncoveredCarriedOut(rows []carriedOutRow) []string {
	var gaps []string
	for _, label := range engineLabels() {
		if !slices.ContainsFunc(rows, func(row carriedOutRow) bool { return row.label == label }) {
			gaps = append(gaps, "engine label "+label)
		}
	}
	for _, class := range parkClassesDeclared() {
		if !opensParkQuestion(class) {
			continue
		}
		covered := slices.ContainsFunc(rows, func(row carriedOutRow) bool {
			return row.label == ParkLabel && row.class == class && row.choice == ChoiceRetry
		})
		if !covered {
			gaps = append(gaps, "park class "+string(class))
		}
	}
	return gaps
}

// withoutCarriedOut returns rows without the row named name.
func withoutCarriedOut(rows []carriedOutRow, name string) []carriedOutRow {
	return slices.DeleteFunc(slices.Clone(rows), func(row carriedOutRow) bool { return row.name == name })
}

// answerAs answers choice, with text, to question seq of epic, as decision id, at at, made by the owner.
func answerAs(t *testing.T, s *Store, epic, id, text string, question int64, choice string, at time.Time) {
	t.Helper()
	if _, err := s.AnswerQuestion(
		context.Background(), epic, id, text, question, choice, Maker{By: MakerOwner}, at,
	); err != nil {
		t.Fatalf("AnswerQuestion %s of Q%d on epic %s: %v", choice, question, epic, err)
	}
}

// requireAnswered fails unless question seq of epic is answered with choice.
func requireAnswered(t *testing.T, s *Store, epic string, seq int64, choice string) {
	t.Helper()
	row, err := s.Epic(context.Background(), epic)
	if err != nil {
		t.Fatalf("Epic %s: %v", epic, err)
	}
	i := slices.IndexFunc(row.Questions, func(question EpicQuestion) bool { return question.Seq == seq })
	if i < 0 {
		t.Fatalf("epic %s holds no question %d", epic, seq)
	}
	if got := row.Questions[i]; got.State != QuestionAnswered || got.Choice != choice {
		t.Errorf("Q%d of epic %s = state %q choice %q, want answered with %q", seq, epic, got.State, got.Choice, choice)
	}
}

// requireEpicInPhase fails unless claimEpic is in phase.
func requireEpicInPhase(t *testing.T, s *Store, phase string) {
	t.Helper()
	row, err := s.Epic(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", claimEpic, err)
	}
	if row.Phase != phase {
		t.Errorf("phase of epic %s = %q, want %q", claimEpic, row.Phase, phase)
	}
}

// pendingCausesOf returns the causes of the pending triggers of epic, in trigger order.
func pendingCausesOf(t *testing.T, s *Store, epic string) []string {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), epic)
	if err != nil {
		t.Fatalf("EpicHistory of epic %s: %v", epic, err)
	}
	var causes []string
	for _, trigger := range history.Triggers {
		if trigger.State == triggerPending {
			causes = append(causes, trigger.Cause)
		}
	}
	return causes
}

// requirePendingCause fails unless epic holds a pending trigger with cause.
func requirePendingCause(t *testing.T, s *Store, epic, cause string) {
	t.Helper()
	if causes := pendingCausesOf(t, s, epic); !slices.Contains(causes, cause) {
		t.Errorf("pending triggers of epic %s = %v, want one with cause %q", epic, causes, cause)
	}
}

// requireNoPendingCause fails if epic holds a pending trigger with cause.
func requireNoPendingCause(t *testing.T, s *Store, epic, cause string) {
	t.Helper()
	if causes := pendingCausesOf(t, s, epic); slices.Contains(causes, cause) {
		t.Errorf("pending triggers of epic %s = %v, want none with cause %q", epic, causes, cause)
	}
}

// requireTriggerPending fails unless claimEpic holds the trigger with id, and it is pending.
func requireTriggerPending(t *testing.T, s *Store, id string) {
	t.Helper()
	states := storedStrings(t, s, `SELECT state FROM epic_triggers WHERE epic = ? AND id = ?`, claimEpic, id)
	if !slices.Equal(states, []string{triggerPending}) {
		t.Errorf("trigger %s states = %v, want one pending trigger", id, states)
	}
}

// The answer of a planner question holds the trigger of the answer's decision, which a planner turn then claims.
const (
	carriedPlannerDecision = "D3"
	carriedPlannerCause    = "answer D3 to Q1"
)

// checkPlannerAnswer answers choice, with text, to the planner question Q1 of claimEpic. The answer adds the trigger of the
// answer, and a planner turn claims it.
func checkPlannerAnswer(t *testing.T, choice, text string) {
	t.Helper()
	s := openEpicStore(t)
	questionedEpic(t, s, shapedQuestion("keep-old-tasks", "Keep the old tasks?"))
	at := answeredAt()
	answerAs(t, s, claimEpic, carriedPlannerDecision, text, 1, choice, at)
	requireAnswered(t, s, claimEpic, 1, choice)
	requirePendingCause(t, s, claimEpic, carriedPlannerCause)
	if _, err := s.ClaimTurn(context.Background(), claimEpic, at.Add(time.Minute)); err != nil {
		t.Fatalf("ClaimTurn after the answer: %v", err)
	}
	requireNoPendingCause(t, s, claimEpic, carriedPlannerCause)
}

func checkPlannerDeclared(t *testing.T) {
	t.Helper()
	checkPlannerAnswer(t, "first", "Keep them")
}

func checkPlannerOther(t *testing.T) {
	t.Helper()
	checkPlannerAnswer(t, ChoiceOther, "Keep them")
}

// checkPlannerWaits answers a choice that declares a wait. The answer stores the wait and adds no trigger, since the
// wait's first check wakes the planner.
func checkPlannerWaits(t *testing.T) {
	t.Helper()
	s := openEpicStore(t)
	askChoiceEpic(t, s, claimEpic, holdingQuestion("hold-epic", holdWaits))
	at := answeredAt()
	answerAs(t, s, claimEpic, carriedPlannerDecision, "Hold it", 1, "hold", at)
	wait := choiceWaitOf(t, s, claimEpic)
	if !wait.Start.Equal(at) || wait.State != "standing" || wait.Check != 10*time.Minute || wait.Max != 2*time.Hour {
		t.Errorf("standing wait = start %v state %q check %v max %v, want start %v standing, check 10m max 2h",
			wait.Start, wait.State, wait.Check, wait.Max, at)
	}
	requireNoPendingCause(t, s, claimEpic, carriedPlannerCause)
}

// releaseCarriedSteps are the release steps of the release rows: a step that has an undo, then one that has none.
func releaseCarriedSteps() []EpicReleaseStep {
	return []EpicReleaseStep{
		{Step: "push tag", Target: "origin", Undo: "delete tag"},
		{Step: "publish", Target: "registry", Undo: "none"},
	}
}

// carriedJudgeReason is the reason the judge of the release rows stops the release with: a verdict that the release is
// short.
const carriedJudgeReason = "the release judge found the release short of its postconditions"

// releaseQuestion is the planner question of the release rows: resume declares the release, and stop declares none.
func releaseQuestion() EpicQuestionInput {
	return EpicQuestionInput{
		Label: "resume-release", Text: "The judge found the release short; resume it?",
		Choices: []EpicChoice{
			{ID: "resume", Does: "resume the stopped release", Releases: true},
			{ID: "stop", Does: "leave the release stopped"},
		},
		Recommended: "resume", Why: "the judge's gap is in the release notes only", Confidence: "medium",
	}
}

// judgeStoppedWithQuestion stores claimEpic in phase clean, asks question in its planner turn 1, then stops its release at
// a judge verdict. The release stays stopped with its judge's verdict, and question is open on it.
func judgeStoppedWithQuestion(t *testing.T, s *Store, question EpicQuestionInput) {
	t.Helper()
	ctx := context.Background()
	row := fullEpic(claimEpic)
	row.Phase = PhaseClean
	row.ReleaseSteps = releaseCarriedSteps()
	createEpic(t, s, row)
	if _, err := s.ClaimTurn(ctx, claimEpic, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := plannedTurn()
	plan.Questions = []EpicQuestionInput{question}
	if err := s.CompleteTurn(ctx, claimEpic, 1, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	stopReleaseOf(t, s, claimEpic, carriedJudgeReason,
		ReleaseRun{
			Part: ReleasePartStep, Position: 1, Attempt: 1, Step: "push tag", Evidence: "run-push-tag", Passed: true,
			At: closeAt(),
		},
		ReleaseRun{
			Part: ReleasePartStep, Position: 2, Attempt: 1, Step: "publish", Evidence: "run-publish", Passed: true,
			At: closeAt(),
		},
		ReleaseRun{
			Part: ReleasePartJudge, Position: 1, Attempt: 1, End: judgeEndDone, Reason: carriedJudgeReason,
			At: closeAt(),
		},
	)
}

// checkPlannerReleaseResumes answers a choice that declares a release on a stopped epic. The answer resumes the release at
// its judge, where a release resumes once every step passed, in the same write, and the answer's maker made the release
// action.
func checkPlannerReleaseResumes(t *testing.T) {
	t.Helper()
	s := openEpicStore(t)
	judgeStoppedWithQuestion(t, s, releaseQuestion())
	answerAs(t, s, claimEpic, carriedPlannerDecision, "", 1, "resume", answeredAt())

	requireAnswered(t, s, claimEpic, 1, "resume")
	requireEpicInPhase(t, s, PhaseReleasing)
	if run := runAtPath(t, s, "release"); run.State != NodeRunning || run.Attempt != 2 {
		t.Errorf("release run after the answer = state %q attempt %d, want running at attempt 2",
			run.State, run.Attempt)
	}
	if tells := moveTellsOf(context.Background(), t, s); !slices.Contains(tells, "release resumed at the judge") {
		t.Errorf("tells after the answer = %q, want one saying the release resumed at the judge", tells)
	}
	actions := storedStrings(t, s,
		`SELECT kind || ' ' || maker FROM epic_actions WHERE epic = ? ORDER BY seq`, claimEpic)
	if want := ActionRelease + " " + MakerOwner; len(actions) == 0 || actions[len(actions)-1] != want {
		t.Errorf("actions after the answer = %q, want the last to be %q", actions, want)
	}
}

// checkPlannerReleaseRefused answers a choice that declares a release after the owner released the epic, so the epic is no
// longer stopped. The answer is refused and writes nothing.
func checkPlannerReleaseRefused(t *testing.T) {
	t.Helper()
	s := openEpicStore(t)
	judgeStoppedWithQuestion(t, s, releaseQuestion())
	if err := s.ReleaseEpic(context.Background(), claimEpic, Maker{By: MakerOwner}, answeredAt()); err != nil {
		t.Fatalf("ReleaseEpic: %v", err)
	}
	before := answerRowsOf(t, s)

	_, err := s.AnswerQuestion(
		context.Background(), claimEpic, carriedPlannerDecision, "", 1, "resume", Maker{By: MakerOwner}, answeredAt(),
	)
	var refusal RefusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("AnswerQuestion resume of a released epic err = %v, want a RefusalError", err)
	}
	if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("refused AnswerQuestion changed the store:\n got %v\nwant %v", got, before)
	}
}

// requireParkEnded fails unless claimEpic is not parked and its park question, Q1, is answered with choice.
func requireParkEnded(t *testing.T, s *Store, choice string) {
	t.Helper()
	if epic := closeRow(t, s, claimEpic); epic.Parked != "" {
		t.Errorf("parked after the %s answer = %q, want none", choice, epic.Parked)
	}
	requireAnswered(t, s, claimEpic, 1, choice)
}

// requireNoStallRetry fails if claimEpic holds a stall-retry trigger, which only a retry of a stall park adds.
func requireNoStallRetry(t *testing.T, s *Store) {
	t.Helper()
	ids := storedStrings(t, s,
		`SELECT id FROM epic_triggers WHERE epic = ? AND id LIKE 'stall-retry:%'`, claimEpic)
	if len(ids) != 0 {
		t.Errorf("triggers %v, want no stall retry for a park that is not a stall", ids)
	}
}

// checkParkRetryBranch answers retry to the park question of a branch park whose node run names its run. The retry ends
// the park and reruns that run at its next attempt.
func checkParkRetryBranch(t *testing.T) {
	t.Helper()
	s := openEpicStore(t)
	branchRunParked(t, s)
	answerAs(t, s, claimEpic, carriedPlannerDecision, "", 1, ChoiceRetry, answeredAt())

	if run := runAtPath(t, s, parkRetryRunPath); run.State != NodeRunning || run.Attempt != 2 {
		t.Errorf("run after the retry = state %q attempt %d, want running at attempt 2", run.State, run.Attempt)
	}
	requireParkEnded(t, s, ChoiceRetry)
	requirePendingCause(t, s, claimEpic, carriedPlannerCause)
	requireNoStallRetry(t, s)
}

// checkParkRetryPlain answers retry to the park question of a park of class with reason, which names no run. The retry ends
// the park and adds the answer's trigger, and no stall retry.
func checkParkRetryPlain(t *testing.T, class ParkClass, reason string) {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	if err := s.ParkEpic(context.Background(), claimEpic, class, reason, claimedAt()); err != nil {
		t.Fatalf("ParkEpic as %s: %v", class, err)
	}
	answerAs(t, s, claimEpic, carriedPlannerDecision, "", 1, ChoiceRetry, answeredAt())

	requireParkEnded(t, s, ChoiceRetry)
	requirePendingCause(t, s, claimEpic, carriedPlannerCause)
	requireNoStallRetry(t, s)
}

// checkParkRetryUnclassed answers retry to the park question of a park stored with the empty class, which a park question
// answers as it answers any question class. The retry ends the park and adds the answer's trigger.
func checkParkRetryUnclassed(t *testing.T) {
	t.Helper()
	checkParkRetryPlain(t, "", "the park predates its class")
}

func checkParkRetryRefMove(t *testing.T) {
	t.Helper()
	checkParkRetryPlain(t, ParkClassRefMove, "the ref guard parked the epic's ref as unexplained")
}

func checkParkRetryOrchestrator(t *testing.T) {
	t.Helper()
	checkParkRetryPlain(t, ParkClassOrchestrator, "the orchestrator's role does not resolve")
}

// checkParkRetryHandedOver answers retry to the park question of a planner park the planner handed to the owner. The
// question names the node run the park parked, and its retry reruns that run at its next attempt.
func checkParkRetryHandedOver(t *testing.T) {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	answerPark(t, s, handOverAction("the verdict cannot come"))
	answerAs(t, s, claimEpic, carriedPlannerDecision, "", 1, ChoiceRetry, answeredAt())

	if run := runAtPath(t, s, parkedCheck); run.State != NodeRunning || run.Attempt != 2 {
		t.Errorf("run after the retry = state %q attempt %d, want running at attempt 2", run.State, run.Attempt)
	}
	requireParkEnded(t, s, ChoiceRetry)
	requireNoStallRetry(t, s)
}

// checkParkStall parks the epic as a stall. A stall park is the planner's to settle: it opens no park question and adds
// no tell, and adds the pending trigger park:1 whose cause is its reason, which wakes the planner.
func checkParkStall(t *testing.T) {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	const reason = "idle with no plan run to wake"
	if err := s.ParkStall(context.Background(), claimEpic, reason, StallMark{Tasks: 1}, claimedAt()); err != nil {
		t.Fatalf("ParkStall: %v", err)
	}
	if epic := closeRow(t, s, claimEpic); epic.Parked != reason || epic.ParkClass != ParkClassStall {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassStall, reason)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: a stall park is the planner's to settle", got)
	}
	ids := storedStrings(t, s,
		`SELECT id FROM epic_triggers WHERE epic = ? AND state = ? AND cause = ?`, claimEpic, triggerPending, reason)
	if len(ids) != 1 || !strings.HasPrefix(ids[0], "park:") {
		t.Errorf("pending triggers with the stall's reason = %v, want one park:<n> trigger", ids)
	}
}

// checkParkOther answers other to the park question of a branch park, which offers other because the epic runs a plan. The
// answer ends the park and adds the answer's trigger, so the planner hears the owner's words.
func checkParkOther(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	plan := []NodeRun{{Path: "plan", ID: "id-plan", Node: "plan", Kind: "plan", Attempt: 1}}
	if err := s.StartNodes(ctx, claimEpic, plan, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := s.ParkEpic(ctx, claimEpic, ParkClassBranch, "the epic's branch moved", claimedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	if !questionOffersOther(t, s, 1) {
		t.Fatalf("park question 1 offers no other, want it to: the epic runs a plan")
	}
	answerAs(t, s, claimEpic, carriedPlannerDecision, "Keep the branch", 1, ChoiceOther, answeredAt())

	requireParkEnded(t, s, ChoiceOther)
	requirePendingCause(t, s, claimEpic, carriedPlannerCause)
}

// questionOffersOther reports whether question seq of claimEpic offers other.
func questionOffersOther(t *testing.T, s *Store, seq int64) bool {
	t.Helper()
	row, err := s.Epic(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", claimEpic, err)
	}
	i := slices.IndexFunc(row.Questions, func(question EpicQuestion) bool { return question.Seq == seq })
	if i < 0 {
		t.Fatalf("epic %s holds no question %d", claimEpic, seq)
	}
	return row.Questions[i].OffersOther
}

// deadlineQuestionOpen returns a store whose claimEpic holds a wait that reached its deadline, with the wait-deadline
// question at seq 2 and the epic running a plan, so the question offers other.
func deadlineQuestionOpen(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	askChoiceEpic(t, s, claimEpic, holdingQuestion("hold-epic", holdWaits))
	plan := []NodeRun{{Path: "plan", ID: "id-plan", Node: "plan", Kind: "plan", Attempt: 1}}
	if err := s.StartNodes(ctx, claimEpic, plan, nil, answeredAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	answerAs(t, s, claimEpic, carriedPlannerDecision, "Hold it", 1, "hold", answeredAt())
	if err := s.ReachWaitDeadline(ctx, claimEpic, 1, choiceWaitOf(t, s, claimEpic).Deadline); err != nil {
		t.Fatalf("ReachWaitDeadline: %v", err)
	}
	row, err := s.Epic(ctx, claimEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if len(row.Questions) != 2 || row.Questions[1].Label != WaitDeadlineLabel || !row.Questions[1].OffersOther {
		t.Fatalf("questions after the deadline = %+v, want a wait-deadline question that offers other", row.Questions)
	}
	return s
}

// checkWaitDeadlineWait answers wait to the wait-deadline question: the wait keeps standing for another period of its max
// from the answer's time, with its deadline question cleared.
func checkWaitDeadlineWait(t *testing.T) {
	t.Helper()
	s := deadlineQuestionOpen(t)
	at := answeredAt().Add(3 * time.Hour)
	answerAs(t, s, claimEpic, "D4", "", 2, ChoiceWait, at)

	requireAnswered(t, s, claimEpic, 2, ChoiceWait)
	wait := choiceWaitOf(t, s, claimEpic)
	if !wait.Start.Equal(at) || !wait.Deadline.Equal(at.Add(2*time.Hour)) || wait.DeadlineQuestion != 0 {
		t.Errorf("wait after wait = start %v deadline %v deadline question %d, want start %v, deadline %v, none",
			wait.Start, wait.Deadline, wait.DeadlineQuestion, at, at.Add(2*time.Hour))
	}
}

// checkWaitDeadlineRetry answers retry to the wait-deadline question of an epic that is neither stopped nor parked. The
// wait ends, and the answer adds the trigger wait-retry:1, which wakes the planner to look at the epic and its wait again.
func checkWaitDeadlineRetry(t *testing.T) {
	t.Helper()
	s := deadlineQuestionOpen(t)
	answerAs(t, s, claimEpic, "D4", "", 2, ChoiceRetry, answeredAt().Add(3*time.Hour))

	requireAnswered(t, s, claimEpic, 2, ChoiceRetry)
	if _, found, err := s.StandingWait(context.Background(), claimEpic); err != nil || found {
		t.Errorf("standing wait after retry = found %t, err %v, want none", found, err)
	}
	requireTriggerPending(t, s, "wait-retry:1")
}

// checkWaitDeadlineClose answers close to the wait-deadline question, which closes the epic abandoned.
func checkWaitDeadlineClose(t *testing.T) {
	t.Helper()
	s := deadlineQuestionOpen(t)
	answerAs(t, s, claimEpic, "D4", "", 2, ChoiceClose, answeredAt().Add(3*time.Hour))

	requireAnswered(t, s, claimEpic, 2, ChoiceClose)
	requireEpicInPhase(t, s, PhaseClosedAbandoned)
}

// checkWaitDeadlineOther answers other to the wait-deadline question: the wait ends and the answer's trigger wakes the
// planner with the owner's words.
func checkWaitDeadlineOther(t *testing.T) {
	t.Helper()
	s := deadlineQuestionOpen(t)
	answerAs(t, s, claimEpic, "D4", "Keep waiting", 2, ChoiceOther, answeredAt().Add(3*time.Hour))

	requireAnswered(t, s, claimEpic, 2, ChoiceOther)
	if _, found, err := s.StandingWait(context.Background(), claimEpic); err != nil || found {
		t.Errorf("standing wait after other = found %t, err %v, want none", found, err)
	}
	requirePendingCause(t, s, claimEpic, "answer D4 to Q2")
}

// gapsEpicOpen returns a store whose claimEpic ended with gaps, with its gaps question open at seq 1.
func gapsEpicOpen(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	endClaimEpicWithGaps(t, s)
	return s
}

// checkGapsRelease answers release to the gaps question: the epic is released with its gaps and goes to clean.
func checkGapsRelease(t *testing.T) {
	t.Helper()
	s := gapsEpicOpen(t)
	answerAs(t, s, claimEpic, "owner-release", "", 1, ChoiceRelease, answeredAt())

	requireAnswered(t, s, claimEpic, 1, ChoiceRelease)
	requireEpicInPhase(t, s, PhaseClean)
}

// checkGapsCorrect answers correct with text. The epic returns to correcting, and the text is the correction the planner
// is given.
func checkGapsCorrect(t *testing.T) {
	t.Helper()
	s := gapsEpicOpen(t)
	answerAs(t, s, claimEpic, "owner-correct", "Fix the check first", 1, ChoiceCorrect, answeredAt())

	requireAnswered(t, s, claimEpic, 1, ChoiceCorrect)
	requireEpicInPhase(t, s, phaseCorrecting)
	requirePendingCause(t, s, claimEpic, gapsCausePrefix+"Fix the check first")
}

// checkGapsClose answers close to the gaps question, which closes the epic abandoned.
func checkGapsClose(t *testing.T) {
	t.Helper()
	s := gapsEpicOpen(t)
	answerAs(t, s, claimEpic, "owner-close", "", 1, ChoiceClose, answeredAt())

	requireAnswered(t, s, claimEpic, 1, ChoiceClose)
	requireEpicInPhase(t, s, PhaseClosedAbandoned)
}

// checkGapsOtherRefused answers other to the gaps question, which does not offer other. The answer is refused, and writes
// nothing.
func checkGapsOtherRefused(t *testing.T) {
	t.Helper()
	s := gapsEpicOpen(t)
	before := answerRowsOf(t, s)

	_, err := s.AnswerQuestion(
		context.Background(), claimEpic, "owner-words", "Something else", 1, ChoiceOther, Maker{By: MakerOwner},
		answeredAt(),
	)
	if !errors.Is(err, ErrNoChoice) {
		t.Fatalf("AnswerQuestion of other to a gaps question err = %v, want ErrNoChoice", err)
	}
	if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("refused AnswerQuestion of other changed the store:\n got %v\nwant %v", got, before)
	}
}

// heldEpicOpen returns a store whose claimEpic is held, with its held question open at seq 1.
func heldEpicOpen(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	createEpic(t, s, held)
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}
	return s
}

// checkHeldStart answers start to the held question. The epic stays held, and the answer is what the held pass reads to
// start the epic on its next pass.
func checkHeldStart(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	s := heldEpicOpen(t)
	answerAs(t, s, claimEpic, "owner-start", "", 1, ChoiceStart, answeredAt())

	requireAnswered(t, s, claimEpic, 1, ChoiceStart)
	requireEpicInPhase(t, s, PhaseHeld)
	held, err := s.HeldEpics(ctx)
	if err != nil {
		t.Fatalf("HeldEpics: %v", err)
	}
	i := slices.IndexFunc(held, func(epic HeldEpic) bool { return epic.ID == claimEpic })
	if i < 0 || held[i].Question.Choice != ChoiceStart {
		t.Errorf("held epics = %+v, want %s answered %q for the held pass", held, claimEpic, ChoiceStart)
	}
}

// checkHeldClose answers close to the held question, which closes the epic abandoned.
func checkHeldClose(t *testing.T) {
	t.Helper()
	s := heldEpicOpen(t)
	answerAs(t, s, claimEpic, "owner-close", "", 1, ChoiceClose, answeredAt())

	requireAnswered(t, s, claimEpic, 1, ChoiceClose)
	requireEpicInPhase(t, s, PhaseClosedAbandoned)
}

// checkOrchestratorAsk returns the check of an orchestrator's ask answered with choice, with text. The ask opened a question
// on task 1 of sendBackEpic, and the answer is stored and adds the answer's trigger, so the planner hears it.
func checkOrchestratorAsk(choice string) func(t *testing.T) {
	return func(t *testing.T) {
		t.Helper()
		s := sendBackStore(t)
		from := TaskBuild{Stage: "orchestrate", Base: sendBackBase, Attempt: 1, Step: "step-orchestrate"}
		if err := s.SetTaskBuild(context.Background(), sendBackEpic, 1, TaskBuild{}, from); err != nil {
			t.Fatalf("SetTaskBuild: %v", err)
		}
		asked := askTask1(t, s, sendBackEpic, from)
		answerAs(t, s, sendBackEpic, "owner-answer", "owner words", asked, choice, answeredAt())

		requireAnswered(t, s, sendBackEpic, asked, choice)
		requirePendingCause(t, s, sendBackEpic, fmt.Sprintf("answer owner-answer to Q%d", asked))
	}
}

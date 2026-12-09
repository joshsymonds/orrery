package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Synthetic values only. The epics and their park texts are invented, and the clock is fixed.
const (
	rehomedRefMoveEpic        = "orrery-1a2b3c4/epic-rehomed-ref-move"
	rehomedEscalatedEpic      = "orrery-1a2b3c4/epic-rehomed-escalated"
	rehomedHandedEpic         = "orrery-1a2b3c4/epic-rehomed-handed"
	rehomedOrchestratorEpic   = "orrery-1a2b3c4/epic-rehomed-orchestrator"
	rehomedBranchFirst        = "the branch moved"
	rehomedBranchReason       = "the branch is checked out elsewhere"
	rehomedRefMoveReason      = "the ref moved without an explanation"
	rehomedOrchestratorReason = "the orchestrator role does not resolve"
)

// rehomedAt is the second the rehome tests close and hand on parks at.
func rehomedAt() time.Time {
	return time.Unix(1700003000, 0)
}

// rehomedTables returns the tables a rehome writes to, which the tests compare before and after a run.
func rehomedTables() []string {
	return []string{"epics", "epic_decisions", "epic_questions", "epic_triggers", "epic_tells", "epic_parks"}
}

// rehomedRowsOf returns the rows of each table a rehome writes to, by table name.
func rehomedRowsOf(t *testing.T, s *Store) map[string][][]any {
	t.Helper()
	tables := rehomedTables()
	out := make(map[string][][]any, len(tables))
	for _, table := range tables {
		out[table] = rowsOf(t, s.db.DB, table)
	}
	return out
}

// openLegacyPark parks epic as class with reason and opens the park question a park of that class opened before the
// planner or the steerer answered it, in one write, so the epic holds an open park question of its class.
func openLegacyPark(t *testing.T, s *Store, epic string, class ParkClass, reason string) {
	t.Helper()
	ctx := context.Background()
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := setPark(ctx, queries, epic, reason, class); err != nil {
			return err
		}
		_, err := insertParkQuestion(ctx, queries, epic, parkQuestion(reason))
		return err
	})
	if err != nil {
		t.Fatalf("open the %s park question of epic %s: %v", class, epic, err)
	}
}

// rehomedQuestionOf returns question 1 of epic as the store holds it, whatever its state.
func rehomedQuestionOf(t *testing.T, s *Store, epic string) sqlcgen.EpicQuestion {
	t.Helper()
	question, err := s.fixtureQueries().GetEpicQuestion(context.Background(), sqlcgen.GetEpicQuestionParams{
		Epic: epic, Seq: 1,
	})
	if err != nil {
		t.Fatalf("GetEpicQuestion of epic %s: %v", epic, err)
	}
	return question
}

// parkRowsOf returns the park rows of epic as seq, class, chain, reason and state, in seq order.
func parkRowsOf(t *testing.T, s *Store, epic string) [][]any {
	t.Helper()
	parks, err := s.fixtureQueries().ListEpicParksBefore(context.Background(), sqlcgen.ListEpicParksBeforeParams{
		Epic: epic, Seq: 1 << 30,
	})
	if err != nil {
		t.Fatalf("ListEpicParksBefore of epic %s: %v", epic, err)
	}
	rows := make([][]any, 0, len(parks))
	for i := len(parks) - 1; i >= 0; i-- {
		park := parks[i]
		rows = append(rows, []any{park.Seq, park.Class, park.Chain, park.Reason, park.State})
	}
	return rows
}

// parkTriggersOf returns the triggers of epic as the store holds them, in id order.
func parkTriggersOf(t *testing.T, s *Store, epic string) []sqlcgen.EpicTrigger {
	t.Helper()
	triggers, err := s.fixtureQueries().ListEpicTriggers(context.Background(), epic)
	if err != nil {
		t.Fatalf("ListEpicTriggers of epic %s: %v", epic, err)
	}
	return triggers
}

// overtakenDecisionTextsOf returns the texts of the decisions of epic whose id names an overtaken question.
func overtakenDecisionTextsOf(t *testing.T, s *Store, epic string) []string {
	t.Helper()
	row, err := s.Epic(context.Background(), epic)
	if err != nil {
		t.Fatalf("Epic %s: %v", epic, err)
	}
	var texts []string
	for _, decision := range row.Decisions {
		if decision.ID == "overtaken:Q1" {
			texts = append(texts, decision.Text)
		}
	}
	return texts
}

// TestParkQuestionsRehomedClosesBranchAndRefMoveWithThePlannersPark checks that a branch park and a ref_move park each
// keep the question they opened closed as overtaken, with the why that says the planner answers a park of its class,
// and each park then belongs to the planner: a planner park row joining its chain, and a pending trigger with the park
// reason as its cause. A park that joins a chain it was already on gets the chain's id. A second run changes nothing.
func TestParkQuestionsRehomedClosesBranchAndRefMoveWithThePlannersPark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	createEpic(t, s, fullEpic(rehomedRefMoveEpic))
	at := rehomedAt()
	// claimEpic was parked branch once already, as a planner park, so its legacy question's park joins that chain.
	if err := s.ParkEpic(ctx, claimEpic, ParkClassBranch, rehomedBranchFirst, at); err != nil {
		t.Fatalf("ParkEpic branch: %v", err)
	}
	openLegacyPark(t, s, claimEpic, ParkClassBranch, rehomedBranchReason)
	openLegacyPark(t, s, rehomedRefMoveEpic, ParkClassRefMove, rehomedRefMoveReason)

	closed, err := s.RehomeParkQuestions(ctx, at)
	if err != nil {
		t.Fatalf("RehomeParkQuestions: %v", err)
	}
	if closed != 2 {
		t.Fatalf("RehomeParkQuestions closed %d questions, want 2", closed)
	}

	const why = "the planner now answers a park of that class"
	wantTell := "Q1 park is overtaken and takes no answer: " + why + "."
	if got := rehomedQuestionOf(t, s, claimEpic); got.State != QuestionOvertaken || got.Choice != "" {
		t.Errorf("Q1 of %s = state %q choice %q, want overtaken with no choice", claimEpic, got.State, got.Choice)
	}
	if got := rehomedQuestionOf(t, s, rehomedRefMoveEpic); got.State != QuestionOvertaken {
		t.Errorf("Q1 of %s = state %q, want overtaken", rehomedRefMoveEpic, got.State)
	}
	wantDecision := []string{"Q1 park closed as overtaken: " + why + "."}
	if got := overtakenDecisionTextsOf(t, s, claimEpic); !reflect.DeepEqual(got, wantDecision) {
		t.Errorf("overtaken decisions of %s = %q, want %q", claimEpic, got, wantDecision)
	}
	if got := overtakenDecisionTextsOf(t, s, rehomedRefMoveEpic); !reflect.DeepEqual(got, wantDecision) {
		t.Errorf("overtaken decisions of %s = %q, want %q", rehomedRefMoveEpic, got, wantDecision)
	}
	wantTells := [][]any{{wantTell, int64(1), int64(0)}}
	if got := tellMarksOf(t, s, claimEpic); !reflect.DeepEqual(got, wantTells) {
		t.Errorf("tells of %s = %v, want %v", claimEpic, got, wantTells)
	}
	if got := tellMarksOf(t, s, rehomedRefMoveEpic); !reflect.DeepEqual(got, wantTells) {
		t.Errorf("tells of %s = %v, want %v", rehomedRefMoveEpic, got, wantTells)
	}

	wantParks := [][]any{
		{int64(1), string(ParkClassBranch), int64(1), rehomedBranchFirst, parkStatePlanner},
		{int64(2), string(ParkClassBranch), int64(1), rehomedBranchReason, parkStatePlanner},
	}
	if got := parkRowsOf(t, s, claimEpic); !reflect.DeepEqual(got, wantParks) {
		t.Errorf("park rows of %s = %v, want %v", claimEpic, got, wantParks)
	}
	wantRefParks := [][]any{{int64(1), string(ParkClassRefMove), int64(1), rehomedRefMoveReason, parkStatePlanner}}
	if got := parkRowsOf(t, s, rehomedRefMoveEpic); !reflect.DeepEqual(got, wantRefParks) {
		t.Errorf("park rows of %s = %v, want %v", rehomedRefMoveEpic, got, wantRefParks)
	}

	wantTrigger := func(epic, cause, id string) sqlcgen.EpicTrigger {
		return sqlcgen.EpicTrigger{
			Epic: epic, ID: id, Cause: cause, State: triggerPending, Turn: 0, Created: at.Unix(),
		}
	}
	claimTriggers := parkTriggersOf(t, s, claimEpic)
	if len(claimTriggers) != 3 {
		t.Fatalf("triggers of %s = %d, want the created one and the two parks: %+v",
			claimEpic, len(claimTriggers), claimTriggers)
	}
	wantClaimPark := wantTrigger(claimEpic, rehomedBranchReason, parkTriggerPrefix+"3")
	if got := claimTriggers[2]; got != wantClaimPark {
		t.Errorf("newest trigger of %s = %+v, want %+v", claimEpic, got, wantClaimPark)
	}
	refTriggers := parkTriggersOf(t, s, rehomedRefMoveEpic)
	if len(refTriggers) != 2 {
		t.Fatalf("triggers of %s = %d, want 2", rehomedRefMoveEpic, len(refTriggers))
	}
	wantRefPark := wantTrigger(rehomedRefMoveEpic, rehomedRefMoveReason, parkTriggerPrefix+"2")
	if got := refTriggers[1]; got != wantRefPark {
		t.Errorf("newest trigger of %s = %+v, want %+v", rehomedRefMoveEpic, got, wantRefPark)
	}

	before := rehomedRowsOf(t, s)
	again, err := s.RehomeParkQuestions(ctx, at.Add(time.Minute))
	if err != nil {
		t.Fatalf("second RehomeParkQuestions: %v", err)
	}
	if again != 0 {
		t.Errorf("second RehomeParkQuestions closed %d questions, want 0", again)
	}
	if got := rehomedRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("a second RehomeParkQuestions changed the store:\n got %v\nwant %v", got, before)
	}
}

// TestParkQuestionsRehomedOrchestratorTellsTheSteerer checks that an orchestrator park's open question is closed as
// overtaken with the why that says the steerer is now told of such a park, and that the park gains the one steerer tell
// an orchestrator park adds, the park reason with its retry line. The park gains no planner park row and no trigger, so
// no planner turn is woken for it.
func TestParkQuestionsRehomedOrchestratorTellsTheSteerer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(rehomedOrchestratorEpic))
	openLegacyPark(t, s, rehomedOrchestratorEpic, ParkClassOrchestrator, rehomedOrchestratorReason)
	triggersBefore := parkTriggersOf(t, s, rehomedOrchestratorEpic)
	at := rehomedAt()

	closed, err := s.RehomeParkQuestions(ctx, at)
	if err != nil {
		t.Fatalf("RehomeParkQuestions: %v", err)
	}
	if closed != 1 {
		t.Fatalf("RehomeParkQuestions closed %d questions, want 1", closed)
	}

	const why = "the steerer is now told of such a park"
	if got := rehomedQuestionOf(t, s, rehomedOrchestratorEpic); got.State != QuestionOvertaken {
		t.Errorf("Q1 = state %q, want overtaken", got.State)
	}
	wantDecision := []string{"Q1 park closed as overtaken: " + why + "."}
	if got := overtakenDecisionTextsOf(t, s, rehomedOrchestratorEpic); !reflect.DeepEqual(got, wantDecision) {
		t.Errorf("overtaken decisions = %q, want %q", got, wantDecision)
	}
	wantTells := [][]any{
		{"Q1 park is overtaken and takes no answer: " + why + ".", int64(1), int64(0)},
		{orchestratorTell(rehomedOrchestratorEpic, rehomedOrchestratorReason), int64(0), int64(0)},
	}
	if got := tellMarksOf(t, s, rehomedOrchestratorEpic); !reflect.DeepEqual(got, wantTells) {
		t.Errorf("tells = %v, want %v", got, wantTells)
	}
	tells, err := s.fixtureQueries().ListEpicTells(ctx, rehomedOrchestratorEpic)
	if err != nil {
		t.Fatalf("ListEpicTells: %v", err)
	}
	if len(tells) != 2 {
		t.Fatalf("tells = %d, want the overtaken one and the steerer's", len(tells))
	}
	if got := tells[1].Audience; got != string(TellSteerer) {
		t.Errorf("audience of the park's tell = %q, want %q: the steerer is told of an orchestrator park", got,
			TellSteerer)
	}
	if got := parkRowsOf(t, s, rehomedOrchestratorEpic); len(got) != 0 {
		t.Errorf("park rows = %v, want none: an orchestrator park adds no planner park", got)
	}
	if got := parkTriggersOf(t, s, rehomedOrchestratorEpic); !reflect.DeepEqual(got, triggersBefore) {
		t.Errorf("triggers = %+v, want %+v: no trigger wakes the planner for an orchestrator park", got, triggersBefore)
	}
}

// TestParkQuestionsRehomedLeavesAnsweredEscalatedAndOtherClasses checks that the rehome leaves alone a park question
// that was answered, one the owner was asked (escalated), and a park of a class it does not hand on: a handed_over park
// keeps its question open and its park as it was. The rows of every table a rehome writes to are the same afterwards.
func TestParkQuestionsRehomedLeavesAnsweredEscalatedAndOtherClasses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	createEpic(t, s, fullEpic(rehomedEscalatedEpic))
	createEpic(t, s, fullEpic(rehomedHandedEpic))
	at := rehomedAt()
	openLegacyPark(t, s, claimEpic, ParkClassOrchestrator, rehomedOrchestratorReason)
	if err := s.fixtureQueries().SetEpicQuestionAnswered(ctx, sqlcgen.SetEpicQuestionAnsweredParams{
		Choice: ChoiceRetry, Epic: claimEpic, Seq: 1,
	}); err != nil {
		t.Fatalf("answer the park question of %s: %v", claimEpic, err)
	}
	openLegacyPark(t, s, rehomedEscalatedEpic, ParkClassOrchestrator, rehomedOrchestratorReason)
	if _, err := s.EscalateQuestion(
		ctx, rehomedEscalatedEpic, 1, "the owner decides the retry", Maker{By: MakerOwner}, at,
	); err != nil {
		t.Fatalf("EscalateQuestion of %s: %v", rehomedEscalatedEpic, err)
	}
	if err := s.ParkEpic(ctx, rehomedHandedEpic, ParkClassHandedOver, rehomedOrchestratorReason, at); err != nil {
		t.Fatalf("ParkEpic handed_over: %v", err)
	}
	before := rehomedRowsOf(t, s)

	closed, err := s.RehomeParkQuestions(ctx, at)
	if err != nil {
		t.Fatalf("RehomeParkQuestions: %v", err)
	}
	if closed != 0 {
		t.Errorf("RehomeParkQuestions closed %d questions, want 0", closed)
	}
	if got := rehomedRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("RehomeParkQuestions changed the store:\n got %v\nwant %v", got, before)
	}
	if got := rehomedQuestionOf(t, s, claimEpic); got.State != QuestionAnswered {
		t.Errorf("answered question of %s = state %q, want answered", claimEpic, got.State)
	}
	if got := rehomedQuestionOf(t, s, rehomedEscalatedEpic); got.State != QuestionOpen || got.Escalated == 0 {
		t.Errorf("escalated question of %s = state %q escalated %d, want open and escalated",
			rehomedEscalatedEpic, got.State, got.Escalated)
	}
	if got := rehomedQuestionOf(t, s, rehomedHandedEpic); got.State != QuestionOpen {
		t.Errorf("handed_over question of %s = state %q, want open", rehomedHandedEpic, got.State)
	}
}

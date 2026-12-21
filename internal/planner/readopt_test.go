package planner

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// claimRunnerTurn claims the runner epic's turn 1 and records step-1 as its step.
func claimRunnerTurn(t *testing.T, s *store.Store) store.EpicTurn {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.SetTurnStep(ctx, runnerEpicID, turn.Seq, "step-1"); err != nil {
		t.Fatalf("SetTurnStep: %v", err)
	}
	return turn
}

func TestReadoptCheckRestoresPlanCheckOfRunningTurnStep(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	claimRunnerTurn(t, s)

	check, err := ReadoptCheck(s, testResolver{})(context.Background(), store.StepRow{ID: "step-1"})
	if err != nil {
		t.Fatalf("ReadoptCheck: %v", err)
	}
	if check == nil {
		t.Fatal("ReadoptCheck of the running turn's step = nil, want the plan check")
	}
	without := strings.Replace(validPlan, runnerSelection, `""`, 1)
	if got := check(
		t.Context(),
		json.RawMessage(without),
	); len(got) != 1 ||
		!strings.Contains(got[0], "selects no verification") {
		t.Errorf("readopted step accepted work without verification or refused it for the wrong reason: %q", got)
	}
	want := []string{`tasks[0] "Build it" requirements[0]: not a Requirement of the epic`}
	if got := check(t.Context(), json.RawMessage(unknownRequirementPlan)); !reflect.DeepEqual(got, want) {
		t.Errorf("check of a plan naming R9 = %q, want %q", got, want)
	}
	if got := check(t.Context(), json.RawMessage(validPlan)); got != nil {
		t.Errorf("check of a valid plan = %q, want none", got)
	}
}

func TestReadoptCheckRefusesUnknownGate(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	claimRunnerTurn(t, s)

	check, err := ReadoptCheck(s, testResolver{})(context.Background(), store.StepRow{ID: "step-1"})
	if err != nil {
		t.Fatalf("ReadoptCheck: %v", err)
	}
	if check == nil {
		t.Fatal("ReadoptCheck of the running turn's step = nil, want the plan check")
	}
	want := []string{`tasks[0] "Build it" gate: resolve gate: unknown gate: "missing"`}
	if got := check(t.Context(), json.RawMessage(unknownGatePlan)); !reflect.DeepEqual(got, want) {
		t.Errorf("check of a plan naming gate missing = %q, want %q", got, want)
	}
}

func TestReadoptCheckIsNilForRowOfNoRunningTurn(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	claimRunnerTurn(t, s)

	check, err := ReadoptCheck(s, testResolver{})(context.Background(), store.StepRow{ID: "step-2"})
	if err != nil {
		t.Fatalf("ReadoptCheck of a row of no running turn: %v", err)
	}
	if check != nil {
		t.Errorf("ReadoptCheck of a row of no running turn is not nil")
	}
}

func TestReadoptCheckIsNilForStepOfFailedTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimRunnerTurn(t, s)
	if err := s.FailTurn(ctx, runnerEpicID, turn.Seq, "step failed", claimedAt()); err != nil {
		t.Fatalf("FailTurn: %v", err)
	}

	check, err := ReadoptCheck(s, testResolver{})(ctx, store.StepRow{ID: "step-1"})
	if err != nil {
		t.Fatalf("ReadoptCheck of a failed turn's step: %v", err)
	}
	if check != nil {
		t.Errorf("ReadoptCheck of a failed turn's step is not nil")
	}
}

// readoptFailStore is a Store whose running turns and epic read fail with the errors set.
type readoptFailStore struct {
	Store
	turns    []store.EpicTurn
	turnsErr error
	epicErr  error
}

func (f readoptFailStore) RunningTurns(context.Context) ([]store.EpicTurn, error) {
	return f.turns, f.turnsErr
}

func (f readoptFailStore) Epic(context.Context, string) (store.ChangeRow, error) {
	return store.ChangeRow{}, f.epicErr
}

func TestReadoptCheckReturnsStoreErrors(t *testing.T) {
	t.Parallel()
	errTurns := errors.New("list running turns failed")
	errEpic := errors.New("read epic failed")
	running := []store.EpicTurn{{Epic: runnerEpicID, Seq: 1, Step: "step-1"}}
	cases := []struct {
		name  string
		store readoptFailStore
		want  error
	}{
		{name: "running turns", store: readoptFailStore{turnsErr: errTurns}, want: errTurns},
		{name: "epic", store: readoptFailStore{turns: running, epicErr: errEpic}, want: errEpic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check, err := ReadoptCheck(tc.store, testResolver{})(context.Background(), store.StepRow{ID: "step-1"})
			if !errors.Is(err, tc.want) {
				t.Errorf("ReadoptCheck error = %v, want %v", err, tc.want)
			}
			if check != nil {
				t.Errorf("ReadoptCheck with a store error returned a check, want nil")
			}
		})
	}
}

// A restart between starting the step and recording its ID must preserve the
// selection on the exact step that the recovered turn points integration to.
func TestReadoptAndRecoverKeepTheCheckedSelection(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	epic := selectionEpic()
	epic.ID, epic.Repository, epic.Phase = runnerEpicID, runnerRepo, "accepted"
	epic.Created, epic.Changed = claimedAt(), claimedAt()
	if err := s.CreateEpic(ctx, epic); err != nil {
		t.Fatal(err)
	}
	claimTurnKilledBeforeRecord(t, s, runnerTurnStepID, "", "")
	check, err := ReadoptCheck(s, testResolver{})(ctx, store.StepRow{ID: runnerTurnStepID, Schema: Schema})
	if err != nil || check == nil {
		t.Fatalf("readopt missing step check: %v", err)
	}
	if got := check(ctx, selectionReturn(t, true, `{"gates":[]}`)); len(got) != 1 ||
		!strings.Contains(got[0], "Done gate check is not named") {
		t.Fatalf("missing gate refusal = %q", got)
	}
	const selection = `{"gates":[{"gate":"check","run":true,"reason":"Go changed"}]}`
	result := selectionReturn(t, true, selection)
	if got := check(ctx, result); len(got) != 0 {
		t.Fatalf("corrected selection refused: %q", got)
	}
	if err = s.ApplyEngine(ctx, []store.EngineOp{
		store.StepReturn{ID: runnerTurnStepID, Result: string(result)},
		store.StepEnd{ID: runnerTurnStepID, End: "done"},
	}, claimedAt()); err != nil {
		t.Fatal(err)
	}
	restartedRunner(s, newFakeSteps()).Recover(ctx)
	row := epicOf(t, s)
	if len(row.Tasks) != 1 || len(row.Turns) != 1 || row.Turns[0].State != "succeeded" ||
		row.Turns[0].Step != runnerTurnStepID || row.Turns[0].Outline != "complete · T" {
		t.Fatalf("recovered tasks %+v, turns %+v", row.Tasks, row.Turns)
	}
	step, err := s.Step(ctx, row.Turns[0].Step)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(json.RawMessage(step.Result))
	if err != nil || got.Verification == nil || *got.Verification != selection {
		t.Fatalf("recovered step lost its selection: %s, %v", step.Result, err)
	}
}

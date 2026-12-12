package build

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// AddRunRuling records no ruling, and returns no id. It lets excStore satisfy Store for the exceptional-run tests,
// whose rulings write no run ruling; the ruling-record tests record theirs in a rulingRecords instead.
func (*excStore) AddRunRuling(context.Context, store.RunRuling) (int64, error) {
	return 0, nil
}

// rulingRecords is the Store of a ruling-record test: the exceptional-run store, which holds the epic and its
// decisions, with the run rulings the Runner writes recorded in order. addErr, when set, is what AddRunRuling returns
// instead.
type rulingRecords struct {
	*excStore
	rulings []store.RunRuling
	addErr  error
}

// AddRunRuling records ruling, or returns addErr and records nothing.
func (s *rulingRecords) AddRunRuling(_ context.Context, ruling store.RunRuling) (int64, error) {
	if s.addErr != nil {
		return 0, s.addErr
	}
	s.rulings = append(s.rulings, ruling)
	return int64(len(s.rulings)), nil
}

// errRunNotRunning is what the run control of a ruling-record test refuses every ruling on a run with.
var errRunNotRunning = errors.New("grant grant-7: run not running")

// refusingRuns is the run control of a ruling-record test whose broker refuses every ruling on a run.
type refusingRuns struct{}

// StopRun refuses the stop, as a run that is not running is refused.
func (refusingRuns) StopRun(grants.RunStop) error { return errRunNotRunning }

// LookAgain refuses the look, as a run that is not running is refused.
func (refusingRuns) LookAgain(string, time.Duration) error { return errRunNotRunning }

// Running reports that the grant does not run, as the broker refuses every ruling on it.
func (refusingRuns) Running(string) bool { return false }

// newRulingRecordFixture returns an exceptional-run fixture whose Runner writes its run rulings to the rulingRecords it
// returns.
func newRulingRecordFixture(t *testing.T) (*excFixture, *rulingRecords) {
	t.Helper()
	fx := newExcFixture(t)
	records := &rulingRecords{excStore: fx.store}
	fx.runner.store = records
	return fx, records
}

// rulingRecordRun returns the run of task 3 that the ruling-record tests rule on: excRun, woken by its failure point.
func rulingRecordRun() enginehost.ExceptionalRun {
	run := excRun(excAllChoices()...)
	run.Woken = []grants.WokenRun{{Grant: excGrant, For: grants.WakeForFailure}}
	return run
}

// rulingRecordOf returns the run ruling of rulingRecordRun that a task's ruling makes by choice with reason, made at
// excNow and woken by the failure point, with nextLook as its next look.
func rulingRecordOf(choice enginehost.ExceptionalChoice, reason string, nextLook time.Time) store.RunRuling {
	return store.RunRuling{
		Grant: excGrant, Epic: excEpicID, Task: "T3", At: excNow(), Who: "task ruling",
		Woke: "the failure point, 4m0s after its start", Choice: string(choice), Reason: reason, NextLook: nextLook,
	}
}

// TestRulingMemoryRecordTaskRulingStoredOnce checks that each choice a task's run is ruled by, once carried out, is
// stored once in run_rulings with its grant, epic, task, who, woke line, choice, reason and next look, and that the
// task's epic decision is still written. A let_run's next look is its delay after the ruling; the others have none.
func TestRulingMemoryRecordTaskRulingStoredOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		result   string
		choice   enginehost.ExceptionalChoice
		reason   string
		nextLook time.Time
	}{
		{
			name:     "let_run",
			result:   `{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
			choice:   enginehost.ExceptionalLetRun,
			reason:   "its output still moves on",
			nextLook: excNow().Add(5 * time.Minute),
		},
		{
			name:   "rerun",
			result: `{"choice":"rerun","reason":"the host was loaded by another run"}`,
			choice: enginehost.ExceptionalRerun,
			reason: "the host was loaded by another run",
		},
		{
			name:   "move",
			result: `{"choice":"move","reason":"orrery-a is loaded and orrery-b is idle","host":"orrery-b"}`,
			choice: enginehost.ExceptionalMove,
			reason: "orrery-a is loaded and orrery-b is idle",
		},
		{
			name:   "stop",
			result: `{"choice":"stop","reason":"the run hangs on a fifo nothing writes"}`,
			choice: enginehost.ExceptionalStop,
			reason: "the run hangs on a fifo nothing writes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx, records := newRulingRecordFixture(t)
			if tc.choice == enginehost.ExceptionalStop {
				// A stop ends the task's try once the stopped run's end is recorded, so it is recorded before the ruling.
				fx.store.recordStopped(store.ProcessRun{})
			}
			if _, err := fx.excRule(rulingRecordRun(), excDone(tc.result)); err != nil {
				t.Fatalf("Exceptional = %v, want nil", err)
			}
			want := []store.RunRuling{rulingRecordOf(tc.choice, tc.reason, tc.nextLook)}
			if !slices.Equal(records.rulings, want) {
				t.Errorf("run rulings = %+v, want %+v", records.rulings, want)
			}
			if decisions := fx.excDecisions(); len(decisions) != 1 || decisions[0].ID != "T3-run-1" {
				t.Errorf("decisions = %+v, want the ruling still recorded as T3-run-1", decisions)
			}
		})
	}
}

// TestRulingMemoryRecordRefusedChoiceStoresNothing checks that a choice the run control refuses is not carried out, so
// it stores no run ruling and writes no decision.
func TestRulingMemoryRecordRefusedChoiceStoresNothing(t *testing.T) {
	t.Parallel()
	fx, records := newRulingRecordFixture(t)
	fx.runner.runs = refusingRuns{}
	_, err := fx.excRule(rulingRecordRun(), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	))
	if err == nil || !strings.Contains(err.Error(), "the run control refused let_run") {
		t.Fatalf("Exceptional = %v, want the run control's refusal of let_run", err)
	}
	if len(records.rulings) != 0 {
		t.Errorf("run rulings = %+v, want none for a refused choice", records.rulings)
	}
	if decisions := fx.excDecisions(); len(decisions) != 0 {
		t.Errorf("decisions = %+v, want none for a refused choice", decisions)
	}
}

// TestRulingMemoryRecordNoChoiceStoresNothing checks that a ruling step that makes no choice carries nothing out, so it
// stores no run ruling, while its decision still records why no choice was made.
func TestRulingMemoryRecordNoChoiceStoresNothing(t *testing.T) {
	t.Parallel()
	fx, records := newRulingRecordFixture(t)
	noChoice := store.StepRow{End: "stopped", Reason: "the owner stopped the step"}
	if _, err := fx.excRule(rulingRecordRun(), noChoice); err != nil {
		t.Fatalf("Exceptional with no choice = %v, want nil", err)
	}
	if len(records.rulings) != 0 {
		t.Errorf("run rulings = %+v, want none for a ruling that made no choice", records.rulings)
	}
	if decisions := fx.excDecisions(); len(decisions) != 1 || decisions[0].ID != "T3-run-1" ||
		!strings.Contains(decisions[0].Text, "made no choice, so nothing is stopped") {
		t.Errorf("decisions = %+v, want one T3-run-1 recording no choice", decisions)
	}
}

// TestRulingMemoryRecordFailedWriteChangesNothing checks that a run ruling the store cannot write is logged and changes
// nothing about the ruling carried out: the run is still looked at again, and the decision is still written.
func TestRulingMemoryRecordFailedWriteChangesNothing(t *testing.T) {
	t.Parallel()
	fx, records := newRulingRecordFixture(t)
	records.addErr = errors.New("database is locked")
	if _, err := fx.excRule(rulingRecordRun(), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	)); err != nil {
		t.Fatalf("Exceptional = %v, want nil: a run ruling that cannot be written is logged, not returned", err)
	}
	if want := []excLook{{grant: excGrant, after: 5 * time.Minute}}; !slices.Equal(fx.runs.looks, want) {
		t.Errorf("looks = %+v, want %+v", fx.runs.looks, want)
	}
	if len(records.rulings) != 0 {
		t.Errorf("run rulings = %+v, want none when the write fails", records.rulings)
	}
	if decisions := fx.excDecisions(); len(decisions) != 1 || decisions[0].ID != "T3-run-1" {
		t.Errorf("decisions = %+v, want the ruling still recorded as T3-run-1", decisions)
	}
}

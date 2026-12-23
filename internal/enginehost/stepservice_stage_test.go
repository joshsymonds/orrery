package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestStepMessageCarriesStage checks that stepMessage fills the stage and its start.
func TestStepMessageCarriesStage(t *testing.T) {
	t.Parallel()
	row := fullStepRow()
	row.LoopStage = store.StepStageChecks
	row.LoopStageFrom = time.Unix(1700000100, 0)

	step, err := stepMessage(row, false)
	if err != nil {
		t.Fatalf("stepMessage: %v", err)
	}
	if got := step.GetStage(); got != store.StepStageChecks {
		t.Errorf("stage = %q, want %q", got, store.StepStageChecks)
	}
	if got := step.GetStageStarted(); got != 1700000100 {
		t.Errorf("stage started = %d, want 1700000100", got)
	}
}

// TestStepMessageZeroStageStartIsZero checks that a row stored with no stage start yields a zero stage_started, not
// the unix seconds of the zero time.
func TestStepMessageZeroStageStartIsZero(t *testing.T) {
	t.Parallel()
	row := fullStepRow()
	row.LoopStage = store.StepStageTurn

	step, err := stepMessage(row, false)
	if err != nil {
		t.Fatalf("stepMessage: %v", err)
	}
	if got := step.GetStageStarted(); got != 0 {
		t.Errorf("stage started = %d, want 0 for a row with no stage start", got)
	}
}

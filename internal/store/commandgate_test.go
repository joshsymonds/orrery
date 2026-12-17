package store

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestCommandGateRound(t *testing.T) {
	t.Parallel()
	step := sqlcgen.StepDetail{LoopStage: StepStageTurn, LoopRound: 3}
	if !writerGateRound(step, 4) || writerGateRound(step, 5) {
		t.Fatal("early gate must bind only the upcoming return")
	}
	step.LoopStage = "judge"
	if writerGateRound(step, 4) {
		t.Fatal("unexpected early gate outside writer turn")
	}
}

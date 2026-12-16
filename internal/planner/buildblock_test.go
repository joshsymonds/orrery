package planner

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

type strandedBuild struct {
	Store
	change string
	turn   int64
	reason string
}

func (f *strandedBuild) BuildPlannerUnavailable(_ context.Context, id string, seq int64, reason string) error {
	f.change, f.turn, f.reason = id, seq, reason
	return nil
}

type lostPlannerStep struct{ Steps }

func (lostPlannerStep) Status(context.Context, string) (store.StepRow, error) {
	return store.StepRow{}, errors.New("lost planner step")
}

func TestStrandedBuildPlannerReportsUnavailable(t *testing.T) {
	t.Parallel()
	f := &strandedBuild{}
	r := New(Config{Store: f, Steps: lostPlannerStep{}})
	r.recoverTurn(t.Context(), store.EpicTurn{Epic: "change", Seq: 2, Step: "step"})
	if f.change != "change" || f.turn != 2 || f.reason == "" {
		t.Fatal("a stuck running turn left its build unreported")
	}
}

package store

import (
	"context"
	"reflect"
	"testing"
)

// TestJudgingOrphanUnderwayListsJudgingRunsWithNoOpenJudge checks how EpicFlow's Underway reads the judging runs of an
// epic. A judging run whose recorded judge step has not ended is under way. One that records no judge step, one whose
// judge step has ended, and one whose recorded judge step is not stored hold no judge the store can see, so each is
// listed as unserved with Judging set, in the order the runs were filed, and none is under way: a judge's start stores
// no step until it has started, so only the evidence runner can tell such a run's start in flight from none.
func TestJudgingOrphanUnderwayListsJudgingRunsWithNoOpenJudge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/judging-orphan-underway"
	row := evidenceEpic(id)
	createEpic(t, s, row)
	spec := row.Requirements[1].Item // R1's capture item
	if err := s.ApplyEngine(ctx, []EngineOp{
		stepAddOf("judge-open"),
		stepAddOf("judge-ended"),
		StepEnd{ID: "judge-ended", End: "failed", Status: "failed"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	runs := []struct{ id, judge string }{
		{"run-a-no-judge", ""},
		{"run-b-open-judge", "judge-open"},
		{"run-c-ended-judge", "judge-ended"},
		{"run-d-unstored-judge", "judge-gone"},
	}
	for _, run := range runs {
		if err := s.AddEvidenceRun(ctx, EvidenceRun{
			ID: run.id, Epic: id, Item: "R1", Revision: "abc1234", Phase: "red", Source: "captured",
			State: RunJudging, Spec: spec, Created: runCreatedAt(),
		}); err != nil {
			t.Fatalf("AddEvidenceRun %s: %v", run.id, err)
		}
		if run.judge == "" {
			continue
		}
		if err := s.SetEvidenceJudge(ctx, run.id, run.judge); err != nil {
			t.Fatalf("SetEvidenceJudge %s: %v", run.id, err)
		}
	}

	flow, err := s.EpicFlow(ctx, id)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	unserved := func(run string) UnservedRun {
		return UnservedRun{ID: run, Item: "R1", Phase: "red", Revision: "abc1234", Judging: true}
	}
	want := Underway{
		Evidence: []string{"run-b-open-judge"},
		Unserved: []UnservedRun{
			unserved("run-a-no-judge"), unserved("run-c-ended-judge"), unserved("run-d-unstored-judge"),
		},
	}
	if !reflect.DeepEqual(flow.Underway, want) {
		t.Errorf("Underway = %+v, want %+v", flow.Underway, want)
	}
}

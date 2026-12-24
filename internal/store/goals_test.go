package store

import "testing"

func TestGoalUpgrade(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ctx := t.Context()
	if err := s.ApplyEngine(
		ctx,
		[]EngineOp{EngineAdd{ID: "prior"}, EngineAdd{ID: "fresh", ManagedGoals: true}},
		engineNowAt(),
	); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"prior", "fresh", "unknown"} {
		managed, err := s.ManagedGoals(ctx, id)
		if err != nil || managed != (id == "fresh") {
			t.Fatalf("%s managed=%t %v", id, managed, err)
		}
	}
}

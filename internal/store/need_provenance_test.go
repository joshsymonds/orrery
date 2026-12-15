package store_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_NeedPersistence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, origin := range []gates.NeedProvenance{gates.ImplicitDefault, "", "future"} {
		s := openCheckStore(t)
		add := store.StepAdd{ID: "step", Agent: "writer"}
		add.GateNeeds = []store.StepNeed{{Pool: "gate", Count: 1, Provenance: origin}}
		check := runningCheck("check")
		check.Needs = []store.EpicGateNeed{{Pool: "gate", Count: 1, Provenance: origin}}
		if origin == "" {
			for _, needs := range []any{add.GateNeeds, check.Needs} {
				raw, err := json.Marshal(needs)
				if err != nil || string(raw) != `[{"pool":"gate","count":1}]` {
					t.Fatalf("legacy JSON %s: %v", raw, err)
				}
			}
		}
		if err := s.ApplyEngine(ctx, []store.EngineOp{add}, checkTime(0)); err != nil {
			t.Fatal(err)
		}
		if err := s.AddNodeCheck(ctx, check, checkTime(0)); err != nil {
			t.Fatal(err)
		}
		step, err := s.Step(ctx, add.ID)
		if err != nil || !slices.Equal(step.GateNeeds, add.GateNeeds) {
			t.Fatalf("step %q: %+v, %v", origin, step.GateNeeds, err)
		}
		node, err := s.NodeCheck(ctx, check.ID)
		if err != nil || !slices.Equal(node.Needs, check.Needs) {
			t.Fatalf("node %q: %+v, %v", origin, node.Needs, err)
		}
	}
}

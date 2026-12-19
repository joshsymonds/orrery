package kinds

import (
	"slices"
	"testing"
)

func TestOrdinaryReproductionBeforeAdvance(t *testing.T) {
	t.Parallel()
	rows := Rows{Epic: reproEpic(), Checks: gatesPassed()}
	node := batchNode(testRev, plannedOne(), false)
	action := (Integrate{Ordinary: true}).Decide(node, rows)
	if action.Kind != ActRepro || !slices.Equal(action.Items, []string{"R1", "R3"}) {
		t.Fatalf("lost candidate test reproduction before independent review: %s %v", action.Kind, action.Items)
	}
}

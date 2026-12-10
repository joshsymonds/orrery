package planner

import (
	"context"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/store"
)

// endedCtxResolver is a Resolver that records whether the context of each Gate and Judge ask had ended when it was asked. It
// resolves every gate and refuses every agent name.
type endedCtxResolver struct {
	gatesEnded  []bool
	judgesEnded []bool
}

// Gate records whether its context had ended, and resolves the gate.
func (r *endedCtxResolver) Gate(ctx context.Context, _ store.EpicRow, _ string) error {
	r.gatesEnded = append(r.gatesEnded, ctx.Err() != nil)
	return nil
}

// Judge records whether its context had ended, and refuses the agent name as unresolved.
func (r *endedCtxResolver) Judge(ctx context.Context, _ store.EpicRow, name string) error {
	r.judgesEnded = append(r.judgesEnded, ctx.Err() != nil)
	return fmt.Errorf("resolve judge: %w: %q", agents.ErrUnresolved, name)
}

// The judge of a planner return's check resolves under the context the check is given, so a context that ends while the
// check runs ends its agent lookup. The gate resolves under that same context, so that end reaches it too.
func TestReturnCheckJudgeResolvesUnderTheCheckContext(t *testing.T) {
	t.Parallel()
	resolve := &endedCtxResolver{}
	epic := store.EpicRow{ID: "orrery-1234567/demo", Requirements: []store.EpicRequirement{{ID: "R1"}}}
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)
	ended, cancel := context.WithCancel(t.Context())
	cancel()

	check(ended, returnOfTasks(1, "lint", "sonnet-high-ro"))

	if len(resolve.judgesEnded) == 0 {
		t.Fatal("the check asked no judge, so the test counts nothing")
	}
	for i, gone := range resolve.judgesEnded {
		if !gone {
			t.Errorf("judge ask %d resolved under a live context, want the check's ended context", i)
		}
	}
	if len(resolve.gatesEnded) == 0 {
		t.Fatal("the check asked no gate, so the test counts nothing")
	}
	for i, gone := range resolve.gatesEnded {
		if !gone {
			t.Errorf("gate ask %d resolved under a live context, want the check's ended context", i)
		}
	}
}

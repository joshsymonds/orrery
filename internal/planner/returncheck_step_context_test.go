package planner

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// errStepStopped is the cause a test cancels a step's context with, as the step loop cancels its own with a cause.
var errStepStopped = errors.New("step stopped")

// ctxResolver is a Resolver that records the context of each gate and judge ask, and answers an ask with the context's
// error: nil while the context is live, so every name resolves.
type ctxResolver struct {
	testResolver
	asked []context.Context
}

// Gate records the context of the ask and answers it with the context's error.
func (r *ctxResolver) Gate(ctx context.Context, _ store.ChangeRow, _ string) error {
	r.asked = append(r.asked, ctx)
	return ctx.Err()
}

// Judge records the context of the ask and answers it with the context's error.
func (r *ctxResolver) Judge(ctx context.Context, _ store.ChangeRow, _ string) error {
	r.asked = append(r.asked, ctx)
	return ctx.Err()
}

// TestReturnCheckRunsUnderStepContextEndsWithTheStep checks that the planner's gate and judge asks are made under the
// context the check is given, which the step loop cancels: a context that the step's cancel ends has that cause.
func TestReturnCheckRunsUnderStepContextEndsWithTheStep(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: "orrery-1234567/demo", Requirements: []store.ChangeRequirement{{ID: "R1"}}}
	resolve := &ctxResolver{}
	stepCtx, stop := context.WithCancelCause(context.Background())
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)

	if refusals := check(stepCtx, returnOfTasks(1, "lint", "sonnet-high")); refusals != nil {
		t.Fatalf("refusals = %q, want none", refusals)
	}
	if len(resolve.asked) != 2 {
		t.Fatalf("gate and judge asks = %d, want 2", len(resolve.asked))
	}
	stop(errStepStopped)
	for i, ask := range resolve.asked {
		if cause := context.Cause(ask); !errors.Is(cause, errStepStopped) {
			t.Errorf("ask %d ran under a context with cause %v, want the step's cancel cause %v",
				i, cause, errStepStopped)
		}
	}
}

// TestReturnCheckRunsUnderStepContextAfterTheTurnEndsRefusesNothing checks that a return checked after the turn that
// started the step has ended is checked under a live context, so a gate and a judge that resolve refuse nothing.
func TestReturnCheckRunsUnderStepContextAfterTheTurnEndsRefusesNothing(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: "orrery-1234567/demo", Requirements: []store.ChangeRequirement{{ID: "R1"}}}
	turn, endTurn := context.WithCancel(context.Background())
	endTurn()
	resolve := &ctxResolver{}
	check := returnCheck(turn, epic, store.Review{}, resolve, false, nil)

	if refusals := check(context.Background(), returnOfTasks(1, "lint", "sonnet-high")); refusals != nil {
		t.Errorf("refusals after the turn ended = %q, want none: the check runs under a live context", refusals)
	}
}

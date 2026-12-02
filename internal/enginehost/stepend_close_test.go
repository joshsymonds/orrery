package enginehost

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestStepEndStopsHostWorkWhenStepsClose checks that a step whose host never answers, ending as its Steps closes, does
// not hold the close: the end is stored, and the worktree removal on the host ends when the Steps closes. The cleanup
// stands for a host op on an offline host: it returns only when its ctx ends, as fleethost's call does.
func TestStepEndStopsHostWorkWhenStepsClose(t *testing.T) {
	t.Parallel()
	fixture := newStepLoopFixture(t, nil)
	closing := make(chan struct{})
	entered := make(chan struct{})
	cleanupErr := make(chan error, 1)
	fixture.run.closing = closing
	fixture.run.cleanup = func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		cleanupErr <- ctx.Err()
		return ctx.Err()
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		fixture.run.finishEnd(t.Context(), store.StepEnd{ID: stepLoopID, End: stepLoopEndFailed, Reason: "ended"})
	}()
	<-entered
	select {
	case <-finished:
		t.Fatal("finishEnd returned while its host op still ran, before the Steps closed")
	default:
	}
	close(closing)
	<-finished
	if err := <-cleanupErr; !errors.Is(err, context.Canceled) {
		t.Errorf("the cleanup's ctx ended with %v, want context.Canceled from the Steps' close", err)
	}
	row, err := fixture.store.Step(t.Context(), stepLoopID)
	if err != nil {
		t.Fatalf("read the step row: %v", err)
	}
	if row.End != stepLoopEndFailed {
		t.Errorf("the step's end = %q, want %q stored before its host work", row.End, stepLoopEndFailed)
	}
}

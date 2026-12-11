package enginehost

import (
	"context"
	"encoding/json"
	"testing"
)

// TestReturnCheckRunsUnderStepContextEndsWhenTheLoopIsCancelled checks that a step's return check is given the step's
// loop context. A return the check refuses leaves the loop waiting for its next return, so the context the check was
// given is live while the loop runs, and it ends when the loop is cancelled, which is how Steps.Stop ends a loop.
func TestReturnCheckRunsUnderStepContextEndsWhenTheLoopIsCancelled(t *testing.T) {
	t.Parallel()
	seen := make(chan context.Context, 1)
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		cfg.returnCheck = func(ctx context.Context, _ json.RawMessage) []string {
			seen <- ctx
			return []string{returnCheckNoFile}
		}
	})
	cancel, done := f.start(t)

	f.run.Return(judgeLoopDone("refused"))
	checkCtx := <-seen
	if err := checkCtx.Err(); err != nil {
		t.Fatalf("return check context ended while the loop runs: %v", err)
	}

	cancel()
	waitRunEnd(t, done)
	if err := checkCtx.Err(); err == nil {
		t.Error("return check context is live after the loop was cancelled, want it ended")
	}
}

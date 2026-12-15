package enginehost

import (
	"context"
	"encoding/json"
	"testing"
)

// blockingPurposeHaiku is a haikuCaller whose call signals entered, waits for its ctx to end, signals cancelled, and
// returns only once release closes, so a test can see what waits on the call.
type blockingPurposeHaiku struct {
	entered   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func (h *blockingPurposeHaiku) Call(ctx context.Context, _, _ string) (json.RawMessage, error) {
	close(h.entered)
	<-ctx.Done()
	close(h.cancelled)
	<-h.release
	return nil, ctx.Err()
}

// TestStepsCloseCancelsAndWaitsForPurposeCall checks that Close cancels a purpose call under way and returns only once
// that call has returned, so no purpose call outlives its Steps, and that a start after Close asks for no purpose.
func TestStepsCloseCancelsAndWaitsForPurposeCall(t *testing.T) {
	t.Parallel()
	f := newStepWireFixture(t, nil)
	haiku := &blockingPurposeHaiku{
		entered: make(chan struct{}), cancelled: make(chan struct{}), release: make(chan struct{}),
	}
	f.steps.askStepPurpose(t.Context(), "0123456789abcdef0123456789abcdef", StepStart{Prompt: "p"}, haiku)
	<-haiku.entered

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		f.steps.Close()
	}()
	<-haiku.cancelled
	select {
	case <-closed:
		t.Fatal("Close returned while the purpose call it cancelled had not returned")
	default:
	}
	close(haiku.release)
	<-closed
	afterClose := f.steps.calls.n.Load()
	if afterClose != 0 {
		t.Errorf("%d purpose calls counted under way when Close returned, want 0", afterClose)
	}

	after := &blockingPurposeHaiku{entered: make(chan struct{})}
	f.steps.askStepPurpose(t.Context(), "fedcba9876543210fedcba9876543210", StepStart{Prompt: "p"}, after)
	afterStart := f.steps.calls.n.Load()
	if afterStart != 0 {
		t.Errorf("%d purpose calls counted under way after a start refused after Close, want 0", afterStart)
	}
	t.Logf("purpose calls after close=%d after refused start=%d", afterClose, afterStart)
}

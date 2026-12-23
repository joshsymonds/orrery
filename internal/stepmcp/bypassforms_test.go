package stepmcp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// notLimitedSteps is the Steps service of the step_resume tests. Each ResumeStep is refused as a step no usage limit
// holds, and each one is counted.
type notLimitedSteps struct {
	enginev1connect.UnimplementedStepsHandler

	mu    sync.Mutex
	calls int
}

func (s *notLimitedSteps) ResumeStep(
	context.Context,
	*connect.Request[v1.ResumeStepRequest],
) (*connect.Response[v1.ResumeStepResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("step is not limited"))
}

// count returns how many ResumeStep calls reached the service.
func (s *notLimitedSteps) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// TestBypassFormsGoneStepResumeCountsACutCallThatHearsNotLimitedAsResumed checks that a resume whose first attempt is
// cut after it connected, and whose retry hears that the step is not limited, reports the step resumed, on a fake
// clock whose waits cost no time.
func TestBypassFormsGoneStepResumeCountsACutCallThatHearsNotLimitedAsResumed(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	service := &notLimitedSteps{}
	handler := &dropper{
		t:         t,
		procedure: enginev1connect.StepsResumeStepProcedure,
		drops:     1,
		next:      stepsHandler(service),
	}
	p := startRetryPeer(t, handler, clock)

	outcome := p.tool("step_resume", `{"id":"s1"}`)
	if outcome.isError {
		t.Fatalf("step_resume reported an error for a cut call that heard not limited: %s", outcome.text)
	}
	if got := decodeObject(t, outcome.text); !reflect.DeepEqual(got, map[string]any{"id": "s1", "resumed": true}) {
		t.Fatalf("step_resume result = %v, want id s1 resumed", got)
	}
	if got := handler.count(); got != 2 {
		t.Errorf("ResumeStep requests = %d, want 2: the cut one and the retry", got)
	}
	if got := service.count(); got != 1 {
		t.Errorf("ResumeStep calls answered = %d, want 1: only the retry reached the service", got)
	}
	if got := clock.waitCount(); got != 1 {
		t.Errorf("retry waits = %d, want 1", got)
	}
}

// TestBypassFormsGoneStepResumeRefusesAnAttemptThatNeverConnected checks that a resume whose first attempt never
// connected, and whose retry hears that the step is not limited, is refused as it is today, with the text of the
// refusal, and not reported as resumed.
func TestBypassFormsGoneStepResumeRefusesAnAttemptThatNeverConnected(t *testing.T) {
	t.Parallel()
	path := refusedSocket(t)
	service := &notLimitedSteps{}
	clock := newTestClock()
	clock.onWait = func(waits int) {
		if waits == 1 {
			serveSteps(t, path, stepsHandler(service))
		}
	}
	p := newRetryPeer(t, retryClient(path), clock)

	outcome := p.tool("step_resume", `{"id":"s1"}`)
	if !outcome.isError {
		t.Fatalf("step_resume = %q, want the refusal that the step is not limited", outcome.text)
	}
	if !strings.Contains(outcome.text, "step is not limited") {
		t.Errorf("step_resume error = %q, want it to carry the refusal that the step is not limited", outcome.text)
	}
	if got := service.count(); got != 1 {
		t.Errorf("ResumeStep calls answered = %d, want 1", got)
	}
	if got := clock.waitCount(); got != 1 {
		t.Errorf("retry waits = %d, want 1", got)
	}
}

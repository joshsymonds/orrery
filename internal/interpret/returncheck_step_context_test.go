package interpret

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// ctxRecordingHost is a Host that records the context of each git call and makes the call on its base.
type ctxRecordingHost struct {
	hostexec.Host
	mu   sync.Mutex
	ctxs []context.Context
}

// Git records the context of the call and makes the call on the base.
func (h *ctxRecordingHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.mu.Lock()
	h.ctxs = append(h.ctxs, ctx)
	h.mu.Unlock()
	return h.Host.Git(ctx, call)
}

// forget drops the contexts recorded so far, so the calls of a check's construction are not counted.
func (h *ctxRecordingHost) forget() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ctxs = nil
}

// recorded returns the contexts of the git calls recorded since forget.
func (h *ctxRecordingHost) recorded() []context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]context.Context(nil), h.ctxs...)
}

// checkUnderStepContext runs check on ret under a context the test cancels, and asserts that check made host calls and
// that each ran under that context: once it is cancelled, each call's context has ended.
func checkUnderStepContext(
	t *testing.T, host *ctxRecordingHost, check func(context.Context, json.RawMessage) []string, ret map[string]any,
) {
	t.Helper()
	encoded, err := json.Marshal(ret)
	if err != nil {
		t.Fatalf("encode return: %v", err)
	}
	stepCtx, endStep := context.WithCancel(context.Background())
	check(stepCtx, encoded)
	endStep()
	calls := host.recorded()
	if len(calls) == 0 {
		t.Fatal("the check made no host call, so the test counts nothing")
	}
	for i, ctx := range calls {
		if ctx.Err() == nil {
			t.Errorf("host call %d ran under a context that is live after the step's context ended", i)
		}
	}
}

// TestReturnCheckRunsUnderStepContextTaskIntegrator checks that the task integrator's return check makes its host calls
// under the context it is given, which ends when that context is cancelled.
func TestReturnCheckRunsUnderStepContextTaskIntegrator(t *testing.T) {
	t.Parallel()
	c := newTaskClash(t)
	merge := c.start(t)
	resolveTaskMerge(t, merge.worktree, "both\n")
	commit := taskMergeCommit(t, merge.worktree, c.revision)
	host := &ctxRecordingHost{Host: hostexec.NewLocal()}
	check, err := taskIntegratorCheck(t.Context(), host, merge)
	if err != nil {
		t.Fatalf("return check: %v", err)
	}
	host.forget()
	checkUnderStepContext(t, host, check, taskReturn(verdictMerged, commit, ""))
}

// TestReturnCheckRunsUnderStepContextReleaseIntegrator checks that the release integrator's return check makes its host
// calls under the context it is given, which ends when that context is cancelled.
func TestReturnCheckRunsUnderStepContextReleaseIntegrator(t *testing.T) {
	t.Parallel()
	c := newTaskClash(t)
	merge := c.start(t)
	resolveTaskMerge(t, merge.worktree, "both\n")
	taskMergeCommit(t, merge.worktree, c.revision)
	host := &ctxRecordingHost{Host: hostexec.NewLocal()}
	check, err := integratorCheck(t.Context(), host, merge, integratorFacts{})
	if err != nil {
		t.Fatalf("return check: %v", err)
	}
	host.forget()
	checkUnderStepContext(t, host, check, map[string]any{"status": releaseDone, "evidence": "both versions preserved"})
}

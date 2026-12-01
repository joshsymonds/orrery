package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errTreeRead is the error the fake git runner gives for a read of a writing step's HEAD tree that it fails.
var errTreeRead = errors.New("fake tree read: object store unavailable")

// treeReadHost is a Host whose reads of HEAD's tree succeed for the first readable of them and fail with errTreeRead
// after, as the tree of a worktree that cannot be read does. Every other call runs on the Host it wraps.
type treeReadHost struct {
	hostexec.Host
	readable int

	mu    sync.Mutex
	reads int
}

// Git fails a read of HEAD's tree once readable reads of it have succeeded, and runs every other call on the Host it
// wraps.
func (h *treeReadHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if slices.Contains(call.Args, "HEAD^{tree}") {
		h.mu.Lock()
		h.reads++
		failed := h.reads > h.readable
		h.mu.Unlock()
		if failed {
			return nil, errTreeRead
		}
	}
	return h.Host.Git(ctx, call)
}

// treeFaultFixture returns a writing step loop fixture in dir, starting at start, whose gate runs gate and whose HEAD
// tree can be read for the first readable rounds that read it, then not.
func treeFaultFixture(t *testing.T, dir, start, gate string, readable int) *stepLoopFixture {
	t.Helper()
	return newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{})(cfg)
		cfg.host = &treeReadHost{Host: hostexec.NewLocal(), readable: readable}
	})
}

// TestStepFaultsReachTheCallerTreeUnreadableEndsAsFault returns a commit to a writing step whose gate fails and whose HEAD
// tree cannot be read. The failed round is not compared with a round before it or sent back: the step ends failed
// naming store.StepFaultTree, with the read error as its reason, and nothing is sent back.
func TestStepFaultsReachTheCallerTreeUnreadableEndsAsFault(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, `echo "--- FAIL: TestSame (0.01s)"; exit 1`)
	f := treeFaultFixture(t, dir, start, gate, 0)
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndFailed || row.Fault != store.StepFaultTree {
		t.Fatalf("end = %q fault = %q, want %q naming %q", row.End, row.Fault, stepLoopEndFailed, store.StepFaultTree)
	}
	if want := fmt.Sprintf("git in %s: %s", dir, errTreeRead); row.Reason != want {
		t.Errorf("reason = %q, want the read error %q", row.Reason, want)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("continued with %q, want nothing sent back for a round whose tree cannot be read", got)
	}
	if len(row.LoopFailures) != 0 {
		t.Errorf("rounds sent back = %+v, want none", row.LoopFailures)
	}
}

// TestStepFaultsReachTheCallerTreeUnreadableRoundsNotRepeats sends a writing step's first failed round back, its tree
// readable, and then returns the same commit again with the same checks failing, whose tree cannot be read. Its round
// is neither compared with the round sent back before it nor sent back: the step ends failed naming store.StepFaultTree,
// and not checks_failed as a repeat, with only the first round in the rounds sent back. Two rounds whose tree reads fail
// the same way cannot both end on one step, since the first such round ends it.
func TestStepFaultsReachTheCallerTreeUnreadableRoundsNotRepeats(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, `echo "--- FAIL: TestSame (0.01s)"; exit 1`)
	f := treeFaultFixture(t, dir, start, gate, 1)
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndFailed || row.Fault != store.StepFaultTree {
		t.Fatalf("end = %q fault = %q, want %q naming %q, not a repeat", row.End, row.Fault, stepLoopEndFailed,
			store.StepFaultTree)
	}
	if want := fmt.Sprintf("git in %s: %s", dir, errTreeRead); row.Reason != want {
		t.Errorf("reason = %q, want the read error %q", row.Reason, want)
	}
	if got := len(f.sessions.continuedTexts()); got != 1 {
		t.Errorf("continued %d times, want 1: the first round alone is sent back", got)
	}
	if len(row.LoopFailures) != 1 || row.LoopFailures[0].Round != 1 {
		t.Errorf("rounds sent back = %+v, want only round 1", row.LoopFailures)
	}
}

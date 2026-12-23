package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// startCleanupHost is a host on which the caller of a start goes as the start's worktree add returns, so the start is
// refused with its worktree made. While answers is open the removal of that worktree gets no answer, and returns when
// its ctx ends. removing receives the ctx error each removal arrives with. added is the path of the worktree the start
// added, set before any removal.
type startCleanupHost struct {
	hostexec.Host

	added      string
	callerGoes context.CancelFunc
	removing   chan error
	answers    chan struct{}
}

func (h *startCleanupHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	switch {
	case len(call.Args) < 2 || call.Args[0] != "worktree":
	case call.Args[1] == "add":
		h.added = call.Args[3] // worktree add --detach path commit
		defer h.callerGoes()
	case call.Args[1] == "remove":
		h.removing <- ctx.Err()
		select {
		case <-h.answers:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return h.Host.Git(ctx, call)
}

// startCleanupHosts resolves every name to one startCleanupHost.
type startCleanupHosts struct {
	host *startCleanupHost
}

func (h startCleanupHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// refusedStart is a read-only start whose caller went once its worktree wt of repo existed. ended receives its error.
type refusedStart struct {
	steps    *Steps
	host     *startCleanupHost
	repo, wt string
	ended    <-chan error
}

// refuseCanceledStart makes a refusedStart, and returns once the refusal is removing its worktree.
func refuseCanceledStart(t *testing.T) refusedStart {
	t.Helper()
	caller, callerGoes := context.WithCancel(t.Context())
	t.Cleanup(callerGoes)
	host := &startCleanupHost{
		Host: hostexec.NewLocal(), callerGoes: callerGoes, removing: make(chan error, 2), answers: make(chan struct{}),
	}
	f := newStepStartFixtureOn(t, startCleanupHosts{host: host})
	repo := stepGitTestRepo(t)
	start := stepStartReadOnly(repo, "HEAD")
	ended := make(chan error, 1)
	go func() {
		_, err := f.steps.Start(caller, start)
		ended <- err
	}()
	select {
	case err := <-host.removing:
		if err != nil {
			t.Errorf("the removal's ctx = %v, want one the caller's cancellation does not end", err)
		}
	case err := <-ended:
		t.Fatalf("Start returned %v before it removed its worktree", err)
	}
	return refusedStart{steps: f.steps, host: host, repo: repo, wt: host.added, ended: ended}
}

// TestRefusedStartRemovesItsWorktreeAfterItsCallerGoes checks that a canceled start still waits for its host to remove
// its worktree while the Steps takes starts.
func TestRefusedStartRemovesItsWorktreeAfterItsCallerGoes(t *testing.T) {
	t.Parallel()
	start := refuseCanceledStart(t)
	close(start.host.answers)
	if err := <-start.ended; !errors.Is(err, context.Canceled) {
		t.Errorf("Start = %v, want the caller's cancellation", err)
	}
	if !stepStartGone(start.wt) {
		t.Errorf("the refused start's worktree %s is still there", start.wt)
	}
}

// TestRefusedStartLeavesItsWorktreeToTheSweepOnceStartsEnd checks that EndStarts ends the removal of a refused start's
// worktree on a host that does not answer, that the refusal still names its own cause, and that the next sweep of the
// host removes the worktree and the repository's record of it.
func TestRefusedStartLeavesItsWorktreeToTheSweepOnceStartsEnd(t *testing.T) {
	t.Parallel()
	start := refuseCanceledStart(t)
	start.steps.EndStarts()
	err := <-start.ended
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "fingerprint worktree") {
		t.Errorf("Start = %v, want the fingerprint its caller's cancellation refused it for", err)
	}
	if stepStartGone(start.wt) {
		t.Fatalf("the worktree %s is gone, but its host never answered the removal", start.wt)
	}

	close(start.host.answers)
	sweep, err := start.steps.SweepWorktrees(t.Context(), sweepTestHost)
	if err != nil {
		t.Fatalf("SweepWorktrees: %v", err)
	}
	if sweep.Removed != 1 || !stepStartGone(start.wt) {
		t.Errorf("the sweep removed %d entries, want the left worktree %s", sweep.Removed, start.wt)
	}
	list := stepGitTestRun(t, start.repo, "worktree", "list", "--porcelain")
	if strings.Contains(list, start.wt) {
		t.Errorf("the repository still lists %s:\n%s", start.wt, list)
	}
}

// TestFailedStartStopsHostWorkWhenStartsEnd checks that a start that fails after its row is stored keeps its end, and
// that its worktree removal on a host that does not answer ends with the starts, before the Steps closes.
func TestFailedStartStopsHostWorkWhenStartsEnd(t *testing.T) {
	t.Parallel()
	steps := newStepStartFixture(t).steps
	fixture := newStepLoopFixture(t, nil)
	fixture.run.closing = steps.closing
	removing := make(chan struct{})
	fixture.run.cleanup = func(ctx context.Context) error {
		close(removing)
		<-ctx.Done()
		return ctx.Err()
	}
	failed := make(chan error, 1)
	go func() {
		_, err := steps.startFailed(t.Context(), stepLoopID, fixture.run, errors.New("no session"))
		failed <- err
	}()
	<-removing
	steps.EndStarts()
	if err := <-failed; err == nil {
		t.Error("startFailed returned no error")
	}
	if row := fixture.row(t); row.End != stepLoopEndFailed || row.Fault != store.StepFaultStart {
		t.Errorf("the step ended %q with fault %q, want failed with the start fault", row.End, row.Fault)
	}
}

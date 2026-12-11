package enginehost

import (
	"context"
	"slices"
	"sync"
	"testing"
)

// guidanceWake is one call of a Steps' GuidanceChanged hook: the host and the common git directory of the repository.
type guidanceWake struct {
	host       string
	repository string
}

// guidanceWakes records the calls of a GuidanceChanged hook. The hook is called from the Start that reads the change, and
// the lock keeps the record whole when the tests run in parallel.
type guidanceWakes struct {
	mu    sync.Mutex
	calls []guidanceWake
}

// hook records one call of the hook with host and repository.
func (w *guidanceWakes) hook(_ context.Context, host, repository string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, guidanceWake{host: host, repository: repository})
}

// got returns the calls recorded so far, in order.
func (w *guidanceWakes) got() []guidanceWake {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.calls)
}

// newGuidanceWakeFixture returns a guidance fixture whose Steps calls wakes' hook when a read finds a change.
func newGuidanceWakeFixture(t *testing.T, wakes *guidanceWakes) *guidanceFixture {
	t.Helper()
	f := newGuidanceFixture(t)
	f.steps.guidanceWake = wakes.hook
	return f
}

// guidanceWakeStart starts a judging step of repo on host, which is host's name, or the Steps' own host when it is "".
// The step is read-only at HEAD and needs no purpose call. The test fails if the start is refused.
func guidanceWakeStart(t *testing.T, f *guidanceFixture, repo, host string) {
	t.Helper()
	start := guidanceStart(repo, "", "planner")
	start.Host = host
	if _, err := f.steps.Start(t.Context(), start); err != nil {
		t.Fatalf("Start of a judging step on host %q in %s: %v", host, repo, err)
	}
}

// guidanceWakeGitDir returns the common git directory of repo, which the hook is called with for it.
func guidanceWakeGitDir(t *testing.T, repo string) string {
	t.Helper()
	return stepGitTestRun(t, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// TestGuidanceWake_ChangedFileWakesOnceAtStart checks that a judging step's start which reads a changed guidance file
// calls the GuidanceChanged hook once, with the step's host and the repository's common git directory.
func TestGuidanceWake_ChangedFileWakesOnceAtStart(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
	var wakes guidanceWakes
	f := newGuidanceWakeFixture(t, &wakes)
	guidanceWakeStart(t, f, repo, "")

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: "Ship boldly.\n"}))
	guidanceWakeStart(t, f, repo, "")

	want := []guidanceWake{{host: "", repository: guidanceWakeGitDir(t, repo)}}
	if got := wakes.got(); !slices.Equal(got, want) {
		t.Errorf("GuidanceChanged calls = %v, want %v", got, want)
	}
}

// TestGuidanceWake_SameFileWakesNoOne checks that a second start which reads the same guidance file calls the hook
// nothing, and that a later change of the file still calls it once.
func TestGuidanceWake_SameFileWakesNoOne(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
	var wakes guidanceWakes
	f := newGuidanceWakeFixture(t, &wakes)
	guidanceWakeStart(t, f, repo, "")
	guidanceWakeStart(t, f, repo, "")
	if got := wakes.got(); len(got) != 0 {
		t.Fatalf("GuidanceChanged calls after two reads of one file = %v, want none", got)
	}

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: "Ship boldly.\n"}))
	guidanceWakeStart(t, f, repo, "")
	want := []guidanceWake{{host: "", repository: guidanceWakeGitDir(t, repo)}}
	if got := wakes.got(); !slices.Equal(got, want) {
		t.Errorf("GuidanceChanged calls after the change = %v, want %v", got, want)
	}
}

// TestGuidanceWake_FirstReadAfterNewStepsWakesNoOne checks that the first read of a repository's guidance by a Steps
// that is just built calls the hook nothing, even when the file changed since another Steps read it, and that a change
// read by that Steps after it still calls the hook once.
func TestGuidanceWake_FirstReadAfterNewStepsWakesNoOne(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: "Prefer small.\n"}, true)
	var before guidanceWakes
	guidanceWakeStart(t, newGuidanceWakeFixture(t, &before), repo, "")

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: "Ship boldly.\n"}))
	var after guidanceWakes
	f := newGuidanceWakeFixture(t, &after)
	guidanceWakeStart(t, f, repo, "")
	if got := after.got(); len(got) != 0 {
		t.Fatalf("GuidanceChanged calls on the first read of a new Steps = %v, want none", got)
	}

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: "Ship carefully.\n"}))
	guidanceWakeStart(t, f, repo, "")
	want := []guidanceWake{{host: "", repository: guidanceWakeGitDir(t, repo)}}
	if got := after.got(); !slices.Equal(got, want) {
		t.Errorf("GuidanceChanged calls after the change = %v, want %v", got, want)
	}
}

// TestGuidanceWake_HostsWithDifferentVersionsWakeNoOneElse checks that two hosts holding different guidance, each
// read in turn by judging steps, call the hook nothing after each host's first read. Then one host's guidance changes,
// which calls the hook once for that host, and the other host, still at its own version, calls it nothing.
func TestGuidanceWake_HostsWithDifferentVersionsWakeNoOneElse(t *testing.T) {
	t.Parallel()
	alpha := guidanceRepo(t, map[string]string{guidancePath: "Prefer small.\n"}, true)
	beta := guidanceRepo(t, map[string]string{guidancePath: "Ship boldly.\n"}, true)
	var wakes guidanceWakes
	f := newGuidanceWakeFixture(t, &wakes)
	guidanceWakeStart(t, f, alpha, "alpha")
	guidanceWakeStart(t, f, beta, "beta")
	for range 2 {
		guidanceWakeStart(t, f, alpha, "alpha")
		guidanceWakeStart(t, f, beta, "beta")
	}
	if got := wakes.got(); len(got) != 0 {
		t.Fatalf("GuidanceChanged calls with two hosts at different versions = %v, want none", got)
	}

	guidanceMove(t, alpha, guidanceCommit(t, alpha, map[string]string{guidancePath: "Ship carefully.\n"}))
	guidanceWakeStart(t, f, alpha, "alpha")
	guidanceWakeStart(t, f, beta, "beta")
	want := []guidanceWake{{host: "alpha", repository: guidanceWakeGitDir(t, alpha)}}
	if got := wakes.got(); !slices.Equal(got, want) {
		t.Errorf("GuidanceChanged calls after alpha's change = %v, want %v", got, want)
	}
}

// TestGuidanceWake_LinkedWorktreesShareOneBlobAndMatch checks that two linked worktrees of one repository remember one
// guidance blob: a change read from one worktree calls the hook once, and the other worktree, reading that blob, calls
// it nothing. The broker's match, built for the repository's common git directory, matches both worktrees as one
// repository, and matches neither another repository nor the same worktree path on another host.
func TestGuidanceWake_LinkedWorktreesShareOneBlobAndMatch(t *testing.T) {
	t.Parallel()
	repo := guidanceRepo(t, map[string]string{guidancePath: "Prefer small.\n"}, true)
	linked := stepWorktreeTestAddLinked(t, repo)
	var wakes guidanceWakes
	f := newGuidanceWakeFixture(t, &wakes)
	guidanceWakeStart(t, f, repo, "")
	guidanceWakeStart(t, f, linked, "")

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: "Ship boldly.\n"}))
	guidanceWakeStart(t, f, linked, "")
	guidanceWakeStart(t, f, repo, "")
	gitDir := guidanceWakeGitDir(t, repo)
	want := []guidanceWake{{host: "", repository: gitDir}}
	if got := wakes.got(); !slices.Equal(got, want) {
		t.Errorf("GuidanceChanged calls = %v, want %v: the worktrees should share one blob", got, want)
	}

	match := NewGuidanceMatcher(nil, nil).Match(t.Context(), "", gitDir)
	for _, dir := range []string{repo, linked} {
		if !match("", dir) {
			t.Errorf("worktree %s does not match the repository of %s", dir, gitDir)
		}
	}
	if match("", guidanceRepo(t, nil, false)) {
		t.Errorf("another repository matches %s", gitDir)
	}
	if match("beta", linked) {
		t.Errorf("a pair on another host matches %s", gitDir)
	}
}

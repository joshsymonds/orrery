package hostrepo

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// waitRefRepos returns an origin with one commit on main and a clone of it, both on this machine.
func waitRefRepos(t *testing.T) (origin, clone string) {
	t.Helper()
	root := t.TempDir()
	origin = filepath.Join(root, "origin")
	gitIn(t, root, "init", "-q", "-b", "main", origin)
	waitRefCommit(t, origin, "a")
	return origin, cloneLocal(t, origin, root, "clone")
}

// waitRefCommit makes an empty commit with message on the branch checked out in dir, and returns its id.
func waitRefCommit(t *testing.T, dir, message string) string {
	t.Helper()
	gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", message)
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// fetchTips fetches ref into clone's wait refs and returns the tips WaitRefTips reads for it. It fails the test when
// either fails.
func fetchTips(t *testing.T, clone, ref string) []RefTip {
	t.Helper()
	host := hostexec.NewLocal()
	if err := FetchWaitRef(t.Context(), host, clone, ref); err != nil {
		t.Fatalf("FetchWaitRef(%s): %v", ref, err)
	}
	tips, err := WaitRefTips(t.Context(), host, clone, ref)
	if err != nil {
		t.Fatalf("WaitRefTips(%s): %v", ref, err)
	}
	return tips
}

// TestFetchWaitRefFetchesAShortNameAgain is the 2026-12-10 remote-check-tail wait: a condition on ref main read once,
// then every later fetch failed with "cannot lock ref 'refs/orrery/wait/main'", because --prune matched the short name
// main against origin's refs/heads/main, found it missing and deleted the ref the fetch then wrote.
func TestFetchWaitRefFetchesAShortNameAgain(t *testing.T) {
	t.Parallel()
	origin, clone := waitRefRepos(t)
	for _, message := range []string{"b", "c"} {
		tip := waitRefCommit(t, origin, message)
		got, want := fetchTips(t, clone, "main"), []RefTip{{Name: "main", Commit: tip}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("after commit %s: tips %v, want %v", message, got, want)
		}
	}
}

// TestFetchWaitRefFetchesAFullNameAgain checks that a full ref name, as the refs waits name, moves with origin.
func TestFetchWaitRefFetchesAFullNameAgain(t *testing.T) {
	t.Parallel()
	origin, clone := waitRefRepos(t)
	for _, message := range []string{"b", "c"} {
		tip := waitRefCommit(t, origin, message)
		got, want := fetchTips(t, clone, "refs/heads/main"), []RefTip{{Name: "refs/heads/main", Commit: tip}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("after commit %s: tips %v, want %v", message, got, want)
		}
	}
}

// TestFetchWaitRefDropsWhatOriginNoLongerHas checks that a pattern's refs are what origin has under it at each fetch: a
// branch origin deletes leaves the wait refs too.
func TestFetchWaitRefDropsWhatOriginNoLongerHas(t *testing.T) {
	t.Parallel()
	origin, clone := waitRefRepos(t)
	tip := gitIn(t, origin, "rev-parse", "HEAD")
	gitIn(t, origin, "branch", "release/one")
	gitIn(t, origin, "branch", "release/two")
	pattern := "refs/heads/release/*"
	want := []RefTip{{Name: "refs/heads/release/one", Commit: tip}, {Name: "refs/heads/release/two", Commit: tip}}
	if got := fetchTips(t, clone, pattern); !reflect.DeepEqual(got, want) {
		t.Fatalf("first fetch: tips %v, want %v", got, want)
	}
	gitIn(t, origin, "branch", "-D", "release/one")
	if got := fetchTips(t, clone, pattern); !reflect.DeepEqual(got, want[1:]) {
		t.Fatalf("after origin deleted release/one: tips %v, want %v", got, want[1:])
	}
}

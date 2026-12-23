package hostrepo

import (
	"os/exec"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestDefaultBranch checks that DefaultBranch reads the branch refs/remotes/origin/HEAD names as a local branch, and
// reads none when that ref is unset or names a ref outside refs/remotes/origin/.
func TestDefaultBranch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, head, want string }{
		{name: "unset"},
		{name: "a branch of origin", head: "refs/remotes/origin/trunk", want: "refs/heads/trunk"},
		{name: "outside origin", head: "refs/heads/main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			git := func(args ...string) {
				t.Helper()
				if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
			}
			git("init", "-q")
			if tc.head != "" {
				git("symbolic-ref", originHeadRef, tc.head)
			}
			got, err := DefaultBranch(t.Context(), hostexec.NewLocal(), repo)
			if err != nil || got != tc.want {
				t.Fatalf("DefaultBranch = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

// TestTrackingRef checks that a branch's tracking ref is its name under refs/remotes/origin/.
func TestTrackingRef(t *testing.T) {
	t.Parallel()
	if got := TrackingRef("refs/heads/trunk"); got != "refs/remotes/origin/trunk" {
		t.Fatalf("TrackingRef = %q, want refs/remotes/origin/trunk", got)
	}
}

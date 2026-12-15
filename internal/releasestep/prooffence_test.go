package releasestep

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

type movingOrigin struct {
	gitHost
	move func()
}

func (g movingOrigin) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if call.Args[0] == "push" {
		g.move()
	}
	return g.gitHost.Git(ctx, call)
}

func TestProofPushFence(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before fetch", "after fetch", "diverged", "non-fast-forward", "already published", "unchanged"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			middle := w.commit("middle")
			head := w.commit("head")
			move := func() { gitIn(t, w.repo, "push", "origin", middle+":refs/heads/main") }
			var git gitHost = hostexec.NewLocal()
			expected := w.base
			want, code := middle, exitFailed
			switch when {
			case "before fetch":
				move()
			case "after fetch":
				git = movingOrigin{git, move}
			case "diverged":
				want = w.originCommit("other")
			case "non-fast-forward":
				want = w.originCommit("divergent")
				expected = want
			case "already published":
				w.pushMain()
				want, code = w.originCommit("later"), exitHeld
			case "unchanged":
				want, code = head, exitHeld
			}
			argv := Argv(KindPushMain, mainParams(), head, "release")
			res := w.runWith(t.Context(), git, append(argv[2:], "-expected-origin", expected)...)
			wantCode(t, res, code)
			if got := w.originMain(); got != want {
				t.Fatalf("origin moved to %s, want %s", got, want)
			}
		})
	}
}

package interpret

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperSharedOriginWake(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, nil)
	origin := mergeRemote(t, w.repo)
	w.createEpic(runEpic, store.PhaseClean, sourceCommand("deploy"))
	w.repo = mergeRepo(t)
	nodeGit(t, w.repo, "remote", "add", "origin", origin)
	w.createEpic(releaseSecondEpic, store.PhaseClean, sourceCommand("deploy"))
	host := &flakyHost{Host: hostexec.NewLocal()}
	w.runner.hosts = hostexec.Map{"": host}
	w.runner.afterFunc = func(time.Duration, func()) {}
	w.pass()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatalf("expected one shared decision: %s", w.logs)
	}
	first := w.fakes.steps.calls[0]
	w.endStep(first.ID, "done", "done", map[string]any{
		"status": "done", "reason": "wait for interface", "members": []string{},
		"reconsider": runClock().Add(time.Hour).Unix(),
	})
	w.pass()
	wake := func() {
		t.Helper()
		before := host.runs()
		w.runner.passDrives(t.Context())
		if n := host.runs() - before; n != 1 {
			t.Errorf("shared origin read %d times in one wake, want 1", n)
		}
	}
	wake()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatal("unchanged target reopened the wait")
	}
	head := mergeOriginCommit(t, origin, "interface")
	wake()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, head) {
		t.Fatalf("missed movement on the next wake: %s", w.logs)
	}
	// A checkout can leave the shared target during judgment. Its registered
	// destination alone is no longer enough to reuse the other's observation.
	other := t.TempDir()
	nodeGit(t, w.repo, "clone", "--bare", origin, other)
	nodeGit(t, w.repo, "remote", "set-url", "origin", other)
	newHead := mergeOriginCommit(t, other, "new-target")
	w.endStep(calls[1].ID, "done", "done", map[string]any{
		"status": "done", "reason": "ready", "members": []string{releaseSecondEpic},
	})
	w.pass()
	calls = w.fakes.steps.calls
	if len(calls) != 3 || !strings.Contains(calls[2].Prompt, newHead) ||
		!strings.Contains(calls[2].Prompt, head) || len(w.fakes.checks.calls) != 0 {
		t.Fatalf("lost one of the live targets or accepted a stale answer: %s", w.logs)
	}
}

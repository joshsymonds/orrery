package interpret

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// Both releases reach their first push against the same main. Run each
// recorded command through the real handler in a private Git worktree.
// Model answers and the initial clean reviews use the release fixture.
func TestOverlappingReleasePushes(t *testing.T) {
	const peer = "orrery-1a2b3c4/peer"
	w := newReleaseWorld(t, nil)
	w.runner.ending = w.s
	reviews := &releaseReviewers{}
	w.runner.reviewers = reviews
	w.reviewerList = defaultReleaseReviewer(t, true)
	origin := mergeRemote(t, w.repo)
	first := nodeEpicBranch(t, w.repo, "first.txt")
	nodeGit(t, w.repo, "branch", "-m", nodeBranchName, "epic/peer")
	second := nodeEpicBranch(t, w.repo, "second.txt")
	queueReviewedPush(t, w, peer, first)
	queueReviewedPush(t, w, runEpic, second)

	carryPush(t, w, 0, first, 0)
	carryPush(t, w, 1, second, 1)
	if got := nodeGit(t, origin, "rev-parse", "main"); got != first {
		t.Fatalf("stale push changed origin: %s", got)
	}
	stale := w.releaseVerifyRuns()
	if len(stale) != 1 || stale[0].Head != second || stale[0].Passed {
		t.Fatalf("stale evidence: %+v", stale)
	}
	round := w.generationID("integrator")
	if calls := w.integratorStarts(); len(calls) != 1 || calls[0].ID != round {
		t.Fatalf("unexpected merge work: %+v", calls)
	}
	merged := w.integrateCleanSaying(
		round,
		reviewSaid(true, "first.txt and second.txt have independent readers and the reviewed second.txt is unchanged"),
	)
	carryPush(t, w, 3, merged, 0)
	w.pass()
	for _, id := range []string{peer, runEpic} {
		if got := w.flowOf(id).Epic.Phase; got != "released" {
			t.Errorf("%s phase %s", id, got)
		}
	}
	if got := nodeGit(
		t,
		origin,
		"rev-parse",
		"main",
	); got != merged || !containsCommit(t, origin, first, got) ||
		!containsCommit(t, origin, second, got) {
		t.Fatalf("origin %s missing one of %s and %s", got, first, second)
	}
	history := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartReview)
	if len(history) != 2 || history[1].End != store.ReleaseCarriedEnd || history[1].Head != merged ||
		history[1].Start != second ||
		!history[1].Passed {
		t.Fatalf("review evidence: %+v", history)
	}
	if len(reviews.calls) != 2 || len(w.fakes.steps.calls) != 3 || len(w.fakes.checks.calls) != 4 {
		t.Fatalf(
			"reviews=%d model starts=%d commands=%d",
			len(reviews.calls),
			len(w.fakes.steps.calls),
			len(w.fakes.checks.calls),
		)
	}
	t.Logf(
		"two reviews, one merge gate and three push attempts. Origin contains %s and %s at %s",
		first,
		second,
		merged,
	)
}

func queueReviewedPush(t *testing.T, w *releaseWorld, id, tip string) {
	t.Helper()
	w.createEpic(id, store.PhaseClean, pushMainStep())
	if id == runEpic {
		activateMerge(w, tip)
	}
	prior := len(w.fakes.steps.calls)
	log := w.pass()
	starts := w.fakes.steps.calls
	if len(starts) != prior+1 || starts[prior].Revision != tip || starts[prior].Epic != id || !starts[prior].ReadOnly {
		t.Fatalf("expected one review of %s at %s: %s (%d calls)", id, tip, log, len(starts))
	}
	w.endStep(starts[prior].ID, "done", "done", map[string]any{"status": "done"})
	log = w.pass()
	if got := w.fakes.checks.calls; len(got) != prior+1 || got[prior].Epic != id || got[prior].Revision != tip {
		t.Fatalf("expected push at %s: %+v %s", tip, got, log)
	}
}

func carryPush(t *testing.T, w *releaseWorld, index int, tip string, want int) {
	t.Helper()
	calls := w.fakes.checks.calls
	if len(calls) <= index {
		t.Fatalf("missing push at %s: %+v %s", tip, calls, w.logs.String())
	}
	check := calls[index]
	if check.Revision != tip || len(check.Argv) < 3 || check.Argv[1] != releasestep.Command ||
		check.Argv[2] != releasestep.KindPushMain {
		t.Fatalf("unexpected command %+v", check)
	}
	dir := t.TempDir()
	nodeGit(t, w.repo, "worktree", "add", "-q", "--detach", dir, tip)
	t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	code := releasestep.Main(t.Context(), check.Argv[2:], &stdout, &stderr)
	if code != want || (code != 0 && !strings.Contains(stderr.String(), "prepared again")) {
		t.Fatalf("push %s exit %d: %s %s", tip, code, &stdout, &stderr)
	}
	t.Logf("push %s exit %d: %s%s", check.ID, code, &stdout, &stderr)
	w.endCheck(check.ID, code, stdout.String(), stderr.String())
	w.pass()
}

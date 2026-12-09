package kinds

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// lostRun returns the ended check with id that was lost at a restart while orreryd ran build.
func lostRun(id, build string) store.NodeCheck {
	return store.NodeCheck{ID: id, State: store.NodeEnded, NotRun: store.LostAtRestart, Build: build}
}

// TestReleaseStepLostAtRestartReruns: a release step that names a kind whose check was lost at a restart is not recorded
// as failed. Its check runs again under the rerun's id at the same position and from the same start, and a rerun whose
// check ended any other way is recorded under its own id. The owner's stop, a pause and the wait of a running rerun
// come before the rerun starts or is recorded, as they do before a first start.
func TestReleaseStepLostAtRestartReruns(t *testing.T) {
	t.Parallel()
	coded := releasingEpic(kindStep("push-main", "push a revert"), kindStep("tag", "delete the tag"))
	candidate := candidateRun(1, "cand-1")
	firstStep := attemptWorkID(1, "release 1")
	rerun := attemptWorkID(1, "release 1 rerun")
	secondStep := attemptWorkID(1, "release 2")
	secondRerun := attemptWorkID(1, "release 2 rerun")
	stopped := store.ReleaseRun{Part: store.ReleasePartStop, Attempt: 1}
	cases := []decideCase{
		{
			"a step whose check was lost at a restart starts its rerun at the same position and start",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Releases: []store.ReleaseRun{candidate},
				Checks: []store.NodeCheck{lostRun(firstStep, "b1")},
			},
			Action{Kind: ActStep, IDs: []string{rerun}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"a later step whose check was lost starts its rerun from the head of the step before it",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Releases: []store.ReleaseRun{candidate, passedStep(1)},
				Checks: []store.NodeCheck{lostRun(secondStep, "b1")},
			},
			Action{Kind: ActStep, IDs: []string{secondRerun}, Items: []string{"release 2", "cand-1"}},
		},
		{
			"a rerun whose check is running waits",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Releases: []store.ReleaseRun{candidate},
				Checks: []store.NodeCheck{
					lostRun(firstStep, "b1"), {ID: rerun, State: store.NodeRunning},
				},
			},
			Action{Kind: ActNone},
		},
		{
			"a rerun whose check passed is recorded under the rerun's id",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Releases: []store.ReleaseRun{candidate},
				Checks: []store.NodeCheck{
					lostRun(firstStep, "b1"), {ID: rerun, State: store.NodeEnded, Exit: 0},
				},
			},
			Action{Kind: ActRecord, IDs: []string{rerun}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"a rerun is not started when the owner stopped the release",
			releaseNode(1, "", ""),
			Rows{
				Epic: coded, Releases: []store.ReleaseRun{candidate, stopped},
				Checks: []store.NodeCheck{lostRun(firstStep, "b1")},
			},
			Action{
				Kind:   ActStop,
				Output: "release step 1 (push-main the release) did not start: the owner stopped the release",
			},
		},
		{
			"a rerun waits while the epic is paused",
			releaseNode(1, "", ""),
			Rows{
				Epic: releasingEpicPaused(coded), Releases: []store.ReleaseRun{candidate},
				Checks: []store.NodeCheck{lostRun(firstStep, "b1")},
			},
			Action{Kind: ActNone},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReleaseStepLostAgainStops: a rerun lost at a restart is compared with the loss just before it, by build. Under the
// same build the release stops, with an output that begins as a failed step's does and names both checks and the build.
// Under a different build the step reruns again, and only the loss and the one before it count.
func TestReleaseStepLostAgainStops(t *testing.T) {
	t.Parallel()
	coded := releasingEpic(kindStep("push-main", "push a revert"), kindStep("tag", "delete the tag"))
	candidate := candidateRun(1, "cand-1")
	ids := []string{
		attemptWorkID(1, "release 2"), attemptWorkID(1, "release 2 rerun"), attemptWorkID(1, "release 2 rerun rerun"),
	}
	rows := func(builds ...string) Rows {
		checks := make([]store.NodeCheck, 0, len(builds))
		for i, build := range builds {
			checks = append(checks, lostRun(ids[i], build))
		}
		return Rows{Epic: coded, Releases: []store.ReleaseRun{candidate, passedStep(1)}, Checks: checks}
	}

	same := Release{}.Decide(releaseNode(1, "", ""), rows("b1", "b1"))
	if same.Kind != ActStop {
		t.Fatalf("Decide after two losses under build b1 = %+v, want a stop", same)
	}
	prefix := "release step 2 (target origin) failed:\nlanded:\n- step 1 (target origin), undo: push a revert\n"
	if !strings.HasPrefix(same.Output, prefix) {
		t.Errorf("stop output = %q, want it to begin %q", same.Output, prefix)
	}
	for _, want := range []string{ids[0], ids[1], "b1", "lost at a restart", "rerunning changed nothing"} {
		if !strings.Contains(same.Output, want) {
			t.Errorf("stop output = %q, want it to name %q", same.Output, want)
		}
	}

	differ := Release{}.Decide(releaseNode(1, "", ""), rows("b1", "b2"))
	want := Action{Kind: ActStep, IDs: []string{ids[2]}, Items: []string{"release 2", "cand-1"}}
	if !reflect.DeepEqual(differ, want) {
		t.Errorf("Decide after losses under builds b1 and b2 = %+v, want %+v", differ, want)
	}

	again := Release{}.Decide(releaseNode(1, "", ""), rows("b1", "b2", "b2"))
	if again.Kind != ActStop || !strings.Contains(again.Output, ids[1]) || !strings.Contains(again.Output, ids[2]) {
		t.Errorf("Decide after losses under b1, b2 and b2 = %+v, want a stop naming the last two losses", again)
	}
}

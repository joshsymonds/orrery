package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// releaseTagOf runs a release of a push-main step and then a tag step whose check exits 0 with the stdout that stdout
// returns for the candidate, and returns the release tag the epic stores.
func releaseTagOf(t *testing.T, stdout func(candidate string) string) string {
	t.Helper()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep(), tagKindStep())
	w.pass()
	candidate := runAt(t, w.s, releaseNodePath).Revision
	w.endCheck(w.stepID(1), 0, "origin's main contains "+candidate+"\n", "")
	w.pass()
	w.endCheck(w.stepID(2), 0, stdout(candidate), "")
	w.pass()
	return w.flowOf(runEpic).Epic.ReleaseTag
}

// TestEpicReleaseVersionPushedTagIsStored: a tag step that pushed its tag at the candidate stores that tag's name as
// the epic's release tag, from the last fact its check printed.
func TestEpicReleaseVersionPushedTagIsStored(t *testing.T) {
	t.Parallel()
	got := releaseTagOf(t, func(candidate string) string {
		return "pushed signed annotated tag v0.1.2 at " + candidate + " to origin\n" +
			"tag v0.1.2 on origin peels to " + candidate + "\n" +
			"tag v0.1.2 is candidate " + candidate + "\n"
	})
	if got != "v0.1.2" {
		t.Errorf("release tag = %q, want the pushed tag v0.1.2", got)
	}
}

// TestEpicReleaseVersionFoundTagIsStored: a tag step that found an origin tag already holding the candidate stores that
// tag's name as the epic's release tag, though the tag peels to a newer commit than the candidate.
func TestEpicReleaseVersionFoundTagIsStored(t *testing.T) {
	t.Parallel()
	got := releaseTagOf(t, func(candidate string) string {
		return "tag v0.1.3 on origin peels to e4a9b2c\n" +
			"tag v0.1.3 contains candidate " + candidate + "\n" +
			"the postcondition held before the step, so nothing was done\n"
	})
	if got != "v0.1.3" {
		t.Errorf("release tag = %q, want the found tag v0.1.3", got)
	}
}

// TestEpicReleaseVersionNoTagStepStoresNone: a release with no tag step, whose only step passed, stores no release tag.
func TestEpicReleaseVersionNoTagStepStoresNone(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep())
	w.pass()
	candidate := runAt(t, w.s, releaseNodePath).Revision
	w.endCheck(w.stepID(1), 0, "origin's main contains "+candidate+"\n", "")
	w.pass()

	flow := w.flowOf(runEpic)
	if runs := releaseRunsOf(flow.Releases, store.ReleasePartStep); len(runs) != 1 || !runs[0].Passed {
		t.Fatalf("step runs = %+v, want the one step passed", runs)
	}
	if flow.Epic.ReleaseTag != "" {
		t.Errorf("release tag = %q, want none for a release with no tag step", flow.Epic.ReleaseTag)
	}
}

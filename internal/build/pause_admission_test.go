package build

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestPauseAdmissionKeepsReproductionJudge(t *testing.T) {
	t.Parallel()
	f, checks := newReproFixture(t)
	toReproGreen(f)
	endReproPassing(t, f, checks)
	id := reproJudgeID(passEpic, 1, f.task().Build, 0)
	f.steps.err = store.ErrChangePaused
	f.pass()
	if len(f.task().Notes) != 0 || guardGreenRuns(f) != 0 {
		t.Fatalf("paused judge recorded notes %q and started %d greens", f.task().Notes, guardGreenRuns(f))
	}
	f.steps.err = nil
	f.pass()
	if got := f.steps.starts[len(f.steps.starts)-1].ID; got != id {
		t.Fatalf("resumed with %q, want judge %q", got, id)
	}
}

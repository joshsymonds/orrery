package build

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// silentView returns the view of task 3 at implement on attempt 1, whose implementer step ended done with a return
// that does not parse, at head, after a previous no verdict whose key is previous.
func silentView(result, head, previous string) View {
	return View{
		Epic: decideEpic, Head: head,
		Task: store.EpicTask{Seq: 3, Version: 1, Build: store.TaskBuild{
			Stage: StageImplement, Base: "base", Attempt: 1, Rerun: 1, Step: "impl-step", Silent: previous,
		}},
		Step: &store.StepRow{ID: "impl-step", End: endDone, Result: result, Reason: "bad return"},
	}
}

// TestSilentImplementerIsComparedNotCounted: an implementer's no verdict reruns the unit while something changed since
// its previous no verdict, a new commit, another return, another attempt or another spec version, however many came
// before. Only one identical to the previous, at the same commit, spends the attempt, and its failure says so.
func TestSilentImplementerIsComparedNotCounted(t *testing.T) {
	t.Parallel()
	previous := silentKey(silentView("not json", "c1", ""))
	for name, view := range map[string]View{
		"a new commit":           silentView("not json", "c2", previous),
		"another return":         silentView("still not json", "c1", previous),
		"another attempt":        func() View { v := silentView("not json", "c1", previous); v.Task.Build.Attempt = 2; return v }(),
		"another spec version":   func() View { v := silentView("not json", "c1", previous); v.Task.Version = 2; return v }(),
		"no previous no verdict": silentView("not json", "c1", ""),
	} {
		got := decideImplement(view)
		want := view.Task.Build
		want.Rerun++
		want.Silent = silentKey(view)
		if got.Kind != ActMove || !reflect.DeepEqual(got.Next, want) {
			t.Errorf("no verdict after %s = %v %+v, want a rerun keeping its key", name, got.Kind, got.Next)
		}
	}
	got := decideImplement(silentView("not json", "c1", previous))
	want := Action{Kind: ActFail, Reason: "T3 implement gave no verdict, with the same return as its previous no " +
		"verdict and no new commit since, at c1: done: bad return"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the same no verdict at the same commit = %+v, want %+v", got, want)
	}
}

// TestSilentImplementerPassReruns: through the runner, an implementer that gives no verdict three times, with a new
// commit each time, reruns each time on its attempt, the third time included; a fourth no verdict identical to the third,
// with no new commit, climbs the task one rung with that fact as its failure.
func TestSilentImplementerPassReruns(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	identify(t, f.repo)
	guardStartImplementer(f)
	for rerun := range int64(3) {
		f.commitWork(fmt.Sprintf("package thing // round %d\n", rerun))
		f.setStep(passStep(StageImplement, 1, rerun), endDone, "not json")
		f.pass()
		build := f.task().Build
		if build.Attempt != 1 || build.Stage != StageImplement || build.Rerun != rerun+1 || len(f.task().Rungs) != 0 {
			t.Fatalf("no verdict %d: build = %+v, want a rerun at %d on attempt 1 with no rung", rerun+1, build,
				rerun+1)
		}
		if start := f.lastStart(); start.ID != passStep(StageImplement, 1, rerun+1) {
			t.Fatalf("no verdict %d: last start %s, want the implementer at rerun %d", rerun+1, start.ID, rerun+1)
		}
	}
	head := buildHead(t, ImplementWorktree(f.stateDir, passEpic, store.EpicTask{Seq: 1}))
	f.setStep(passStep(StageImplement, 1, 3), endDone, "not json")
	before := ladderClimbBefore(f, 1)
	f.pass()
	ladderClimbCheck(f, store.RungOf(before), store.MovedByUnit)
	if failure := f.task().Build.Failure; !strings.HasPrefix(failure, "T1 implement gave no verdict, with the same "+
		"return as its previous no verdict and no new commit since, at "+head+": done: ") {
		t.Errorf("task failure %q, want the repeat named with its commit", failure)
	}
}

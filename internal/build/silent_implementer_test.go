package build

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// silentView returns the view of task 3 at implement on attempt 1, whose implementer step ended done with a return
// that does not parse, at head, with the no verdicts earlier as its build's.
func silentView(result, head, earlier string) View {
	return View{
		Epic: decideEpic, Head: head, Tree: "tree-" + head,
		Task: store.EpicTask{Seq: 3, Version: 1, Build: store.TaskBuild{
			Stage: StageImplement, Base: "base", Attempt: 1, Rerun: 1, Step: "impl-step", NoVerdicts: earlier,
		}},
		Step: &store.StepRow{ID: "impl-step", End: endDone, Result: result, Reason: "bad return"},
	}
}

// TestSilentImplementerIsComparedNotCounted: an implementer's no verdict reruns the unit while it differs from every
// earlier one by an engine fact, a new commit, another end or status, another attempt or another spec version,
// however many came before. One that repeats any earlier one, at the same commit, spends the attempt and its failure
// says so, however its return and reason are worded, since those are the model's text and differ on every try.
func TestSilentImplementerIsComparedNotCounted(t *testing.T) {
	t.Parallel()
	earlier := withSeen("", "impl-step-0", implementerNoVerdictKey(silentView("not json", "c1", "")))
	changed := func(change func(*View)) View {
		view := silentView("not json", "c1", earlier)
		change(&view)
		return view
	}
	for name, view := range map[string]View{
		"a new commit":          silentView("not json", "c2", earlier),
		"another end":           changed(func(v *View) { v.Step.End = endReturned }),
		"another status":        changed(func(v *View) { v.Step.Status = "blocked" }),
		"another attempt":       changed(func(v *View) { v.Task.Build.Attempt = 2 }),
		"another spec version":  changed(func(v *View) { v.Task.Version = 2 }),
		"no earlier no verdict": silentView("not json", "c1", ""),
	} {
		got := decideImplement(view)
		want := view.Task.Build
		want.Rerun++
		want.NoVerdicts = withSeen(view.Task.Build.NoVerdicts, "impl-step", implementerNoVerdictKey(view))
		if got.Kind != ActMove || !reflect.DeepEqual(got.Next, want) {
			t.Errorf("no verdict after %s = %v %+v, want a rerun keeping its key", name, got.Kind, got.Next)
		}
	}
	reworded := silentView("still not json, worded otherwise", "c1", earlier)
	reworded.Step.Reason = "another bad return"
	got := decideImplement(reworded)
	want := Action{Kind: ActFail, Reason: "T3 implement gave no verdict, ending as impl-step-0 did, with the same " +
		"status and no change to its worktree's tree since, at tree tree-c1: done: another bad return"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("an otherwise worded no verdict at the same commit = %+v, want %+v", got, want)
	}
	unread := silentView("not json", "c1", withSeen("", "impl-step-0", implementerNoVerdictKey(func() View {
		v := silentView("not json", "c1", "")
		v.Tree = treeUnread + "impl-step-0"
		return v
	}())))
	unread.Tree = treeUnread + "impl-step"
	if got := decideImplement(unread); got.Kind != ActMove {
		t.Errorf("a no verdict whose tree could not be read, after one whose tree could not be read either, = %v, "+
			"want a rerun, since an unread tree never matches", got.Kind)
	}
	amended := silentView("not json", "c2", earlier)
	amended.Tree = "tree-c1"
	if got := decideImplement(amended); got.Kind != ActFail {
		t.Errorf("a no verdict at a new commit with the same tree = %+v, want the attempt spent", got)
	}
	alternating := silentView("not json", "c1",
		withSeen(earlier, "impl-step-1", implementerNoVerdictKey(silentView("not json", "c2", ""))))
	if got := decideImplement(
		alternating,
	); got.Kind != ActFail ||
		!strings.Contains(got.Reason, "ending as impl-step-0") {
		t.Errorf("a no verdict at c1 after ones at c1 and c2 = %+v, want the attempt spent naming impl-step-0", got)
	}
}

// TestSilentImplementerPassReruns: through the runner, an implementer that gives no verdict three times, with a new
// commit each time, reruns each time on its attempt, the third time included; a fourth no verdict with the same end at
// the third's commit, whose return is worded otherwise, climbs the task one rung with that fact as its failure.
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
	tree := buildRun(t, ImplementWorktree(f.stateDir, passEpic, store.EpicTask{Seq: 1}), "rev-parse", "HEAD^{tree}")
	f.setStep(passStep(StageImplement, 1, 3), endDone, "still not json")
	before := ladderClimbBefore(f, 1)
	f.pass()
	ladderClimbCheck(f, store.RungOf(before), store.MovedByUnit)
	want := "T1 implement gave no verdict, ending as " + passStep(StageImplement, 1, 2) +
		" did, with the same status and no change to its worktree's tree since, at tree " + tree + ": done: "
	if failure := f.task().Build.Failure; !strings.HasPrefix(failure, want) {
		t.Errorf("task failure %q, want the repeat named with its tree", failure)
	}
}

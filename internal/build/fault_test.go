package build

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// faultNow is the clock a fault decision is made at.
func faultNow() time.Time {
	return time.Unix(1700000000, 0)
}

// faultView returns the view of task 3 with build and fault, read at faultNow.
func faultView(build store.TaskBuild, fault store.TaskFault) View {
	return View{Epic: decideEpic, Now: faultNow(), Task: store.ChangeTask{Seq: 3, Build: build, Fault: fault}}
}

// faultRerunOf returns the free rerun of build after failures whose keys are keys, the last the one this rerun follows,
// waiting wait from faultNow.
func faultRerunOf(build store.TaskBuild, wait time.Duration, keys ...string) Action {
	next := build
	next.Rerun++
	return Action{Kind: ActFault, Next: next, Fault: &store.TaskFault{
		Position: buildPosition(store.ChangeTask{Seq: 3}, next), Keys: keys, At: faultNow(), Wait: wait,
	}}
}

// restartedRerun returns the free rerun a restart's end gives a unit, moving the build to next with no wait, read at the
// zero time a decide case's view has.
func restartedRerun(next store.TaskBuild) Action {
	return Action{Kind: ActFault, Next: next, Fault: &store.TaskFault{
		Position: buildPosition(store.ChangeTask{}, next), Keys: []string{next.Stage + " restarted"},
	}}
}

// A unit whose start failed spends no attempt on any stage: it reruns free under its next rerun, with the failure
// stored as the task's fault, and its rerun waits faultWait.
func TestStartFaultRerunsEveryUnitFree(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, build := range []store.TaskBuild{
		{Stage: StageRed, Base: decideBranch},
		{Stage: StageImplement, Base: decideBranch, Attempt: 1, Refs: refsSnapshot},
		{Stage: StageOrchestrate, Base: decideBranch, Attempt: 3, Rerun: 2, Decisions: 1, Step: "impl-step"},
		{Stage: StageGreen, Base: decideBranch, Attempt: 2, RedRun: "red-run", Revision: "rev"},
		{Stage: StageReview, Base: decideBranch, Attempt: 1, Revision: "rev", GatePos: 1},
		{Stage: StageVerify, Base: decideBranch, Attempt: 1, Revision: "rev", FindingPos: 2},
		{Stage: StageDesign, Base: decideBranch, Attempt: 1, Revision: "rev"},
	} {
		got := startFault(faultView(build, store.TaskFault{}), boom)
		want := faultRerunOf(build, faultWait, build.Stage+" start")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s start fault = %+v, want %+v", build.Stage, got, want)
		}
	}
}

// The no-progress backstop: a failure of the same kind on the same unit as one a free rerun of the unit followed, while
// the build stands where the last free rerun moved it, parks the task for the planner with the failure in full and
// which rerun it repeated. The comparison is by the unit's stage and the fault's kind, never the error's text, so a
// failure whose grant id, process id, port and time differ on every try is the same failure.
func TestStartFaultRepeatedWithNoisyTextsParksForThePlanner(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 2, Refs: refsSnapshot}
	first := startFault(faultView(build, store.TaskFault{}),
		errors.New("grant Q3XK7PZL: start step first-id: spawn refused: pid 4411 on 127.0.0.1:40213 at 12:00:01"))
	if first.Kind != ActFault {
		t.Fatalf("first start fault = %+v, want a free rerun", first)
	}
	if want := []string{"implement start"}; !slices.Equal(first.Fault.Keys, want) {
		t.Fatalf("stored fault keys = %q, want %q", first.Fault.Keys, want)
	}
	second := "grant M9TB2WQA: start step second-id: spawn refused: pid 5120 on 127.0.0.1:38877 at 12:01:02"
	got := startFault(faultView(first.Next, *first.Fault), errors.New(second))
	parked := first.Next
	parked.Held = HeldParked
	want := Action{Kind: ActPark, Next: parked, Reason: "T3 implement failed on its free rerun as it failed before " +
		"free rerun 1 of the 1 since the build moved onto this unit, with nothing changed between them, so the " +
		"reruns did not cure it, and orreryd does not run it again until the park is retried: implement did not " +
		"start: " + second}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("repeated start fault = %+v, want %+v", got, want)
	}
}

// One failure is one key by either path: a build's start error and a step the engine ended failed because its session
// did not start are both start faults, so a step fault after a start error of the same unit is a repeat.
func TestStartFaultAndStepStartFaultAreOneFailure(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageReview, Base: decideBranch, Attempt: 1, Revision: "rev"}
	first := startFault(faultView(build, store.TaskFault{}), errors.New("pool closed"))
	got := stepFault(faultView(first.Next, *first.Fault),
		&store.StepRow{ID: "s", End: "failed", Fault: store.StepFaultStart, Reason: "spawn: exit 1"})
	if got.Kind != ActPark || !strings.HasSuffix(got.Reason, "review did not start: spawn: exit 1") {
		t.Errorf("step start fault after a start error = %+v, want a park naming the step's failure", got)
	}
}

// Work between two failures is a change: an implement unit whose worktree's tree differs from the tree at the failure
// before reruns free again, and one at the same tree parks.
func TestFaultOfImplementComparesItsTree(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	step := &store.StepRow{ID: "impl-step", End: "failed", Fault: store.StepFaultGrant, Reason: "grant ended"}
	view := faultView(build, store.TaskFault{})
	view.Tree = "tree-a"
	first := stepFault(view, step)
	if first.Kind != ActFault {
		t.Fatalf("first fault = %+v, want a free rerun", first)
	}
	moved := faultView(first.Next, *first.Fault)
	moved.Tree = "tree-b"
	if got := stepFault(moved, step); got.Kind != ActFault {
		t.Errorf("fault at a new tree = %+v, want a free rerun", got)
	}
	same := faultView(first.Next, *first.Fault)
	same.Tree = "tree-a"
	if got := stepFault(same, step); got.Kind != ActPark {
		t.Errorf("fault at the same tree = %+v, want a park", got)
	}
}

// A fault on an implement unit whose tree could not be read is compared by its kind alone, since the unread tree names
// a step of its own on every rerun: the second such fault parks.
func TestFaultOfImplementWithAnUnreadTreeComparesItsKind(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	step := &store.StepRow{ID: "impl-step", End: "failed", Fault: store.StepFaultGrant, Reason: "grant ended"}
	view := faultView(build, store.TaskFault{})
	view.Tree = treeUnread + "impl-step-0"
	first := stepFault(view, step)
	again := faultView(first.Next, *first.Fault)
	again.Tree = treeUnread + "impl-step-1"
	if got := stepFault(again, step); got.Kind != ActPark {
		t.Errorf("second fault with an unread tree = %+v, want a park", got)
	}
}

// A unit the engine's restart ended reruns free at once, and a second restart of the same unit with nothing changed,
// as an orreryd that runs out of memory on every run of it gives, parks the task for the planner.
func TestRestartedUnitRerunsAtOnceThenParksWhenItRepeats(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageReview, Base: decideBranch, Attempt: 1, Revision: "rev"}
	first := restartUnit(faultView(build, store.TaskFault{}))
	if want := faultRerunOf(build, 0, "review restarted"); !reflect.DeepEqual(first, want) {
		t.Fatalf("first restart = %+v, want %+v", first, want)
	}
	got := restartUnit(faultView(first.Next, *first.Fault))
	const ended = "review was ended by a restart: orreryd restarted while it ran"
	if got.Kind != ActPark || !strings.HasSuffix(got.Reason, ended) {
		t.Errorf("second restart = %+v, want a park for the planner", got)
	}
}

// Failures that alternate settle: a unit whose free reruns followed failure A and then failure B, failing A again on
// its next free rerun, has repeated a failure its reruns did not cure, so the task parks for the planner naming the
// first rerun, though A differs from B, the last.
func TestStartFaultAlternatingWithAnEarlierRerunsFailureParks(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageReview, Base: decideBranch, Attempt: 1, Revision: "rev"}
	grant := &store.StepRow{ID: "s", End: "failed", Fault: store.StepFaultGrant, Reason: "grant ended"}
	first := startFault(faultView(build, store.TaskFault{}), errors.New("pool closed"))
	second := stepFault(faultView(first.Next, *first.Fault), grant)
	if second.Kind != ActFault || !slices.Equal(second.Fault.Keys, []string{"review start", "review grant"}) {
		t.Fatalf("second fault = %+v, want a free rerun keeping both failures", second)
	}
	third := startFault(faultView(second.Next, *second.Fault), errors.New("pool closed again"))
	parked := second.Next
	parked.Held = HeldParked
	want := Action{Kind: ActPark, Next: parked, Reason: "T3 review failed on its free rerun as it failed before free " +
		"rerun 1 of the 2 since the build moved onto this unit, with nothing changed between them, so the reruns did " +
		"not cure it, and orreryd does not run it again until the park is retried: review did not start: pool " +
		"closed again"}
	if !reflect.DeepEqual(third, want) {
		t.Errorf("third start fault = %+v, want %+v", third, want)
	}
}

// A free rerun's unit that fails again in a new way reruns free again, waiting twice as long, up to faultWaitMost. A
// fault recorded at another position is no previous rerun of this unit: the same text there reruns with faultWait.
func TestStartFaultNewFailureDoublesTheWaitAndAStaleFaultIsNoRepeat(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageReview, Base: decideBranch, Attempt: 1, Rerun: 1, Revision: "rev"}
	at := buildPosition(store.ChangeTask{Seq: 3}, build)
	boom := errors.New("boom")
	cases := []struct {
		name  string
		fault store.TaskFault
		want  Action
	}{
		{
			name:  "a new failure on the rerun's unit doubles the wait",
			fault: store.TaskFault{Position: at, Keys: []string{"review grant"}, Wait: 2 * time.Minute},
			want:  faultRerunOf(build, 4*time.Minute, "review grant", "review start"),
		},
		{
			name: "the doubled wait stops at faultWaitMost",
			fault: store.TaskFault{
				Position: at,
				Keys:     []string{"review grant"},
				Wait:     20 * time.Minute,
			},
			want: faultRerunOf(build, faultWaitMost, "review grant", "review start"),
		},
		{
			name: "the same failure recorded at another position is no repeat",
			fault: store.TaskFault{
				Position: "g0 implement a1 r1 p0 f0 d0", Keys: []string{"review start"},
			},
			want: faultRerunOf(build, faultWait, "review start"),
		},
	}
	for _, tc := range cases {
		if got := startFault(faultView(build, tc.fault), boom); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: start fault = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// A step the engine ended failed naming a fault reruns its unit free on every unit that reads a step's end, where a
// failed step with no fault keeps the unit's own handling.
func TestDecideStepFaultRerunsEachUnitFree(t *testing.T) {
	t.Parallel()
	faulted := func(id string) *store.StepRow {
		return &store.StepRow{
			ID: id, End: "failed", Fault: store.StepFaultGrant, Reason: "run gate of step " + id + ": grant ended",
		}
	}
	implement := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	review := store.TaskBuild{Stage: StageReview, Base: decideBranch, Attempt: 1, Revision: "rev"}
	orchestrate := store.TaskBuild{Stage: StageOrchestrate, Base: decideBranch, Attempt: 1, Step: orchImplStep}
	verify := store.TaskBuild{Stage: StageVerify, Base: decideBranch, Attempt: 1, Revision: "rev", GreenRun: "green"}
	design := store.TaskBuild{Stage: StageDesign, Base: decideBranch, Attempt: 1, Revision: "rev"}
	green := store.TaskBuild{Stage: StageGreen, Base: decideBranch, Attempt: 1, Revision: "rev", RedRun: "red-run"}
	repro := &store.NodeCheck{
		ID: RunID(
			decideEpic,
			store.ChangeTask{Seq: 3, Evidence: evidence.Item{Kind: evidence.KindTest}},
			unitRepro,
			1,
			0,
		),
		State: store.NodeEnded,
	}
	runDecideCases(t, Decide, []decideCase{
		{
			name: "an implementer whose gate's grant ended reruns free",
			view: View{
				Epic: decideEpic, Now: faultNow(), Step: faulted("impl-step"),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: faultRerunOf(implement, faultWait, "implement grant"),
		},
		{
			name: "an implementer that failed with no fault climbs",
			view: View{Epic: decideEpic, Step: &store.StepRow{ID: "impl-step", End: "failed", Reason: "exited"},
				Task: store.ChangeTask{Seq: 3, Build: implement}},
			want: Action{Kind: ActFail, Reason: "failed: exited"},
		},
		{
			name: "a review whose Continue could not be sent reruns free",
			view: View{
				Epic: decideEpic, Now: faultNow(), ReviewGates: []string{"lint"},
				Task: store.ChangeTask{Seq: 3, Build: review},
				Step: &store.StepRow{ID: "review-step", End: "failed", Fault: store.StepFaultContinue, Reason: "gone"},
			},
			want: faultRerunOf(review, faultWait, "review continue"),
		},
		{
			name: "an orchestrator that never started reruns free and settles nothing",
			view: View{
				Epic: decideEpic, Now: faultNow(), Returned: orchReturned(),
				Task: store.ChangeTask{Seq: 3, Build: orchestrate},
				Step: &store.StepRow{ID: "orch-step", End: "failed", Fault: store.StepFaultStart, Reason: "spawn"},
			},
			want: faultRerunOf(orchestrate, faultWait, "orchestrate start"),
		},
		{
			name: "a verifier whose gate's grant ended reruns free",
			view: View{
				Epic: decideEpic, Now: faultNow(), Step: faulted("verify-step"),
				Task: store.ChangeTask{Seq: 3, Build: verify, Reviews: verifyReviews(1, "", "")},
			},
			want: faultRerunOf(verify, faultWait, "verify grant"),
		},
		{
			name: "a design judge whose Continue could not be sent reruns free",
			view: View{
				Epic: decideEpic,
				Now:  faultNow(),
				Task: store.ChangeTask{Seq: 3, Kind: store.TaskKindDesign, Build: design},
				Step: &store.StepRow{ID: "design-step", End: "failed", Fault: store.StepFaultContinue, Reason: "gone"},
			},
			want: faultRerunOf(design, faultWait, "design continue"),
		},
		{
			name: "a reproduction judge that never started reruns its unit free",
			view: View{
				Epic:  decideEpic,
				Now:   faultNow(),
				Repro: repro,
				ReproJudges: []store.StepRow{
					{ID: "judge-step", End: "failed", Fault: store.StepFaultStart, Reason: "spawn"},
				},
				Task: store.ChangeTask{Seq: 3, Build: green, Evidence: evidence.Item{Kind: evidence.KindTest}},
			},
			want: faultRerunOf(green, faultWait, "green start"),
		},
	})
}

// A unit a free rerun moved waits out its rerun's wait before it begins, and begins once the wait has passed.
func TestDecideFaultWaitsOutItsRerunsWait(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageReview, Base: decideBranch, Attempt: 1, Rerun: 1, Revision: "rev"}
	fault := store.TaskFault{
		Position: buildPosition(store.ChangeTask{Seq: 3}, build), Keys: []string{"review start"},
		At: faultNow(), Wait: time.Minute,
	}
	at := func(after time.Duration) View {
		view := faultView(build, fault)
		view.ReviewGates = []string{"lint"}
		view.Now = faultNow().Add(after)
		return view
	}
	start := Action{Kind: ActStartStep, Unit: StageReview, ID: StepID(decideEpic, 3, StageReview, 1, 1, 0, 0)}
	moved := at(0)
	moved.Task.Build.GatePos = 1
	moved.ReviewGates = []string{"lint", "floor"}
	begun := at(0)
	begun.Step = &store.StepRow{ID: "review-step"}
	paused := at(0)
	paused.Paused = true
	runDecideCases(t, Decide, []decideCase{
		{name: "before the wait has passed it backs off for the rest", view: at(20 * time.Second),
			want: Action{Kind: ActBackoff, Wait: 40 * time.Second}},
		{name: "once the wait has passed the unit starts", view: at(time.Minute), want: start},
		{name: "a build that moved since starts at once", view: moved,
			want: Action{Kind: ActStartStep, Unit: StageReview, ID: StepID(decideEpic, 3, StageReview, 1, 1, 1, 0)}},
		{name: "a unit that has begun waits on its step", view: begun, want: Action{Kind: ActNone}},
		{name: "a paused epic starts nothing and arms no wake", view: paused, want: Action{Kind: ActNone}},
	})
}

// faultClock is a Runner's clock in a test, which the test moves on.
type faultClock struct{ at time.Time }

func (c *faultClock) now() time.Time { return c.at }

// faultTimers is a Runner's afterFunc and Wake in a test: each armed wake is kept with its wait, and the test runs it.
type faultTimers struct {
	waits []time.Duration
	armed []func()
	woken [][]string
}

func (ft *faultTimers) after(d time.Duration, f func()) {
	ft.waits = append(ft.waits, d)
	ft.armed = append(ft.armed, f)
}

func (ft *faultTimers) wake(epics []string) { ft.woken = append(ft.woken, epics) }

// faultSeams gives f's runner a clock the test moves and timers the test runs, and returns them.
func faultSeams(f *passFixture) (*faultClock, *faultTimers) {
	clock, timers := &faultClock{at: passClock()}, &faultTimers{}
	f.runner.now, f.runner.afterFunc, f.runner.wake = clock.now, timers.after, timers.wake
	return clock, timers
}

// expectNoClimb fails the test unless task 1 is open at attempt with no rung written.
func expectNoClimb(f *passFixture, attempt int64) {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Attempt != attempt || len(task.Rungs) != 0 {
		f.t.Errorf("task status %q attempt %d rungs %+v, want it open at attempt %d with no climb",
			task.Status, task.Build.Attempt, task.Rungs, attempt)
	}
}

// TestPassStartErrorRerunsFreeAfterItsWait: a red run the evidence refuses climbs nothing. Its unit reruns free under
// its next rerun, the pass arms one wake for when its wait ends, and passes before then start nothing. Once the clock
// passes the wait, the next pass starts the rerun.
func TestPassStartErrorRerunsFreeAfterItsWait(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t, suppliedPlan())
	clock, timers := faultSeams(f)
	f.evidence.err = fmt.Errorf("refused: %w", enginehost.ErrEvidenceRefused)
	f.pass()
	if got := len(f.evidence.runs); got != 1 {
		t.Fatalf("RunTask calls = %d, want 1", got)
	}
	expectNoClimb(f, 0)
	task := f.task()
	if task.Build.Stage != StageRed || task.Build.Rerun != 1 || task.Build.Failure != "" {
		t.Errorf("build stage %q rerun %d failure %q, want red at rerun 1 with no failure",
			task.Build.Stage, task.Build.Rerun, task.Build.Failure)
	}
	if want := []string{"red start"}; !slices.Equal(task.Fault.Keys, want) {
		t.Errorf("task fault keys %q, want %q", task.Fault.Keys, want)
	}
	if !slices.Equal(timers.waits, []time.Duration{faultWait}) {
		t.Fatalf("armed waits %v, want one of %v", timers.waits, faultWait)
	}

	clock.at = clock.at.Add(faultWait - time.Second)
	f.pass()
	if got := len(f.evidence.runs); got != 1 || len(timers.waits) != 1 {
		t.Fatalf("before the wait: RunTask calls %d, armed waits %v, want 1 and the one wake already armed",
			got, timers.waits)
	}
	timers.armed[0]()
	if !reflect.DeepEqual(timers.woken, [][]string{{passEpic}}) {
		t.Fatalf("woken %v, want the epic woken once", timers.woken)
	}

	f.evidence.err = nil
	clock.at = clock.at.Add(time.Second)
	f.pass()
	if got, want := f.lastRun().id, f.runID(StageRed, 0, 1); got != want {
		t.Errorf("rerun's run %s, want %s", got, want)
	}
	expectNoClimb(f, 0)
}

// TestPassRepeatedStartErrorParksForThePlanner: the same start error on the free rerun as the one it followed neither
// reruns again nor climbs: the task parks held parked, and the epic's planner park of class task wakes the planner
// with the error and the free rerun it repeated.
func TestPassRepeatedStartErrorParksForThePlanner(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t, suppliedPlan())
	clock, _ := faultSeams(f)
	f.evidence.err = fmt.Errorf("refused: %w", enginehost.ErrEvidenceRefused)
	f.pass()
	clock.at = clock.at.Add(faultWait)
	f.pass()
	if got := len(f.evidence.runs); got != 2 {
		t.Fatalf("RunTask calls = %d, want the first run and its free rerun", got)
	}
	expectNoClimb(f, 0)
	if got := f.task().Build.Held; got != HeldParked {
		t.Errorf("build held %q, want %q", got, HeldParked)
	}
	park := f.task().Park
	if !strings.Contains(park.Reason, "failed on its free rerun as it failed before free rerun 1 of the 1") ||
		!strings.HasSuffix(park.Reason, "red did not start: refused: evidence run is refused") {
		t.Errorf("task park %q, want the repeated failure named", park.Reason)
	}
	if park.Class != store.ParkClassTask {
		t.Errorf("park class %q, want %q", park.Class, store.ParkClassTask)
	}
	if !slices.ContainsFunc(f.pendingTriggers(), func(id string) bool { return strings.HasPrefix(id, "park:") }) {
		t.Errorf("pending triggers %v, want the park's trigger that wakes the planner", f.pendingTriggers())
	}
	clock.at = clock.at.Add(faultWaitMost)
	f.pass()
	if got := len(f.evidence.runs); got != 2 {
		t.Errorf("RunTask calls after the park = %d, want no third run", got)
	}
}

// TestPassImplementerGrantFaultRerunsFreeAfterItsWait: an implementer step the engine ended failed because its gate's
// pool grant ended spends no attempt: the implementer reruns under its next rerun once the wait has passed.
func TestPassImplementerGrantFaultRerunsFreeAfterItsWait(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	clock, timers := faultSeams(f)
	first := passStep(StageImplement, 1, 0)
	f.steps.rows[first] = store.StepRow{
		ID: first, End: "failed", Fault: store.StepFaultGrant, Workspace: f.steps.rows[first].Workspace,
		Reason: "run gate of step " + first + ": enginehost: gate ended without its grant",
	}
	f.pass()
	expectNoClimb(f, 1)
	if got := f.task().Build.Rerun; got != 1 {
		t.Errorf("build rerun %d, want 1", got)
	}
	if got := len(f.steps.starts); got != 1 || !slices.Equal(timers.waits, []time.Duration{faultWait}) {
		t.Fatalf("Start calls %d, armed waits %v, want no second start yet and one wake armed", got, timers.waits)
	}
	clock.at = clock.at.Add(faultWait)
	f.pass()
	if got, want := f.lastStart().ID, passStep(StageImplement, 1, 1); len(f.steps.starts) != 2 || got != want {
		t.Errorf("Start calls %d, last %s, want a second start of %s", len(f.steps.starts), got, want)
	}
	expectNoClimb(f, 1)
}

// TestPassLostDependencyWakesThePlannerOnceAndKeepsWaiting: a build waiting, after its orchestrator's after_tasks, on a
// task that is not a task of the epic climbs no rung and starts nothing. The pass wakes the planner with
// `T1 waits after T2 (after_tasks), which <why>` under a lost: trigger, keeps the build waiting with the loss in its
// failure, and a second pass wakes the planner no more.
func TestPassLostDependencyWakesThePlannerOnceAndKeepsWaiting(t *testing.T) {
	t.Parallel()
	f, _ := ladderCarryFixture(t, StageImplement, 1)
	f.setBuild(store.TaskBuild{
		Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base, Held: HeldWaiting, After: "2",
		Failure: "the orchestrator's note",
	})
	f.pass()
	f.pass()
	const cause = "T1 waits after T2 (after_tasks), which is not a task of the epic"
	triggers, err := f.store.TurnTriggers(f.ctx, passEpic, 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	var lost []store.EpicTrigger
	for _, trigger := range triggers {
		if strings.HasPrefix(trigger.ID, "lost:") {
			lost = append(lost, trigger)
		}
	}
	if len(lost) != 1 || lost[0].Cause != cause || lost[0].State != "pending" {
		t.Errorf("lost triggers %+v, want one pending with the cause %q", lost, cause)
	}
	expectNoClimb(f, 1)
	task := f.task()
	if task.Build.Held != HeldWaiting || task.Build.Failure != "the orchestrator's note; "+cause {
		t.Errorf("build held %q failure %q, want it still waiting with the loss after the note", task.Build.Held,
			task.Build.Failure)
	}
	if got := len(f.steps.starts); got != 0 {
		t.Errorf("Start calls %d, want none while the build waits", got)
	}
}

// A Runner arms one wake per task while one is armed, its wake calls Wake with the epic and clears the mark, and a
// Runner with no Wake arms none.
func TestWakeAfterArmsOneWakePerTask(t *testing.T) {
	t.Parallel()
	timers := &faultTimers{}
	r := New(Config{Wake: timers.wake})
	r.afterFunc = timers.after
	r.wakeAfter("acme/one", 1, time.Minute)
	r.wakeAfter("acme/one", 1, time.Minute)
	r.wakeAfter("acme/one", 2, 2*time.Minute)
	if !slices.Equal(timers.waits, []time.Duration{time.Minute, 2 * time.Minute}) {
		t.Fatalf("armed waits %v, want one for each task", timers.waits)
	}
	timers.armed[0]()
	r.wakeAfter("acme/one", 1, 3*time.Minute)
	if !reflect.DeepEqual(timers.woken, [][]string{{"acme/one"}}) || len(timers.waits) != 3 {
		t.Errorf("woken %v, armed waits %v, want the epic woken once and task 1 armed again", timers.woken,
			timers.waits)
	}
	quiet := &faultTimers{}
	none := New(Config{})
	none.afterFunc = quiet.after
	none.wakeAfter("acme/one", 1, time.Minute)
	if len(quiet.waits) != 0 {
		t.Errorf("a Runner with no Wake armed %v", quiet.waits)
	}
}

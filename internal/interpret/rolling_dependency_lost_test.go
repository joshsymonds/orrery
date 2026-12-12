package interpret

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// lostTask returns task seq of turn 1 with status, which a dependency that is lost has.
func lostTask(seq int64, status string) store.ChangeTask {
	return store.ChangeTask{Seq: seq, Turn: 1, Status: status}
}

// lostDependent returns the open task T2 of turn 1, which has not started and depends on T1.
func lostDependent() store.ChangeTask {
	dependent := openTask(2, 1)
	dependent.DependsOn = []int64{1}
	return dependent
}

// lostRows returns the rows of an epic whose T1 has status, whose T2 waits on T1 and whose T3 depends on nothing, with
// the build children of T2 and T3 running.
func lostRows(status string) kinds.Rows {
	tasks := []store.ChangeTask{lostTask(1, status), lostDependent(), openTask(3, 1)}
	return rowsOf([]store.EpicTurn{turnAt(1, "work")}, tasks,
		runningPlan(0),
		running(childOf("plan/build/T2", 0, 2, 1, 2)),
		running(childOf("plan/build/T3", 0, 3, 1, 3)),
	)
}

// wakesOf returns the wake actions of acts.
func wakesOf(acts []Action) []Action {
	var wakes []Action
	for _, act := range acts {
		if act.Kind == ActWake {
			wakes = append(wakes, act)
		}
	}
	return wakes
}

// TestRollingIntegrateLostDependencyWakesPlanner: the open task T2 has not started and depends on T1, which is lost.
// Its running build child gives no run and no gap, but the wake of the trigger `T2 lost dependency T1: <why>`, so the
// planner decides what becomes of T2. Once the epic holds that trigger, T2 waits with no action. An unrelated open
// task T3 with no dependency gets its run either way.
func TestRollingIntegrateLostDependencyWakesPlanner(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status string
		why    string
	}{
		{name: "failed dependency", status: "failed", why: "it failed"},
		{name: "dependency that ended as a gap", status: store.TaskGap, why: "it ended as a gap"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := lostRows(tc.status)
			id, cause := kinds.LostTrigger(decideEpic, lostDependent(), lostTask(1, tc.status), tc.why)
			if want := "T2 lost dependency T1: " + tc.why; cause != want ||
				!strings.HasPrefix(id, kinds.LostTriggerPrefix) {
				t.Fatalf(
					"LostTrigger = %q, %q, want an id under %q and the cause %q",
					id,
					cause,
					kinds.LostTriggerPrefix,
					want,
				)
			}
			acts := Decide(rollingFlow(), rows, integrateKinds(scripted{}))
			want := Action{
				Kind: ActWake, Path: "plan/build/T2", Task: 2, Trigger: &store.NodeTrigger{ID: id, Cause: cause},
			}
			wakes := wakesOf(acts)
			if !reflect.DeepEqual(wakes, []Action{want}) {
				t.Fatalf("wakes = %+v, want %+v", wakes, want)
			}
			if hasRunAt(acts, "plan/build/T2") {
				t.Errorf("Decide = %+v, want no run for T2, whose dependency is lost", acts)
			}
			if !hasRunAt(acts, "plan/build/T3") {
				t.Errorf("Decide = %+v, want T3, which has no dependency, run", acts)
			}

			rows.Woken = []string{id}
			acts = Decide(rollingFlow(), rows, integrateKinds(scripted{}))
			if got := wakesOf(acts); len(got) != 0 {
				t.Errorf("with the trigger held, wakes = %+v, want none", got)
			}
			if hasRunAt(acts, "plan/build/T2") {
				t.Errorf("with the trigger held, Decide = %+v, want T2 still waiting", acts)
			}
			if !hasRunAt(acts, "plan/build/T3") {
				t.Errorf("with the trigger held, Decide = %+v, want T3 run", acts)
			}
		})
	}
}

// hasRunAt reports whether acts hand a run of the node at path.
func hasRunAt(acts []Action, path string) bool {
	for _, act := range acts {
		if act.Kind == ActRun && act.Path == path {
			return true
		}
	}
	return false
}

// TestRollingIntegrateLostDependencyWakeCarried: carrying the wake of T2 over a real store adds its trigger pending, with
// its cause, and leaves T2 open on its first rung with no gap rung. TriggerIDs then names the trigger, and carrying the
// same wake again adds nothing more.
func TestRollingIntegrateLostDependencyWakeCarried(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, planBuildPin())
	plan := runPlan("complete")
	plan.Tasks[1].DependsOn = []string{"first"}
	completeTurn(t, s, plan)
	runner := newRunner(s, &fakePlanner{}, &fakeBuilder{})

	task := epicOf(t, s).Tasks[1]
	if task.Seq != 2 || !reflect.DeepEqual(task.DependsOn, []int64{1}) || task.Build.Attempt != 0 {
		t.Fatalf("task = %+v, want open T2 at attempt 0 depending on T1", task)
	}
	id, cause := kinds.LostTrigger(runEpic, task, epicOf(t, s).Tasks[0], "it failed")
	act := Action{
		Kind: ActWake, Path: "plan/build/T2", Task: task.Seq, Trigger: &store.NodeTrigger{ID: id, Cause: cause},
	}
	for range 2 {
		if err := runner.carry(ctx, epicOf(t, s), act); err != nil {
			t.Fatalf("carry of the wake: %v", err)
		}
	}

	waiting := epicOf(t, s).Tasks[1]
	if waiting.Status != taskOpen || waiting.Build.Attempt != 0 {
		t.Errorf("task = %+v, want T2 still open at attempt 0", waiting)
	}
	for _, rung := range waiting.Rungs {
		if rung.Outcome == store.RungGapped {
			t.Errorf("task rungs = %+v, want no rung ended as a gap", waiting.Rungs)
		}
	}
	if got := lostTriggerCauses(t, s, id); !reflect.DeepEqual(got, []string{"T2 lost dependency T1: it failed"}) {
		t.Errorf("pending triggers %s = %q, want the one trigger naming T1", id, got)
	}
	ids, err := s.TriggerIDs(ctx, runEpic, kinds.LostTriggerPrefix)
	if err != nil {
		t.Fatalf("TriggerIDs: %v", err)
	}
	if !reflect.DeepEqual(ids, []string{id}) {
		t.Errorf("TriggerIDs = %q, want [%q]", ids, id)
	}
}

// lostTriggerCauses returns the causes of the pending triggers of the test epic whose id is id.
func lostTriggerCauses(t *testing.T, s *store.Store, id string) []string {
	t.Helper()
	triggers, err := s.TurnTriggers(context.Background(), runEpic, 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	var causes []string
	for _, trigger := range triggers {
		if trigger.ID == id {
			causes = append(causes, trigger.Cause)
		}
	}
	return causes
}

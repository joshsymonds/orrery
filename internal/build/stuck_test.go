package build

import (
	"errors"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// errStuckOverlay is the error the no-progress tests fail an action with, as a host that refuses a path fails it.
var errStuckOverlay = errors.New("create temporary index directory: node: path lies outside the agent's roots")

// TestStuckBookFindsOnlyARepeatWithNothingChanged: a failure is a repeat only when a failed action of the task since its
// build last moved was the same action, with the same error once normalized, over the same build. An error that differs
// only by a pid, a port, a temporary path or a grant id is the same error, and a failure that alternates with another
// repeats the earlier one. A first failure, another error, another exit, another action, a moved build and a task
// forgotten after progress are not, and an action that noted no failure keeps the earlier ones.
func TestStuckBookFindsOnlyARepeatWithNothingChanged(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageGreen, Attempt: 1}
	moved := store.TaskBuild{Stage: StageGreen, Attempt: 2}
	fail := func(b *stuckBook, action string, err error, at store.TaskBuild) bool {
		b.note("e", 1, action, err)
		_, stuck := b.settle("e", 1, at)
		return stuck
	}
	other := errors.New("another error")
	for _, tc := range []struct {
		name string
		run  func(*stuckBook) bool
		want bool
	}{
		{"first failure", func(b *stuckBook) bool { return fail(b, "overlay", errStuckOverlay, build) }, false},
		{"same failure again", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			return fail(b, "overlay", errStuckOverlay, build)
		}, true},
		{"another error", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			return fail(b, "overlay", other, build)
		}, false},
		{"the same error with another pid, port, temporary path and grant id", func(b *stuckBook) bool {
			fail(b, "overlay", errors.New("grant Q3XK7PZL: spawn pid 4411 on 127.0.0.1:40213 in /tmp/hold123: refused"),
				build)
			return fail(b, "overlay",
				errors.New("grant M9TB2WQA: spawn pid 5120 on 127.0.0.1:38877 in /tmp/hold987: refused"), build)
		}, true},
		{"another exit", func(b *stuckBook) bool {
			fail(b, "overlay", errors.New("gate exited 1"), build)
			return fail(b, "overlay", errors.New("gate exited 137"), build)
		}, false},
		{"a failure that alternates with another repeats the earlier one", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			fail(b, "overlay", other, build)
			return fail(b, "overlay", errStuckOverlay, build)
		}, true},
		{"another action", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			return fail(b, "pin", errStuckOverlay, build)
		}, false},
		{"moved build", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			return fail(b, "overlay", errStuckOverlay, moved)
		}, false},
		{"forgotten after progress", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			b.forget("e", 1)
			return fail(b, "overlay", errStuckOverlay, build)
		}, false},
		{"an action between that noted nothing", func(b *stuckBook) bool {
			fail(b, "overlay", errStuckOverlay, build)
			if _, stuck := b.settle("e", 1, build); stuck {
				return true
			}
			return fail(b, "overlay", errStuckOverlay, build)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.run(&stuckBook{}); got != tc.want {
				t.Errorf("stuck = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestTaskWhoseActionFailsAgainUnchangedParksForThePlanner: an action of task 1 that fails, and then fails again with the
// same error while the task's build is as it was, parks the task held parked with a planner park whose reason names the
// action and its error, so the planner is woken. The first failure parks nothing.
func TestTaskWhoseActionFailsAgainUnchangedParksForThePlanner(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	r := f.runner
	view := func() View { return View{Task: f.task()} }

	r.failed(f.ctx, passEpic, 1, "make reproduction overlay", errStuckOverlay)
	r.afterAction(f.ctx, f.epic(), view())
	if epic := f.epic(); epic.Parked != "" {
		t.Fatalf("after one failure the epic is parked %q, want it waiting for the next pass", epic.Parked)
	}

	r.failed(f.ctx, passEpic, 1, "make reproduction overlay", errStuckOverlay)
	r.afterAction(f.ctx, f.epic(), view())
	want := fmt.Sprintf("T1 makes no progress: make reproduction overlay failed again with its build unchanged: %s",
		errStuckOverlay)
	if park := f.task().Park; park.Reason != want || park.Class != store.ParkClassTask {
		t.Fatalf("task 1 parked %q as %q, want %q as %q", park.Reason, park.Class, want, store.ParkClassTask)
	}
	if epic := f.epic(); epic.Parked != "" {
		t.Errorf("epic parked %q, want the epic unparked: a task park is kept on its task", epic.Parked)
	}
	if held := f.task().Build.Held; held != HeldParked {
		t.Errorf("task build held %q, want %q", held, HeldParked)
	}
}

// TestFailedNotesNoUnreachableHost: a failure because the epic's host does not answer is logged but not noted, so a host
// that is down for a while parks none of the tasks on it.
func TestFailedNotesNoUnreachableHost(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	r := f.runner
	down := fmt.Errorf("snapshot refs: %w", holderhost.ErrUnreachable)
	for range 3 {
		r.failed(f.ctx, passEpic, 1, "snapshot refs", down)
		r.afterAction(f.ctx, f.epic(), View{Task: f.task()})
	}
	if epic := f.epic(); epic.Parked != "" {
		t.Fatalf("epic parked %q, want no park for a host that does not answer", epic.Parked)
	}
}

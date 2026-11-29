package build

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// stuckKey names one task of one epic.
type stuckKey struct {
	epic string
	seq  int64
}

// stuckFailure is a failed action of a task that left the task's build as it was: the build when it failed, the action
// that failed, and its error's text.
type stuckFailure struct {
	build  store.TaskBuild
	action string
	err    string
}

// stuckBook watches for a task that makes no progress: an action of its build that fails in a way that leaves the build as
// it was, so the next pass takes the same action again. pending holds the failure reported during the action a pass is
// taking for each task, and last the failure of the task's previous action that failed.
type stuckBook struct {
	mu      sync.Mutex
	pending map[stuckKey]stuckFailure
	last    map[stuckKey]stuckFailure
}

// note records that action failed with err for task seq of epic during the action under way.
func (b *stuckBook) note(epic string, seq int64, action string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = map[stuckKey]stuckFailure{}
	}
	b.pending[stuckKey{epic, seq}] = stuckFailure{action: action, err: err.Error()}
}

// settle takes the failure noted during the action a pass just took for task seq of epic, whose build was build when the
// action began. It returns that failure and true when it repeats the task's previous failure exactly, the same action
// with the same error over the same build, so nothing changed between them; the task is then forgotten. A new failure
// becomes the task's previous one, and an action that noted none leaves the previous one as it is.
func (b *stuckBook) settle(epic string, seq int64, build store.TaskBuild) (stuckFailure, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := stuckKey{epic, seq}
	failure, noted := b.pending[key]
	if !noted {
		return stuckFailure{}, false
	}
	delete(b.pending, key)
	failure.build = build
	if previous, seen := b.last[key]; seen && reflect.DeepEqual(previous, failure) {
		delete(b.last, key)
		return failure, true
	}
	if b.last == nil {
		b.last = map[stuckKey]stuckFailure{}
	}
	b.last[key] = failure
	return stuckFailure{}, false
}

// forget drops what the book holds for task seq of epic, whose build has moved.
func (b *stuckBook) forget(epic string, seq int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, stuckKey{epic, seq})
	delete(b.last, stuckKey{epic, seq})
}

// failed logs err, the failure of action for task seq of epic, and notes it as a failure that leaves the task's build as
// it was, so a pass that meets it again with nothing changed parks the task for the planner (see afterAction). A host
// that does not answer is not noted: its coming back is progress the book cannot see, and every task on it would park.
func (r *Runner) failed(ctx context.Context, epic string, seq int64, action string, err error) {
	if err == nil {
		return
	}
	r.report(ctx, epic, seq, action, err)
	if errors.Is(err, holderhost.ErrUnreachable) {
		return
	}
	r.stuck.note(epic, seq, action, err)
}

// afterAction follows an action a pass took for the task of view, which changed nothing in the store. When the action
// failed exactly as the task's previous failed action did, with its build unchanged, the task is making no progress: a
// pass would only take the action again. The task then parks held parked with a planner park whose reason names the
// action and its error, so the planner is woken to decide what to do, and the task waits for it.
func (r *Runner) afterAction(ctx context.Context, epic store.EpicRow, view View) {
	seq, from := view.Task.Seq, view.Task.Build
	failure, stuck := r.stuck.settle(epic.ID, seq, from)
	if !stuck {
		return
	}
	next := from
	next.Held = HeldParked
	reason := fmt.Sprintf("%s makes no progress: %s failed again with its build unchanged: %s",
		taskLabel(seq), failure.action, failure.err)
	r.written(ctx, epic.ID, seq, "park task that makes no progress",
		r.store.ParkTask(ctx, epic.ID, seq, from, next, store.ParkClassTask, reason, r.now()))
}

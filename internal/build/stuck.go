package build

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// stuckKey names one task of one epic.
type stuckKey struct {
	epic string
	seq  int64
}

// stuckFailure is a failed action of a task that left the task's build as it was: the build when it failed, the action
// that failed, its error's text, and that text as failtext.NormalizeKeepingExits reads it, which two failures are
// compared by, since a pid, a port, a temporary path or a grant id in an error differs on every try of one failure.
type stuckFailure struct {
	build      store.TaskBuild
	action     string
	err        string
	normalized string
}

// repeats reports whether failure is other again: the same action over the same build, with the same normalized error.
func (failure stuckFailure) repeats(other stuckFailure) bool {
	return failure.action == other.action && failure.normalized == other.normalized && failure.build == other.build
}

// stuckBook watches for a task that makes no progress: an action of its build that fails in a way that leaves the build as
// it was, so a later pass takes the same action again. pending holds the failure reported during the action a pass is
// taking for each task, and earlier every failure of the task's actions since its build last moved, oldest first.
type stuckBook struct {
	mu      sync.Mutex
	pending map[stuckKey]stuckFailure
	earlier map[stuckKey][]stuckFailure
}

// note records that action failed with err for task seq of epic during the action under way.
func (b *stuckBook) note(epic string, seq int64, action string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = map[stuckKey]stuckFailure{}
	}
	b.pending[stuckKey{epic, seq}] = stuckFailure{
		action: action, err: err.Error(), normalized: failtext.NormalizeKeepingExits(err.Error()),
	}
}

// settle takes the failure noted during the action a pass just took for task seq of epic, whose build was build when the
// action began. It returns that failure and true when it repeats any failure of the task since its build last moved
// (stuckFailure.repeats), not only the last, so failures that alternate settle too: nothing changed between them, and
// the task is then forgotten. A new failure joins the task's earlier ones, and an action that noted none leaves them as
// they are.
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
	if slices.ContainsFunc(b.earlier[key], failure.repeats) {
		delete(b.earlier, key)
		return failure, true
	}
	if b.earlier == nil {
		b.earlier = map[stuckKey][]stuckFailure{}
	}
	b.earlier[key] = append(b.earlier[key], failure)
	return failure, false
}

// forget drops what the book holds for task seq of epic, whose build has moved.
func (b *stuckBook) forget(epic string, seq int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, stuckKey{epic, seq})
	delete(b.earlier, stuckKey{epic, seq})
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
// failed as one of the task's failed actions since its build last moved did, with its build unchanged, the task is
// making no progress: a
// pass would only take the action again. The task then parks held parked with a planner park whose reason names the
// action and its error, so the planner is woken to decide what to do, and the task waits for it. A waiting build ends
// its try instead, and the orchestrator decides: a park would replace its wait, and its release would start a writer
// with the resume never made. afterAction returns the problem, and whether it moved the build on.
func (r *Runner) afterAction(ctx context.Context, epic store.ChangeRow, view View) (string, bool) {
	seq, from := view.Task.Seq, view.Task.Build
	failure, stuck := r.stuck.settle(epic.ID, seq, from)
	if !stuck {
		if failure.err != "" {
			return failure.action + ": " + failure.err, false
		}
		return "", false
	}
	reason := fmt.Sprintf("%s makes no progress: %s failed again with its build unchanged: %s",
		taskLabel(seq), failure.action, failure.err)
	if from.Held == HeldWaiting {
		return reason, r.fail(ctx, epic, view, Action{Kind: ActFail, Reason: reason})
	}
	next := from
	next.Held = HeldParked
	r.written(ctx, epic.ID, seq, "park task that makes no progress",
		r.store.ParkTask(ctx, epic.ID, seq, from, next, store.ParkClassTask, reason, r.now()))
	return reason, false
}

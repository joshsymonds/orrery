package build

import (
	"context"
	"reflect"

	"github.com/joshsymonds/orrery/internal/store"
)

// TaskUpdate names the runnable children of a single interpreter decision.
// Only the interpreter can extend an active drive to newly eligible tasks.
type TaskUpdate struct {
	Change store.ChangeRow
	Tasks  []int64
}

type taskUpdates struct {
	initial store.ChangeRow
	next    <-chan TaskUpdate
}

type taskUpdatesKey struct{}

// WithTaskUpdates scopes the interpreter's live decisions to one PassTasks
// call. An update racing the end of the call is covered by the drive's wake.
func WithTaskUpdates(ctx context.Context, initial store.ChangeRow, next <-chan TaskUpdate) context.Context {
	return context.WithValue(ctx, taskUpdatesKey{}, taskUpdates{initial, next})
}

// Admission is tied to the assignment that the interpreter actually passed.
// In particular, a planner can replace an unstarted task's dependencies while
// the drive is waiting on the branch or on a proof slot.
func (d *taskDrive) dispatch(ctx context.Context, update TaskUpdate) {
	if !sameBuildSource(update.Change, d.epic) {
		return
	}
	for _, seq := range update.Tasks {
		task, ok := taskOf(update.Change, seq)
		if !ok || !d.current(task) {
			continue
		}
		// The action bound limits a single pass. An explicit fresh
		// interpreter decision gives this assignment another turn.
		delete(d.actions, seq)
		if d.reading[seq] || d.queued[seq] {
			d.woken[seq] = task
			continue
		}
		if d.observed[seq].Problem != "" {
			continue
		}
		d.advance(ctx, seq)
	}
}

func sameBuildSource(before, now store.ChangeRow) bool {
	return before.ID == now.ID && before.Repository == now.Repository && before.Host == now.Host &&
		before.Phase == now.Phase && before.Base == now.Base && before.StoredBase == now.StoredBase &&
		before.Candidate == now.Candidate
}

func (d *taskDrive) current(task store.ChangeTask) bool {
	current, ok := taskOf(d.epic, task.Seq)
	return ok && reflect.DeepEqual(current, task)
}

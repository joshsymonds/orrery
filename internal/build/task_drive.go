package build

import (
	"context"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// Limit simultaneous task judgments per build drive. This bounds waiting on
// proof services. Each physical operation still needs its own admission.
const taskProofReaders = 4

// A taskDrive owns the branch and all build actions for one PassTasks call.
// A proof read may run the stage driver, including its durable work, with
// the same fleet owner and cancellation as its parent. Only the drive uses
// the returned view. No task can be queued and reading at the same time.
type taskDrive struct {
	r        *Runner
	epic     store.ChangeRow
	tip      string
	stale    bool
	report   store.BuildPass
	observed map[int64]store.BuildObservation
	actions  map[int64]int
	pending  []store.ChangeTask
	queued   map[int64]bool
	woken    map[int64]store.ChangeTask
	reading  map[int64]bool
	ready    chan taskRead
	readers  sync.WaitGroup
}

type taskRead struct {
	epic store.ChangeRow
	task store.ChangeTask
	view View
	err  error
}

func newTaskDrive(r *Runner, epic store.ChangeRow, tip string, report store.BuildPass) *taskDrive {
	return &taskDrive{
		r: r, epic: epic, tip: tip, report: report,
		observed: make(map[int64]store.BuildObservation), actions: make(map[int64]int),
		queued: make(map[int64]bool), woken: make(map[int64]store.ChangeTask),
		reading: make(map[int64]bool), ready: make(chan taskRead, taskProofReaders),
	}
}

func (d *taskDrive) run(ctx context.Context, seqs []int64) {
	// Even a store failure or shutdown must join admitted work before the
	// interpreter settles the durable host call. Every reader has a result slot.
	defer d.readers.Wait()
	updates, ok := ctx.Value(taskUpdatesKey{}).(taskUpdates)
	if !ok {
		updates.initial = d.epic
	}
	d.dispatch(ctx, TaskUpdate{Change: updates.initial, Tasks: seqs})
	for !d.stale && len(d.reading) > 0 {
		select {
		case <-ctx.Done():
			return
		case update, open := <-updates.next:
			if !open {
				updates.next = nil
				continue
			}
			if !d.refresh(ctx) {
				return
			}
			d.dispatch(ctx, update)
		case result := <-d.ready:
			if !d.refresh(ctx) {
				return
			}
			d.complete(ctx, result)
		}
	}
}

func (d *taskDrive) complete(ctx context.Context, result taskRead) {
	seq := result.task.Seq
	delete(d.reading, seq)
	fresh, woken := d.woken[seq]
	delete(d.woken, seq)
	d.resume(ctx, result)
	// A running receipt can end after its read but before the drive has
	// consumed the result. Revisit that wait once for the coalesced wake.
	waiting := d.observed[seq].Waiting != "" && !result.view.proofWaiting
	if woken && d.current(fresh) && (!d.current(result.task) || waiting) {
		d.advance(ctx, seq)
	}
	for len(d.pending) > 0 && len(d.reading) < taskProofReaders {
		next := d.pending[0]
		d.pending = d.pending[1:]
		delete(d.queued, next.Seq)
		if replacement, ok := d.woken[next.Seq]; ok {
			delete(d.woken, next.Seq)
			next = replacement
		}
		if d.current(next) {
			d.advance(ctx, next.Seq)
		}
	}
}

func (d *taskDrive) refresh(ctx context.Context) bool {
	if ctx.Err() != nil || d.report.Problem != "" {
		return false
	}
	current, err := d.r.store.Epic(ctx, d.epic.ID)
	if err != nil {
		d.report.Problem = fmt.Sprintf("read epic %s: %v", d.epic.ID, err)
		return false
	}
	if !sameBuildSource(d.epic, current) || current.Branch != d.epic.Branch ||
		current.Paused != d.epic.Paused || current.Parked != d.epic.Parked {
		// A post-action refresh also fences the rest of the initial dispatch
		// and any queued readers. Only the next drive may use the new source.
		if (current.Paused || current.Parked != "") && sameBuildSource(d.epic, current) &&
			current.Branch == d.epic.Branch {
			d.reportHeld(current)
		}
		d.stale = true
		return false
	}
	d.epic = current
	return true
}

// A hold retires this drive. The caller still needs an explicit wait
// for each unfinished assignment, even when its result was discarded.
func (d *taskDrive) reportHeld(current store.ChangeRow) {
	for _, task := range current.Tasks {
		if (d.reading[task.Seq] || d.queued[task.Seq]) && d.current(task) {
			d.observed[task.Seq] = Observation(task, current.Base, "", waitForRelease)
		}
	}
}

// Advance a single task until it waits, needs a proof read or yields at
// the existing per-task action bound. Starts and branch effects stay serial.
func (d *taskDrive) advance(ctx context.Context, seq int64) {
	for !d.stale && d.actions[seq] < maxActions && d.report.Problem == "" && ctx.Err() == nil {
		task, ok := taskOf(d.epic, seq)
		if !ok || task.Status != taskOpen || kinds.Ended(d.epic.Phase) || d.epic.Phase == store.PhaseHeld {
			return
		}
		if d.proofRead(task) {
			d.enqueue(ctx, task)
			return
		}
		view, err := d.r.view(ctx, d.epic, task, d.tip)
		if !d.apply(ctx, task, view, err) {
			return
		}
	}
}

func (d *taskDrive) proofRead(task store.ChangeTask) bool {
	_, bound := d.r.proofStages.StageService.(enginehost.TaskProofResolver)
	return bound && task.Build.Held == "" && !d.epic.Paused && d.epic.Parked == "" && !task.Park.Parked() &&
		(task.Build.Stage == StageRed || task.Build.Stage == StageGreen)
}

func (d *taskDrive) enqueue(ctx context.Context, task store.ChangeTask) {
	if len(d.reading) == taskProofReaders {
		d.pending = append(d.pending, task)
		d.queued[task.Seq] = true
		return
	}
	d.reading[task.Seq] = true
	read := taskRead{epic: d.epic, task: task}
	d.readers.Go(func() {
		read.view, read.err = d.r.view(ctx, read.epic, task, d.tip)
		d.ready <- read
	})
}

// A sibling's progress can change the Change revision without invalidating
// this proof. Compare the actual assignment and authority after the wait.
// In particular a replacement can have the same TaskBuild cursor.
func (d *taskDrive) resume(ctx context.Context, read taskRead) {
	if d.epic.Paused || d.epic.Parked != "" || !d.current(read.task) {
		return
	}
	if d.apply(ctx, read.task, read.view, read.err) {
		d.advance(ctx, read.task.Seq)
	}
}

func (d *taskDrive) apply(ctx context.Context, task store.ChangeTask, view View, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	o, acted := d.r.passTask(ctx, d.epic, task, view, err)
	d.observed[task.Seq] = o
	if !acted {
		return false
	}
	d.report.Moved = true
	d.actions[task.Seq]++
	return d.refresh(ctx)
}

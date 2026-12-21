package interpret

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// The phases an epic condition of a standing wait holds at, besides the closed phases (waitHolds).
const (
	phaseReleased = "released"
	phaseDone     = "done"
)

// waitHolds reports whether an epic condition of a standing wait holds once the epic it names is in phase: the epic is
// released, done, ended_with_gaps, verifying (its release has landed, so it counts as released), or closed.
func waitHolds(phase string) bool {
	switch phase {
	case phaseReleased, phaseDone, phaseEndedWithGaps, store.PhaseVerifying:
		return true
	}
	return store.IsClosedPhase(phase)
}

// passWaits judges the standing wait of every epic, whatever epics the pass names (see passEpics). Each epic condition
// of a wait names an epic, and the condition holds once that epic's phase holds it (waitHolds). A task condition names a
// task of the waiting epic, and holds once that task is integrated (passTask). When a condition holds at a sight the wait
// has not woken the planner for, the store adds the wait's pending trigger and records the sight (Store.WakeWait), so the
// same sight wakes the planner no second time. A read that fails is logged, and the next pass judges the waits again. The
// ref conditions of the waits are read on their own moments, without a pass waiting on them (see passRefs).
func (r *Runner) passWaits(ctx context.Context) {
	waits, err := r.store.StandingWaits(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list standing waits", "err", err)
		return
	}
	if len(waits) == 0 {
		return
	}
	epics, err := r.store.Epics(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list epics", "err", err)
		return
	}
	phases := make(map[string]string, len(epics))
	for _, epic := range epics {
		phases[epic.ID] = epic.Phase
	}
	for _, wait := range waits {
		for i, condition := range wait.Until {
			if condition.Task != 0 {
				r.passTask(ctx, wait, i)
				continue
			}
			phase, known := phases[condition.Epic]
			if !known || !waitHolds(phase) || wait.SawPhase(i, phase) {
				continue
			}
			if err = r.store.WakeWait(ctx, wait.Epic, wait.Seq, i, phase, true, r.now()); err != nil {
				r.logger.ErrorContext(ctx, "wake the planner for a standing wait", "epic", wait.Epic, "err", err)
			}
		}
	}
	r.passRefs(ctx, waits, epics, r.refMoment(ctx, phases))
}

// refMoment reports whether a moment has passed since the pass before this one, a moment that reads the ref conditions
// of every standing wait: a release step has passed on any epic, or an epic has moved into a phase that holds a wait
// (waitHolds). The first pass that judges the waits is a moment as well, and so is one whose count the store cannot give,
// so no moment is missed. The pass then records what it saw, for the next pass to compare with.
func (r *Runner) refMoment(ctx context.Context, phases map[string]string) bool {
	released, err := r.store.PassedReleaseRuns(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "count passed release runs", "err", err)
		return true
	}
	moment := !r.refJudged || released != r.refReleased
	for epic, phase := range phases {
		if prev, known := r.refPhases[epic]; waitHolds(phase) && (!known || prev != phase) {
			moment = true
		}
	}
	r.refPhases, r.refReleased, r.refJudged = phases, released, true
	return moment
}

// refKey names a standing wait, by its epic and its seq, for the checks its ref conditions were last read at.
type refKey struct {
	epic string
	seq  int64
}

// passRefs starts a read of the ref conditions of each wait a read is due for (startReads), so the pass never waits on
// origin. A read is due when a wait is judged for the first time, which covers its store and orreryd's start, when its
// check count has moved since the read last made for it, and at a moment (refMoment). A wait with a condition that could
// not be read is read no more (waitUnread).
func (r *Runner) passRefs(ctx context.Context, waits []store.Wait, epics []store.ChangeRow, moment bool) {
	rows := make(map[string]store.ChangeRow, len(epics))
	for _, epic := range epics {
		rows[epic.ID] = epic
	}
	standing := make(map[refKey]bool, len(waits))
	for _, wait := range waits {
		key := refKey{epic: wait.Epic, seq: wait.Seq}
		standing[key] = true
		epic, ok := rows[wait.Epic]
		if !ok || !hasRefCondition(wait) {
			continue
		}
		checks, read := r.refChecks[key]
		if read && !moment && checks == wait.Checks {
			continue
		}
		r.refChecks[key] = wait.Checks
		if waitUnread(wait) {
			continue
		}
		r.startReads(ctx, epic, wait)
	}
	for key := range r.refChecks {
		if !standing[key] {
			delete(r.refChecks, key)
		}
	}
}

// startReads starts the read of each ref condition of wait that has no read under way, each on a goroutine of its own
// (readRef), so each condition has one read under way at a time. A condition whose read is under way is due again once
// that read ends: the pass forgets the wait's check count, so the next pass reads the condition again, and the read that
// ends wakes the epic for that pass (readRef).
func (r *Runner) startReads(ctx context.Context, epic store.ChangeRow, wait store.Wait) {
	due := false
	for i, condition := range wait.Until {
		if !isRefCondition(condition) {
			continue
		}
		if !r.refLocks.beginRead(refRead{epic: wait.Epic, seq: wait.Seq, i: i}) {
			due = true
			continue
		}
		// The read is not the pass's (hostexec.OffPass), so a host call it makes is not one the pass made. It is not
		// cancelled with the pass's, so a shutdown does not cut a read short and record the cut as the condition's failure,
		// which would stop the reads of that wait for good.
		go r.readRef(hostexec.OffPass(ctx), epic, wait.Seq, i, condition)
	}
	if due {
		delete(r.refChecks, refKey{epic: wait.Epic, seq: wait.Seq})
	}
}

// readRef reads the ref condition at index i of the wait seq of epic, and records what the read saw (Store.WakeWait).
// It runs on its own goroutine. The read holds the lock of its checkout, so two reads of one checkout run one after the
// other, and it takes the wait as the store holds it then: a wait that is no longer standing, or that a read made
// unreadable, is not read. A reading that holds the condition, or says it could not be read, wakes the planner when the
// wait's last reading was neither. When the read ends, it wakes epic if the pass found the condition due again while the
// read ran (see startReads).
func (r *Runner) readRef(ctx context.Context, epic store.ChangeRow, seq int64, i int, condition store.WaitCondition) {
	read := refRead{epic: epic.ID, seq: seq, i: i}
	defer func() {
		if r.refLocks.endRead(read) {
			r.Wake([]string{epic.ID})
		}
	}()
	unlock := r.refLocks.lock(epic.Host + "\x00" + condition.Repository)
	defer unlock()
	wait, found, err := r.store.StandingWait(ctx, epic.ID)
	if err != nil {
		r.logger.ErrorContext(ctx, "read standing wait for a ref condition", "epic", epic.ID, "err", err)
		return
	}
	if !found || wait.Seq != seq || i >= len(wait.Until) || !isRefCondition(wait.Until[i]) || waitUnread(wait) {
		return
	}
	prev := ""
	if i < len(wait.Seen) {
		prev = wait.Seen[i]
	}
	sight, readErr := r.waitRefs.Read(ctx, epic, condition)
	reading, holdsOrUnread := refReadingOf(sight, readErr)
	wake := holdsOrUnread && !store.ReadingWakes(prev)
	if err = r.store.WakeWait(ctx, epic.ID, seq, i, reading, wake, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "record the reading of a ref condition", "epic", epic.ID, "seq", seq, "err", err)
	}
}

// refReadingOf returns the reading a read of a ref condition makes, as its wait keeps it, and whether that reading is one
// that may wake the planner: a reading that holds the condition, and one that says it could not be read, are, and a reading
// that does not hold is not.
func refReadingOf(sight RefSight, err error) (string, bool) {
	switch {
	case err != nil:
		return store.UnreadReading(err.Error()), true
	case sight.Holds:
		return store.HeldReading(sight.Detail), true
	default:
		return store.NotHeldReading(sight.Detail), false
	}
}

// isRefCondition reports whether condition is a ref condition, one that names neither an epic nor a task of the waiting
// epic. Only a ref condition is read (readRef).
func isRefCondition(condition store.WaitCondition) bool {
	return condition.Epic == "" && condition.Task == 0
}

// hasRefCondition reports whether one of wait's conditions is a ref condition.
func hasRefCondition(wait store.Wait) bool {
	return slices.ContainsFunc(wait.Until, isRefCondition)
}

// taskIntegratedSight is the sight a task condition of a standing wait records once its task is integrated.
const taskIntegratedSight = "integrated"

// taskFailed and taskGap are the statuses of a task that failed and that ended as a gap, as the store keeps them.
const (
	taskFailed = "failed"
	taskGap    = store.TaskGap
)

// passTask judges condition i of wait, a task condition: when its task is integrated (taskIntegrated) and the wait has
// not woken the planner for that sight, the store adds the wait's pending trigger and records the sight (Store.WakeWait).
// A read that fails is logged, and the next pass judges the condition again.
func (r *Runner) passTask(ctx context.Context, wait store.Wait, i int) {
	if wait.SawPhase(i, taskIntegratedSight) {
		return
	}
	task := wait.Until[i].Task
	integrated, err := r.taskIntegrated(ctx, wait.Epic, task)
	if err != nil {
		r.logger.ErrorContext(ctx, "read a task of a standing wait", "epic", wait.Epic, "task", task, "err", err)
		return
	}
	if !integrated {
		return
	}
	if err = r.store.WakeWait(ctx, wait.Epic, wait.Seq, i, taskIntegratedSight, true, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "wake the planner for a standing wait", "epic", wait.Epic, "err", err)
	}
}

// taskIntegrated reports whether task seq of epic is integrated, as kinds reads a task a build waits on (dependencyState):
// the task is neither failed nor a gap, its batch's integrate run ended and composed it, and no failed batch left it
// stranded. Only a failed batch can strand a task, so the stranded tasks are read (strandedRead) only when the task's
// batch failed. While that read is not ready, the task is not yet integrated, and the next pass judges it again.
func (r *Runner) taskIntegrated(ctx context.Context, epic string, seq int64) (bool, error) {
	flow, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return false, fmt.Errorf("read epic %s: %w", epic, err)
	}
	tasks := make(map[int64]*store.ChangeTask, len(flow.Epic.Tasks))
	splits := make(store.TaskSplits)
	for i := range flow.Epic.Tasks {
		task := &flow.Epic.Tasks[i]
		tasks[task.Seq] = task
		if task.SplitFrom != 0 {
			splits[task.SplitFrom] = append(splits[task.SplitFrom], task.Seq)
		}
	}
	for parent := range splits {
		if tasks[parent] == nil || tasks[parent].Status != store.TaskSplit {
			delete(splits, parent)
		}
	}
	for _, leaf := range splits.Resolve([]int64{seq}) {
		if tasks[leaf] == nil {
			return false, nil
		}
		if ok, leafErr := r.leafIntegrated(ctx, flow, tasks[leaf]); leafErr != nil || !ok {
			return false, leafErr
		}
	}
	return true, nil
}

func (r *Runner) leafIntegrated(ctx context.Context, flow store.EpicFlow, task *store.ChangeTask) (bool, error) {
	seq := task.Seq
	if task.Status == taskFailed || task.Status == taskGap || task.Status == store.TaskSplit || task.Batch == "" {
		return false, nil
	}
	j := slices.IndexFunc(flow.Runs, func(run store.NodeRun) bool {
		return run.Kind == kindIntegrate && run.Path == task.Batch
	})
	if j < 0 || flow.Runs[j].State != store.NodeEnded || !composedBy(flow.Runs[j], seq) {
		return false, nil
	}
	if flow.Runs[j].Outcome != outcomeFailed {
		return true, nil
	}
	stranded, ready, err := r.strandedRead(ctx, flow)
	if err != nil {
		return false, fmt.Errorf("read stranded tasks of epic %s: %w", flow.Epic.ID, err)
	}
	return ready && !slices.Contains(stranded, seq), nil
}

// waitUnread reports whether a read left one of wait's ref conditions unreadable, after which no further read of the wait
// runs.
func waitUnread(wait store.Wait) bool {
	return slices.ContainsFunc(wait.Seen, store.ReadingUnread)
}

// refRead names the read of one ref condition of a standing wait: the wait's epic and seq, and the condition's index in
// the wait's Until.
type refRead struct {
	epic string
	seq  int64
	i    int
}

// refLocks holds one lock per checkout that a read reads, so the reads of one checkout run one after another, as git's
// ref locks need, and the reads under way, one per ref condition (beginRead). The zero value is ready to use.
type refLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
	// reads holds each read under way, and whether the pass found it due again while it ran.
	reads map[refRead]bool
}

// beginRead marks the read of read under way, and reports true. When a read of read is under way already, it marks that
// read due again and reports false: the read is then made once the one under way ends (see endRead).
func (l *refLocks) beginRead(read refRead) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reads == nil {
		l.reads = make(map[refRead]bool)
	}
	if _, under := l.reads[read]; under {
		l.reads[read] = true
		return false
	}
	l.reads[read] = false
	return true
}

// endRead ends the read under way of read, and reports whether the pass found it due again while it ran.
func (l *refLocks) endRead(read refRead) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	due := l.reads[read]
	delete(l.reads, read)
	return due
}

// lock takes the lock of key, and returns the func that releases it.
func (l *refLocks) lock(key string) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[string]*sync.Mutex)
	}
	lock, ok := l.locks[key]
	if !ok {
		lock = &sync.Mutex{}
		l.locks[key] = lock
	}
	l.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

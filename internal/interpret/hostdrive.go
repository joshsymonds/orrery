package interpret

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errHostDrive is what hostRead returns until its read is built: nothing is started and nothing is read.
var errHostDrive = errors.New("host drive: not built yet")

// orphanedCallDetail is the detail of a host call a previous orreryd left under way: the Runner ends it failed when it
// starts, so its epic is decided again.
const orphanedCallDetail = "orreryd stopped while the call was under way"

// hostDriver is the drive API of a Runner: the methods that start an epic's host work as its one background drive, read
// the result a drive stored, and report whether a drive is under way.
type hostDriver interface {
	driveHost(
		ctx context.Context, read store.EpicFlow, call string, work func(ctx context.Context) error,
	) (started bool, err error)
	hostRead(
		ctx context.Context, epic store.EpicRow, call, key string,
		read func(ctx context.Context, host hostexec.Host) ([]byte, error),
	) (result []byte, ready bool, err error)
	driving(epic string) bool
}

// Compile-time check that a Runner has the drive API.
var _ hostDriver = (*Runner)(nil)

// hostWork reports whether carrying act runs host work, which the pass hands to a drive (driveHost) rather than
// carrying out itself: a work action, a gap review's included, and a batch, which reads the host to join and compose
// its candidate.
func hostWork(act Action) bool {
	return act.Kind == ActWork || act.Kind == ActBatch
}

// hostCallName names the host call act's work is, as its epic_host_calls row names it: the action's kind, then its node
// kind and its work when it has them, such as 'work gate prepare' or 'batch integrate'.
func hostCallName(act Action) string {
	parts := []string{string(act.Kind)}
	for _, part := range []string{act.NodeKind, string(act.Work)} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, " ")
}

// driveHost starts work as the one background drive of the epic read is the flow of, which runs under call, and reports
// started. read is the flow the walk decided the action on. It starts nothing and reports false while the epic already
// has a drive under way (see driving), so an epic has one host call at a time. A started drive runs work on
// hostexec.OffPass of ctx, so it outlives the pass that started it. Its call is stored under way (store.StartHostCall)
// and ended when work returns: done when work returns nil, failed with its error otherwise. A drive that ends done
// wakes its epic when the work moved the epic's revision past the one read decided on (see runDrive). A drive wakes its
// epic whatever its outcome when a wake for the epic arrived while it ran (see takeWoken), and a failed drive with no
// such wake does not wake it, as a failed carry waits for the next wake. A drive has no timeout. An epic waits on its
// drive until work returns or the epic is stopped.
func (r *Runner) driveHost(
	ctx context.Context, read store.EpicFlow, call string, work func(ctx context.Context) error,
) (started bool, err error) {
	epic := read.Epic.ID
	if !r.beginDrive(epic) {
		return false, nil
	}
	seq, err := r.store.StartHostCall(ctx, store.HostCall{Epic: epic, Call: call, Host: read.Epic.Host}, r.now())
	if err != nil {
		r.endDrive(epic, false)
		return false, fmt.Errorf("start host call %s of epic %s: %w", call, epic, err)
	}
	go r.runDrive(hostexec.OffPass(ctx), epic, call, seq, read.Epic.Revision, work)
	return true, nil
}

// runDrive runs work on ctx and ends call seq of epic with the outcome work returned. Then it ends the epic's drive,
// which wakes the epic when the work moved the epic's revision past decided, the revision the walk decided on (see
// driveHost). Its store writes run on ctx, which the pass does not cancel. A call's start and end do not move the
// revision (epic_host_calls is uncounted), so only the work's writes, and any other write to the epic, do.
func (r *Runner) runDrive(
	ctx context.Context, epic, call string, seq int64, decided int64, work func(ctx context.Context) error,
) {
	end := store.HostCallEnd{Outcome: store.HostCallDone}
	if err := work(ctx); err != nil {
		end = store.HostCallEnd{Outcome: store.HostCallFailed, Detail: err.Error()}
		r.logger.ErrorContext(ctx, "host call failed", "epic", epic, "call", call, "err", err)
	}
	moved := r.movedSince(ctx, epic, decided)
	if err := r.store.EndHostCall(ctx, epic, seq, end, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "end host call", "epic", epic, "call", call, "err", err)
	}
	r.endDrive(epic, end.Outcome == store.HostCallDone && moved)
}

// movedSince reports whether the store moved epic's revision past decided, the revision of the flow the walk decided
// on. A read that fails counts as moved, so the epic is passed and decided again.
func (r *Runner) movedSince(ctx context.Context, epic string, decided int64) bool {
	row, err := r.store.Epic(ctx, epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read epic of a host call", "epic", epic, "err", err)
		return true
	}
	return row.Revision != decided
}

// hostRead returns the result a read under key stored for epic, with ready true, when the epic has one. Otherwise it
// starts a drive (driveHost) under call that runs read on the epic's host and stores its result under key
// (store.HostCallResult returns it on a later call). It returns result nil and ready false while the drive runs or when
// it starts. A read that failed stores nothing, so the next call starts it again. key must not be "", which is work's
// key.
func (r *Runner) hostRead(
	_ context.Context, _ store.EpicRow, _, _ string, _ func(ctx context.Context, host hostexec.Host) ([]byte, error),
) (result []byte, ready bool, err error) {
	return nil, false, errHostDrive
}

// driving reports whether epic has a drive under way: one that driveHost started and that has not ended.
func (r *Runner) driving(epic string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.drives[epic]
	return ok
}

// beginDrive marks epic as having a drive under way, and reports false, marking nothing, when it has one already.
func (r *Runner) beginDrive(epic string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.drives[epic]; ok {
		return false
	}
	r.drives[epic] = make(chan struct{})
	return true
}

// endDrive marks the drive of epic as ended. It wakes epic when wake is set, or when a wake for epic arrived while the
// drive ran: such a wake is kept in the woken set until the drive ends (see takeWoken). The drive's done channel closes
// last, so a caller that waits for the drive finds the wake already made.
func (r *Runner) endDrive(epic string, wake bool) {
	r.mu.Lock()
	done := r.drives[epic]
	delete(r.drives, epic)
	_, held := r.woken[epic]
	r.mu.Unlock()
	if wake || held {
		r.Wake([]string{epic})
	}
	close(done)
}

// endOrphanedCalls ends the host calls a previous orreryd left under way as failed, with orphanedCallDetail, so the
// epics they belong to are decided again by the pass Run makes first. A failure is logged, and the calls stay under
// way.
func (r *Runner) endOrphanedCalls(ctx context.Context) {
	if err := r.store.EndOpenHostCalls(ctx, orphanedCallDetail, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "end host calls a previous orreryd left under way", "err", err)
	}
}

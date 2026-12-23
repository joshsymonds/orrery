package interpret

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// orphanedCallDetail is the detail of a host call orreryd left under way when it stopped: the Runner ends it failed
// when it starts, so its epic is decided again, and a drive whose work a stop cancelled ends failed with it too (see
// runDrive).
const orphanedCallDetail = "orreryd stopped while the call was under way"

// readAnswerLostDetail is the detail of a read call whose Result arrives after orreryd restarted: the read's answer was
// lost with orreryd, so the next pass reads again (see SettleOwned).
const readAnswerLostDetail = "orreryd restarted before the read's answer arrived, so the read runs again"

// lateResultReason is why SettleOwned wakes the epic of a Result whose call had already ended: the call's outcome was
// recorded without the Result, so the Result is not applied to it, and the epic is decided again from the store.
const lateResultReason = "the call had ended before this Result of a Work it owns came, so the Result is not applied " +
	"to the call, and the epic is decided again from the store, which takes up again any work the Result leaves undone"

// errRunnerStopped is the cause stopDrives cancels a drive's work with. A drive whose work returns with it as the cause
// ends its call failed with orphanedCallDetail.
var errRunnerStopped = errors.New("the interpreter stopped")

// hostDriver is the drive API of a Runner: the methods that start an epic's host work as its one background drive, read
// the result a drive stored, and report whether a drive is under way.
type hostDriver interface {
	driveHost(
		ctx context.Context, read store.EpicFlow, call string, work func(ctx context.Context) error,
	) (started bool, err error)
	hostRead(
		ctx context.Context, epic store.ChangeRow, call, key string,
		read func(ctx context.Context, host hostexec.Host) ([]byte, error),
	) (result []byte, ready bool, err error)
	driving(epic string) bool
}

// Compile-time check that a Runner has the drive API.
var _ hostDriver = (*Runner)(nil)

// DriveEvent is what Config.Drives is told of a host drive: its epic, and the call it is stored as, by Call and Seq. A
// drive tells its listener once of its start, with Ended false once the call is stored under way, and once of its end,
// with Ended true once the call's outcome is stored, in that order.
type DriveEvent struct {
	Epic  string
	Call  string
	Seq   int64
	Ended bool
}

// drive is one background drive an epic starts (startDrive): the call it is stored as, the key of the read it keeps ("" for
// work), the revision of the epic's flow the walk decided on, and its work. The work returns the result of a read, which
// the drive stores with its call, and nil for work.
type drive struct {
	build                 *buildDrive
	epic, host, call, key string
	// decided is the revision the drive's flow was decided on, which a drive that ends done wakes its epic past (see
	// runDrive). It is unused when wakeDone is set.
	decided int64
	// wakeDone wakes the epic when the drive ends done whatever the store moved. A read's result is what the epic's next
	// pass decides on, and no revision moves for it; a held epic's start has no decided revision to be past.
	wakeDone bool
	work     func(ctx context.Context) ([]byte, error)
}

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
// started. read is the flow the walk decided the action on. It starts nothing and reports false while the epic is busy
// (see busy), so an epic has one host call at a time. A started drive runs work on
// hostexec.OffPass of ctx, so it outlives the pass that started it. Its call is stored under way (store.StartHostCall)
// and ended when work returns: done when work returns nil, failed with its error otherwise. A drive that ends done
// wakes its epic when the work moved the epic's revision past the one read decided on (see runDrive). A drive wakes its
// epic whatever its outcome when a wake for the epic arrived while it ran (see takeWoken), and a failed drive with no
// such wake does not wake it, as a failed carry waits for the next wake. A drive has no timeout. An epic waits on its
// drive until work returns or the Runner is stopped, which cancels the work and ends the drive (see stopDrives).
func (r *Runner) driveHost(
	ctx context.Context, read store.EpicFlow, call string, work func(ctx context.Context) error,
) (started bool, err error) {
	return r.startDrive(ctx, drive{
		epic: read.Epic.ID, host: read.Epic.Host, call: call, decided: read.Epic.Revision,
		work: func(ctx context.Context) ([]byte, error) { return nil, work(ctx) },
	})
}

// startDrive starts spec as the one background drive of its epic, and reports started, as driveHost does: it starts
// nothing and reports false while the epic is busy (see busy), or once the Runner has stopped (see stopDrives). Every
// path that starts a drive comes here, so the held pass, the amendment pass and the flow walk all wait on a call a
// restart left owning a Work. Its call is stored under way with spec's call and key (store.StartHostCall). spec's work
// runs on hostexec.OffPass of ctx, so the drive outlives the pass that started it, under a context of its own that
// stopDrives cancels. That context carries the call's row as its owner (fleetctl.WithOwner), so host operations belong to
// the row and their results can settle it after a restart (see SettleOwned). Session and gate follows belong to the stream.
func (r *Runner) startDrive(ctx context.Context, spec drive) (started bool, err error) {
	if r.busy(ctx, spec.epic) {
		return false, nil
	}
	work, cancel := context.WithCancelCause(hostexec.OffPass(ctx))
	if !r.beginDrive(spec, cancel) {
		cancel(nil)
		return false, nil
	}
	call := store.HostCall{Epic: spec.epic, Call: spec.call, Key: spec.key, Host: spec.host}
	seq, err := r.store.StartHostCall(ctx, call, r.now())
	if err != nil {
		r.endDrive(spec.epic, false)
		return false, fmt.Errorf("start host call %s of epic %s: %w", spec.call, spec.epic, err)
	}
	r.tellDrive(DriveEvent{Epic: spec.epic, Call: spec.call, Seq: seq, Ended: false})
	work = fleetctl.WithOwner(work, fleetctl.Owner{Epic: spec.epic, Seq: seq})
	go r.runDrive(work, spec, seq)
	return true, nil
}

// tellDrive gives ev to the drive listener, Config.Drives, when one is set. It is called on the goroutine that made the
// change ev reports, with no lock held, so the listener may read the store.
func (r *Runner) tellDrive(ev DriveEvent) {
	if r.listen != nil {
		r.listen(ev)
	}
}

// runDrive runs spec's work on ctx and ends call seq of spec's epic with the outcome the work returned: done with the
// result it returned, or failed with its error. A work that returns after stopDrives cancelled ctx ends failed with
// orphanedCallDetail, whatever it returned, so the next start decides the epic again, and it wakes nothing. Then it
// ends the epic's drive, which wakes the epic when the drive ended done and either wakeDone is set or the work moved
// the epic's revision past decided, the revision the walk decided on (see driveHost). Its store writes run on
// context.WithoutCancel of ctx, so they land after a stop. A call's start and end do not move the revision
// (epic_host_calls is uncounted), so only the work's writes, and any other write to the epic, do.
func (r *Runner) runDrive(ctx context.Context, spec drive, seq int64) {
	result, err := spec.work(ctx)
	stores := context.WithoutCancel(ctx)
	end := store.HostCallEnd{Outcome: store.HostCallDone, Result: result}
	switch {
	case errors.Is(context.Cause(ctx), errRunnerStopped):
		end = store.HostCallEnd{Outcome: store.HostCallFailed, Detail: orphanedCallDetail}
		r.logger.InfoContext(stores, "host call stopped with orreryd", "epic", spec.epic, "call", spec.call)
	case err != nil:
		end = store.HostCallEnd{Outcome: store.HostCallFailed, Detail: err.Error()}
		r.logger.ErrorContext(stores, "host call failed", "epic", spec.epic, "call", spec.call, "err", err)
	}
	if spec.build != nil && end.Outcome == store.HostCallDone {
		end.Build = &spec.build.report
		end.Detail = spec.build.report.Detail()
		spec.wakeDone = spec.build.report.Moved
	}
	wake := end.Outcome == store.HostCallDone && (spec.wakeDone || r.movedSince(stores, spec.epic, spec.decided))
	if err = r.store.EndHostCall(stores, spec.epic, seq, end, r.now()); err != nil {
		r.logger.ErrorContext(stores, "end host call", "epic", spec.epic, "call", spec.call, "err", err)
	}
	r.tellDrive(DriveEvent{Epic: spec.epic, Call: spec.call, Seq: seq, Ended: true})
	r.endDrive(spec.epic, wake)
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

// hostRead returns the result a read under key stored for epic, with ready true, when the epic has one (HostCallResult).
// Otherwise it starts the read as the epic's drive (startDrive) under call: the drive runs read on the epic's host, stores
// its result under key, and wakes the epic when it ends done, so a later pass finds the result and decides the epic from
// it. It returns result nil and ready false while the drive runs or when it starts, and the epic waits undecided for
// the pass. A read that failed stores nothing, so a later pass starts it again. key must not be "", which is work's key,
// and HostCallResult refuses it.
func (r *Runner) hostRead(
	ctx context.Context, epic store.ChangeRow, call, key string,
	read func(ctx context.Context, host hostexec.Host) ([]byte, error),
) (result []byte, ready bool, err error) {
	stored, ok, err := r.store.HostCallResult(ctx, epic.ID, key)
	if err != nil {
		return nil, false, fmt.Errorf("read the stored result of %s of epic %s: %w", call, epic.ID, err)
	}
	if ok {
		return stored.Result, true, nil
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return nil, false, fmt.Errorf("start %s of epic %s: %w", call, epic.ID, err)
	}
	_, err = r.startDrive(ctx, drive{
		epic: epic.ID, host: epic.Host, call: call, key: key, wakeDone: true,
		work: func(ctx context.Context) ([]byte, error) { return read(ctx, host) },
	})
	return nil, false, err
}

// driving reports whether epic has a drive under way: one that startDrive started and that has not ended.
func (r *Runner) driving(epic string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.drives[epic]
	return ok
}

// busy reports whether epic has a host call under way that a pass must not start a second drive beside: a drive under way
// (see driving), or a call a restart left owning a Work whose Result has not settled (see endOrphanedCalls). A failed read of
// the store reports busy, so the epic waits for a pass that can read it.
func (r *Runner) busy(ctx context.Context, epic string) bool {
	if r.driving(epic) {
		return true
	}
	_, open, err := r.store.OpenHostCall(ctx, epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read the host call under way of an epic", "epic", epic, "err", err)
		return true
	}
	return open
}

// A build retains the structural wake while the planner processes its triggers.
// Runner.mu protects deferred and the entry's lifetime, just as for drives.
type buildDrive struct {
	report   store.BuildPass
	updates  chan build.TaskUpdate
	deferred bool
}

func (r *Runner) activeBuild(epic string) *buildDrive {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.building[epic]
}

// beginDrive marks epic as having a drive under way, whose work cancel cancels, and reports false, marking nothing,
// when it has one already or the Runner has stopped (see stopDrives).
func (r *Runner) beginDrive(spec drive, cancel context.CancelCauseFunc) bool {
	epic := spec.epic
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.drives[epic]; ok || r.stopped {
		return false
	}
	r.drives[epic] = make(chan struct{})
	r.cancels[epic] = cancel
	if spec.build != nil {
		r.building[epic] = spec.build
	}
	return true
}

// endDrive marks the drive of epic as ended. It wakes epic when wake is set, or when a wake for epic arrived while the
// drive ran: such a wake is kept in the woken set until the drive ends (see takeWoken). The drive's done channel closes
// last, so a caller that waits for the drive finds the wake already made. It releases the drive's context, which its
// work has finished with.
func (r *Runner) endDrive(epic string, wake bool) {
	r.mu.Lock()
	done := r.drives[epic]
	delete(r.drives, epic)
	cancel := r.cancels[epic]
	delete(r.cancels, epic)
	_, held := r.woken[epic]
	if b := r.building[epic]; b != nil {
		held = !r.stopped && (held || b.deferred)
		delete(r.building, epic)
	}
	r.mu.Unlock()
	cancel(nil)
	if wake || held {
		r.Wake([]string{epic})
	}
	close(done)
}

// stopDrives stops the Runner's drives: it cancels the work of every drive under way with errRunnerStopped as the
// cause, and makes the Runner start no drive from now on. A drive whose work then returns ends failed (see runDrive),
// so WaitDrives returns once every drive has ended.
func (r *Runner) stopDrives() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	for _, cancel := range r.cancels {
		cancel(errRunnerStopped)
	}
}

// endOrphanedCalls ends the host calls a previous orreryd left under way as failed, with orphanedCallDetail, so the
// epics they belong to are decided again by the pass Run makes first. A call that owns a Work whose Result has not
// settled is left under way: its Result is still to come, so it is its epic's drive until then (see driving and
// SettleOwned). A failure is logged, and the calls stay under way.
func (r *Runner) endOrphanedCalls(ctx context.Context) {
	if err := r.store.EndOpenHostCalls(ctx, orphanedCallDetail, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "end host calls a previous orreryd left under way", "err", err)
	}
}

// SettleOwned settles the host call that owner names with result, a Result that settled a Work the call owns while no
// caller in this process waited for it (see fleetctl.Config.Owned). A drive goes away when orreryd restarts while its Work
// is under way, since the goroutine that waited for the Result did not survive, so the Result is what ends the call: a call
// under way whose drive is not under way in this process ends as ownedCallEnd says, and its epic is woken, so the next pass
// decides the epic again. A call under way whose drive is under way in this process is left to that drive, which stopped
// waiting for the Work and ends its own call when its work returns; the Result is logged. A Result for a call that is not
// under way, which ended before the Result came, or that the store does not hold, is a late Result (settleLate).
func (r *Runner) SettleOwned(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result) {
	r.mu.Lock()
	_, alive := r.drives[owner.Epic]
	r.mu.Unlock()
	call, open, err := r.store.OpenHostCall(ctx, owner.Epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read the host call of a settled work", "epic", owner.Epic, "err", err)
		return
	}
	switch {
	case !open || call.Seq != owner.Seq:
		r.settleLate(ctx, owner, result)
	case alive:
		r.logger.InfoContext(ctx, "result for a Work the drive under way stopped waiting for; the drive ends its call",
			"epic", owner.Epic, "seq", owner.Seq, "ok", result.GetOk(), "detail", result.GetDetail())
	default:
		if err = r.store.EndHostCall(ctx, owner.Epic, owner.Seq, ownedCallEnd(call, result), r.now()); err != nil {
			r.logger.ErrorContext(
				ctx, "end the host call of a settled work", "epic", owner.Epic, "seq", owner.Seq, "err", err,
			)
			return
		}
		r.Wake([]string{owner.Epic})
	}
}

// settleLate takes result, the Result of a Work that the host call owner names owns, which came after that call ended. The
// call's outcome was recorded without it and the epic was decided on that outcome, so the Result is not applied to the
// call: the Work's caller had stopped waiting for it, as a drive's work does when it gives up on a host call and ends its
// call failed, or the Work was queued after the call ended by work the drive started that outlived it, such as a step's,
// whose own caller took its outcome. What the Work did on the host may still matter to the epic, so the epic is woken and
// decided again from the store, which retries the work its next pass finds undone, as it does after a failed call. A wake
// that comes while another drive of the epic is under way waits for that drive to end (see takeWoken). The Result, the
// call it names, as the store holds it, and lateResultReason are logged.
func (r *Runner) settleLate(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result) {
	attrs := []any{
		"epic", owner.Epic, "seq", owner.Seq, "ok", result.GetOk(), "detail", result.GetDetail(),
		"reason", lateResultReason,
	}
	call, found, err := r.store.HostCall(ctx, owner.Epic, owner.Seq)
	switch {
	case err != nil:
		attrs = append(attrs, "call_err", err)
	case !found:
		attrs = append(attrs, "call", "none stored")
	default:
		attrs = append(attrs, "call", call.Call, "outcome", call.Outcome, "call_detail", call.Detail)
	}
	r.logger.InfoContext(ctx, "result for a host call that had ended; its epic is decided again", attrs...)
	r.Wake([]string{owner.Epic})
}

// ownedCallEnd returns how the call that owns a settled Work ends with result. A work call ends done when result is ok
// and failed with its detail otherwise, with the marshaled result as its result. A read call ends failed, since its
// answer was lost with orreryd. A result that does not marshal ends the call failed with the marshal's error.
func ownedCallEnd(call store.HostCall, result *fleetv1.Result) store.HostCallEnd {
	if call.Key != "" {
		return store.HostCallEnd{Outcome: store.HostCallFailed, Detail: readAnswerLostDetail}
	}
	body, err := proto.Marshal(result)
	if err != nil {
		return store.HostCallEnd{Outcome: store.HostCallFailed, Detail: fmt.Sprintf("marshal the result: %v", err)}
	}
	if !result.GetOk() {
		return store.HostCallEnd{Outcome: store.HostCallFailed, Detail: result.GetDetail(), Result: body}
	}
	return store.HostCallEnd{Outcome: store.HostCallDone, Result: body}
}

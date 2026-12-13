package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// pushFunc is the push that a follow sends each piece of a holder's stdout through. It is the type of Follow's push, as
// fleetagent.HostWork names it.
type pushFunc = func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error)

// Follow runs the follow work until it settles, and returns its Result, as fleetagent.HostWork describes it. The follow
// resolves the holder that work names: the session's holder, or the holder directory of a gate. Its tender attaches the
// holder at the follow's replay_from. A follow of a holder that a live tender already follows takes the holder over:
// that older tender is cancelled and settles CANCELED, and this follow attaches once the older tender has detached, so
// the tender is the holder's only attacher.
// Each out frame of the holder's stdout is pushed with the follow's id, its offset and its bytes. A push answered with need
// re-attaches at that offset, and a push answered with hold pushes nothing more until a cursor for the follow arrives, and
// then pushes from that cursor's replay_from. A registration whose consumed and replay_from are equal, below what the follow has
// pushed, restarts the pushes at that replay_from. When the child ends, the tender pushes the rest of the spool and settles ok
// with the exit record. A follow of a holder that has already ended pushes its spool from replay_from and settles the same
// way. A gate's follow pushes no output and settles with the gate's exit record. A holder the host does not have settles
// GONE, and a live holder of another wire version settles UNATTACHABLE, without attaching. A holder that refuses the attach,
// since its child has ended or the follow's offset lies outside the output it retains, settles OUT_OF_RANGE at once, with no
// attach wait, so the controller queues the follow again at the offset it needs. A live holder that holds its lock
// but does not answer the attach, whether its socket is not served yet, refuses the connection, or cuts it off, is attached
// again on the agent's clock, until it answers, its lock is free, or it speaks another wire version. No attempt is stopped
// and no holder is sent a stop for it. When the follow's first attempt fails so, the follow pushes an attach wait that starts
// at that attempt, before any output, and once it attaches after that, it pushes an attach wait that says so. A push's
// answer does not hold or restart the follow (see attachAwaiting). Once the follow has attached its holder, the tender reads the
// holder's pulse on each tick of the agent's clock until the follow ends, and pushes the stall reports the pulse calls for (see
// watchStall).
func (a *Agent) Follow(
	ctx context.Context,
	work *fleetv1.Work,
	push func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
) *fleetv1.Result {
	id := work.GetId()
	spec := work.GetFollow()
	if spec == nil {
		return failedResult(id, errors.New("node: follow names no holder"))
	}
	follower, err := a.newTender(id, spec, push)
	if err != nil {
		return failedResult(id, err)
	}
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	follower.cancel = cancel
	if err = a.addTender(ctx, follower); err != nil {
		return failedResult(id, err)
	}
	exit, err := follower.run(runCtx)
	a.dropTender(follower)
	if err != nil && errors.Is(context.Cause(runCtx), errSuperseded) {
		return failedResult(id, codedError{
			code: fleetv1.ResultCode_RESULT_CODE_CANCELED,
			err:  fmt.Errorf("node: follow %s was superseded by a later follow of holder %s", id, follower.key),
		})
	}
	if err != nil {
		return failedResult(id, err)
	}
	return &fleetv1.Result{Id: id, Ok: true, Answer: &fleetv1.Result_Follow{Follow: exitAnswer(exit)}}
}

// cursor answers a cursor Work: the follow's tender acks its holder with the cursor's consumed and replay_from. A cursor for
// no live tender answers ok, since its follow has settled and nothing is left to ack.
func (a *Agent) cursor(spec *fleetv1.Cursor) error {
	follower := a.tenderOf(spec.GetFollow())
	if follower == nil {
		return nil
	}
	return follower.cursor(spec)
}

// write answers a write Work: the follow's tender writes the data to its holder's stdin under the write's id, and waits for
// the holder's answer, which says whether the holder had applied the id already. A write for no live follow fails with
// result_code NOT_FOUND.
func (a *Agent) write(ctx context.Context, spec *fleetv1.Write, result *fleetv1.Result) error {
	follower := a.tenderOf(spec.GetFollow())
	if follower == nil {
		return codedError{
			code: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND,
			err:  fmt.Errorf("node: no live follow %s takes write %s", spec.GetFollow(), spec.GetWriteId()),
		}
	}
	duplicate, err := follower.write(ctx, spec.GetWriteId(), spec.GetData())
	if err != nil {
		return err
	}
	result.Answer = &fleetv1.Result_Write{Write: &fleetv1.WriteAnswer{Duplicate: duplicate}}
	return nil
}

// SettleWrite records that the Result of the write Work write, to the follow named follow, has been reported. The follow's
// next ack names the write as settled, so the holder forgets its id. A follow with no live tender has nothing to settle.
func (a *Agent) SettleWrite(follow, write string) {
	if follower := a.tenderOf(follow); follower != nil {
		follower.settleWrite(write)
	}
}

// newTender returns the tender that follows the holder spec names, for the follow Work id, with push as its push. A
// session's holder is found by its id, and a gate's by its holder directory, which must lie in the agent's allowed
// directories. A holder the host does not have fails with holder.ErrGone.
func (a *Agent) newTender(id string, spec *fleetv1.Follow, push pushFunc) (*tender, error) {
	follower := &tender{
		a:             a,
		id:            id,
		from:          spec.GetReplayFrom(),
		gate:          spec.GetGate(),
		push:          push,
		changed:       make(chan struct{}),
		wake:          make(chan struct{}, 1),
		writes:        make(map[string]*pendingWrite),
		settledWrites: make(map[string]bool),
		dropped:       make(chan struct{}),
	}
	if follower.gate {
		dir := spec.GetHolderDir()
		if err := a.checkPaths(dir); err != nil {
			return nil, err
		}
		if _, err := lstatUnder(filepath.Dir(dir), filepath.Base(dir)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("node: gate %s is unknown: %w", dir, holder.ErrGone)
			}
			return nil, fmt.Errorf("node: inspect gate %s: %w", dir, err)
		}
		follower.dir, follower.key = dir, filepath.Base(dir)
		return follower, nil
	}
	dir, err := a.holderOf(spec.GetSession())
	if err != nil {
		return nil, err
	}
	follower.dir, follower.key = dir, spec.GetSession()
	return follower, nil
}

// errSuperseded is the cause of the run of a tender that a later follow of its holder takes over.
var errSuperseded = errors.New("node: follow superseded by a later follow of the same holder")

// addTender records follower as the live tender of its follow Work. A live tender that already follows the same holder
// is taken over: it is cancelled with errSuperseded, and addTender waits until it has been dropped, which is once it
// has detached from the holder, so the holder has one attacher at a time. The wait ends when ctx does, and then
// follower is not recorded.
func (a *Agent) addTender(ctx context.Context, follower *tender) error {
	for {
		// A follow whose ctx has ended takes nothing over, even when the older tender has just dropped, since select
		// may pick either case.
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("node: follow %s ended before it attached holder %s: %w", follower.id, follower.key, err)
		}
		a.mu.Lock()
		other := a.tenderOfDirLocked(follower.dir)
		if other == nil {
			a.tenders[follower.id] = follower
			a.mu.Unlock()
			return nil
		}
		other.cancel(errSuperseded)
		a.mu.Unlock()
		select {
		case <-other.dropped:
		case <-ctx.Done():
		}
	}
}

// tenderOfDirLocked returns a live tender that follows the holder directory dir, or nil when none does. The caller
// holds mu.
func (a *Agent) tenderOfDirLocked(dir string) *tender {
	for _, other := range a.tenders {
		if other.dir == dir {
			return other
		}
	}
	return nil
}

// dropTender forgets follower, if it is still the live tender of its follow Work, and then tells the follow that takes
// over its holder, if any, that it has detached.
func (a *Agent) dropTender(follower *tender) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tenders[follower.id] == follower {
		delete(a.tenders, follower.id)
	}
	close(follower.dropped)
}

// tenderOf returns the live tender of the follow Work id, or nil when no follow of that id runs.
func (a *Agent) tenderOf(id string) *tender {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tenders[id]
}

// tender follows one holder for one follow Work. Its run streams the holder's stdout and pushes it, and takes the cursors and
// writes that the Work's id names, until the child ends or the follow fails.
type tender struct {
	a *Agent
	// id is the follow Work's id, which the pushes and the writes name.
	id string
	// key names the holder the tender follows in its messages: the session, or the base name of the gate directory.
	key string
	// dir is the holder directory the tender follows.
	dir string
	// cancel ends the tender's run. A later follow of the holder calls it with errSuperseded to take the holder over.
	cancel context.CancelCauseFunc
	// dropped closes once the tender has been dropped from its agent, which is once it has detached from the holder.
	dropped chan struct{}
	// gate reports whether the holder is a gate's, whose follow pushes no output.
	gate bool
	// from is the replay_from the follow starts at.
	from int64
	// push sends each piece of stdout to the controller.
	push pushFunc
	// watch receives once the holder's lock is free, and is set at the first wait for a retry (see awaitRetry). Only the
	// follow's run reads it.
	watch <-chan error
	// attempts counts the attach attempts the tender has made, and waiting is set while the attach wait the first attempt
	// reported has not been reported as attached (see reportWait). Only the follow's run reads and sets them.
	attempts int
	waiting  bool
	// watching is set once the follow has attached its holder, and stopWatch ends the stall watch that the attach starts (see
	// startWatch). Only the follow's run reads and sets them.
	watching  bool
	stopWatch func()
	// stall is the stall the follow has reported of its holder's run, which guards its own fields (see stallWatch).
	stall stallWatch

	// mu guards every field below.
	mu sync.Mutex
	// conn is the connection the tender is attached to. It is nil between an attach and the next, and while the tender holds.
	conn *holder.Conn
	// changed closes, and is replaced, whenever conn changes, so that a write waiting for a connection wakes.
	changed chan struct{}
	// held is set while the tender holds, waiting for a cursor. wake then receives each cursor taken.
	held bool
	wake chan struct{}
	// cursors counts the cursors taken, and resume is the replay_from of the latest.
	cursors uint64
	resume  int64
	// ack is the cursor's ack that has not reached the holder yet, and settled names the writes settled since the last ack.
	ack     *cursorAck
	settled []string
	// last is the ack of the latest cursor. An ack that carries settled writes repeats it when no cursor's ack is pending, since a
	// holder whose child writes no stdout takes no cursor.
	last *cursorAck
	// floorConsumed and floorReplayFrom are the consumed and replay-from offsets the holder has recorded: the attached frame's, and
	// those of each ack sent. An ack is raised to them, since the holder refuses an ack below what it has recorded.
	floorConsumed   int64
	floorReplayFrom int64
	// frontier is the offset just past the last byte the tender pushed.
	frontier int64
	// restart is set when a cursor asks the stream to restart at resume. The attached connection, if any, is detached then, and
	// the stream restarts at once (see takeRestart).
	restart bool
	// writes holds each write that waits for the holder's answer, by its id.
	writes map[string]*pendingWrite
	// settledWrites holds the id of each write whose Result has been reported (see SettleWrite), so that a write under the same id
	// is answered as a duplicate and not written to the holder again: the holder forgets an id once it is settled.
	settledWrites map[string]bool
	// done is set once run has returned, so no write waits on the holder any more.
	done bool
}

// cursorAck is the ack a cursor asks the holder for: the stdout consumed, and the offset it may trim its spool to.
type cursorAck struct {
	consumed   int64
	replayFrom int64
}

// pendingWrite is a stdin write that waits for the holder's answer. sentOn is the connection the write was last sent on, and
// answered closes once the holder has answered it, with duplicate and err set.
type pendingWrite struct {
	data      []byte
	sentOn    *holder.Conn
	answered  chan struct{}
	duplicate bool
	err       error
}

// streamEnd says how a stream of the holder ended: with the child's exit record, when done is set, or else at offset from,
// where the stream restarts.
type streamEnd struct {
	done bool
	exit *holder.Exit
	from int64
}

// run follows the holder until its child ends, or the follow fails. When the child has ended, run returns the child's exit
// record, which is nil when the holder wrote none, and stops the holder's scope in the background: the stop waits for the
// holder's lock, and a later holder of the session may hold that lock before the stop is due, so the follow does not wait on it.
func (t *tender) run(ctx context.Context) (*holder.Exit, error) {
	defer t.finish()
	defer t.endWatch()
	from := t.from
	for {
		end, err := t.follow(ctx, from)
		if err != nil {
			return nil, t.runErr(err)
		}
		if end.done {
			go t.stopScope(ctx)
			return end.exit, nil
		}
		from = end.from
	}
}

// ended reports whether the tender's holder has ended: its lock is free. A holder whose lock cannot be checked is not taken as
// ended.
func (t *tender) ended() bool {
	live, err := holder.Live(t.dir)
	return err == nil && !live
}

// exiting reports whether the tender's holder has written its exit record, which it does once its child has ended and
// before it closes its socket. A holder with an exit record is ending, or has ended, and no holder starts over one.
func (t *tender) exiting() bool {
	_, err := lstatUnder(t.dir, holder.ExitName)
	return err == nil
}

// follow streams the holder from offset from. The holder is attached while it is live, and its spool is read once it has
// ended.
func (t *tender) follow(ctx context.Context, from int64) (streamEnd, error) {
	conn, att, err := t.attachAwaiting(ctx, from)
	switch {
	case errors.Is(err, holder.ErrGone):
		return t.spooled(ctx, from)
	case err != nil && errors.Is(err, holder.ErrUnattachable) && t.ended():
		// The holder ended between its lock's check and its attach, so it is gone and its spool is read as an ended holder's is.
		return t.spooled(ctx, from)
	case err != nil && errors.Is(err, holder.ErrUnattachable) && t.exiting():
		// The holder's child ended, and the holder is closing its socket before it releases its lock, so the attach
		// failed on the way out. The holder ends once its lock is free, and its spool is read as an ended holder's is.
		if _, _, endErr := holder.Ended(ctx, t.dir); endErr != nil && !errors.Is(endErr, holder.ErrGone) {
			return streamEnd{}, fmt.Errorf("node: await the end of follow %s's holder: %w", t.id, endErr)
		}
		return t.spooled(ctx, from)
	case refused(err):
		// The holder answered that it will not serve this offset, so the follow settles with that answer, and the controller,
		// which knows the offset it needs, queues the follow again there.
		return streamEnd{}, codedError{
			code: fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE,
			err:  fmt.Errorf("node: follow %s attached at %d: %w", t.id, from, err),
		}
	case err != nil:
		return streamEnd{}, err
	}
	if err = t.reportAttach(ctx); err != nil {
		t.detach(conn)
		return streamEnd{}, err
	}
	if err = t.attached(conn, att); err != nil {
		t.detach(conn)
		return streamEnd{}, err
	}
	if restartAt, ok := t.takeRestart(); ok {
		t.detach(conn)
		return streamEnd{from: restartAt}, nil
	}
	return t.stream(ctx, conn)
}

// attachAwaiting attaches the holder at from. An attempt that fails while the holder holds its lock is made again, after
// AttachTimeout on the agent's clock, until the holder answers, its lock is free, or it speaks another wire version. A holder
// that has ended or is exiting, a failed attach of another wire, and an attach the holder refuses, are returned as they fail,
// for follow to settle. The
// first attempt of the follow, when it fails so, is reported as the start of an attach wait before the wait begins (see
// reportWait), and the attach that ends the wait is reported by follow (see reportAttached).
func (t *tender) attachAwaiting(ctx context.Context, from int64) (*holder.Conn, holder.Frame, error) {
	for {
		first := t.attempts == 0
		start := t.a.cfg.Clock.Now()
		t.attempts++
		conn, att, err := holder.AttachLiveWithin(ctx, t.dir, from, t.a.cfg.Clock, holder.AttachTimeout)
		if err == nil {
			return conn, att, nil
		}
		if ctx.Err() != nil || !t.retries(err) {
			return nil, holder.Frame{}, fmt.Errorf("node: attach follow %s: %w", t.id, err)
		}
		if first {
			if reportErr := t.reportWait(ctx, start); reportErr != nil {
				return nil, holder.Frame{}, reportErr
			}
		}
		if waitErr := t.awaitRetry(ctx); waitErr != nil {
			return nil, holder.Frame{}, waitErr
		}
	}
}

// reportWait pushes the attach wait of the follow: the holder holds its lock and has not answered the follow's first attempt,
// which started at since on the agent's clock. The push carries no data, and its answer does not hold or restart the follow.
func (t *tender) reportWait(ctx context.Context, since time.Time) error {
	t.waiting = true
	return t.reportAttachWait(ctx, &fleetv1.AttachWait{Since: timestamppb.New(since)})
}

// reportAttached pushes the attach wait that says the follow has attached its holder, after a wait reported by reportWait. A
// follow that never waited pushes nothing.
func (t *tender) reportAttached(ctx context.Context) error {
	if !t.waiting {
		return nil
	}
	t.waiting = false
	return t.reportAttachWait(ctx, &fleetv1.AttachWait{Attached: true})
}

// reportAttachWait pushes wait as an Output of the follow, which carries no data: it is a report, not a push of bytes. The
// push's answer is not read, since a report neither holds nor restarts the follow.
func (t *tender) reportAttachWait(ctx context.Context, wait *fleetv1.AttachWait) error {
	if _, err := t.push(ctx, &fleetv1.Output{Follow: t.id, AttachWait: wait}); err != nil {
		return fmt.Errorf("node: report the attach wait of follow %s: %w", t.id, err)
	}
	return nil
}

// retries reports whether an attach that failed with err is made again. It is, when the holder holds its lock and is not
// exiting, and when the failure is neither another wire version nor the holder's refusal of the attach.
func (t *tender) retries(err error) bool {
	var versionErr *holder.VersionError
	return errors.Is(err, holder.ErrUnattachable) && !errors.As(err, &versionErr) && !refused(err) && !t.ended() &&
		!t.exiting()
}

// refused reports whether err is the holder's refusal of an attach (see holder.RefusedError): the holder answered, so it is
// not attached again at the same offset.
func refused(err error) bool {
	var refusal *holder.RefusedError
	return errors.As(err, &refusal)
}

// awaitRetry waits before the next attempt at a holder that holds its lock. It returns nil once AttachTimeout has passed on the
// agent's clock. It returns an error wrapping ErrGone when the holder's lock is free, since the holder has ended. The lock is
// watched by a blocking flock, which no clock moves, and the watch starts at the first wait and lasts for the follow. It returns
// an error when ctx ends first.
func (t *tender) awaitRetry(ctx context.Context) error {
	if t.watch == nil {
		t.watch = holder.AwaitLockFree(t.dir)
	}
	select {
	case err := <-t.watch:
		if err != nil && !errors.Is(err, holder.ErrGone) {
			return fmt.Errorf("node: watch the lock of follow %s's holder: %w", t.id, err)
		}
		return fmt.Errorf("node: the holder of follow %s has ended: %w", t.id, holder.ErrGone)
	case <-t.a.cfg.Clock.After(holder.AttachTimeout):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("node: follow %s ended while it waited for its holder: %w", t.id, ctx.Err())
	}
}

// attached makes conn the tender's connection, and sends the ack that a cursor left for the holder while it was not attached. att
// is the attached frame the holder answered, whose consumed and replay-from are the floor the acks are raised to.
func (t *tender) attached(conn *holder.Conn, att holder.Frame) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.floorConsumed = max(t.floorConsumed, att.Consumed)
	t.floorReplayFrom = max(t.floorReplayFrom, att.ReplayFrom)
	t.conn = conn
	t.changeLocked()
	t.dueAckLocked()
	return t.sendAckLocked()
}

// stream reads the holder's frames on conn until the child ends or the stream restarts at another offset. Each out frame is
// pushed: a push answered with need restarts at need, and a push answered with hold waits for a cursor. A written or error
// frame answers the write it names.
func (t *tender) stream(ctx context.Context, conn *holder.Conn) (streamEnd, error) {
	stop := context.AfterFunc(ctx, func() { t.detach(conn) })
	defer stop()
	defer t.detach(conn)
	for {
		frame, err := conn.Read()
		if err != nil {
			if restartAt, ok := t.takeRestart(); ok {
				return streamEnd{from: restartAt}, nil
			}
			return streamEnd{}, ctxOr(ctx, err)
		}
		switch frame.Type {
		case holder.TypeOut:
			if t.gate {
				continue
			}
			t.advance(frame.Offset + int64(len(frame.Data)))
			seen := t.cursorCount()
			resp, pushErr := t.push(ctx, &fleetv1.Output{Follow: t.id, Offset: frame.Offset, Data: frame.Data})
			if pushErr != nil {
				return streamEnd{}, fmt.Errorf("node: push follow %s: %w", t.id, pushErr)
			}
			switch {
			case resp.GetNeed() != 0:
				return streamEnd{from: resp.GetNeed()}, nil
			case resp.GetHold():
				return t.hold(ctx, conn, seen)
			}
		case holder.TypeWritten:
			t.answerWrite(frame.ID, frame.Duplicate, nil)
		case holder.TypeError:
			if frame.ID == "" {
				return streamEnd{}, errors.New(frame.Message)
			}
			t.answerWrite(frame.ID, false, errors.New(frame.Message))
		case holder.TypeExit:
			return streamEnd{done: true, exit: frame.Exit}, nil
		default:
			return streamEnd{}, fmt.Errorf("node: holder of follow %s sent a %q frame", t.id, frame.Type)
		}
	}
}

// spooled streams the holder's spool from offset from, once the holder has ended, and then returns the child's exit record. A
// gate's follow pushes no output, and returns the record alone.
func (t *tender) spooled(ctx context.Context, from int64) (streamEnd, error) {
	gone, err := holder.OpenGone(t.dir, from)
	// A completed spool cannot recover missing bytes. Use the same refusal
	// protocol as a live holder so the controller can correct a stale cursor.
	if errors.Is(err, holder.ErrTrimmed) || errors.Is(err, holder.ErrPastEnd) {
		return streamEnd{}, codedError{code: fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE,
			err: fmt.Errorf("node: follow %s at %d: %w", t.id, from, err)}
	}
	if err != nil {
		return streamEnd{}, fmt.Errorf("node: open the spool of follow %s: %w", t.id, err)
	}
	if !t.gate {
		next, stopped, pushErr := t.pushSpool(ctx, gone.Stdout(), from)
		if pushErr != nil || stopped {
			return next, pushErr
		}
	}
	exit, found := gone.Exit()
	end := streamEnd{done: true}
	if found {
		end.exit = &exit
	}
	return end, nil
}

// pushSpool pushes the bytes that stdout yields, which start at offset from, until stdout ends. It reports stopped when a push
// answers need or hold, and then next is where the stream restarts, which for a hold is the cursor that resumes it.
func (t *tender) pushSpool(
	ctx context.Context,
	stdout io.Reader,
	from int64,
) (next streamEnd, stopped bool, err error) {
	off := from
	for {
		seen := t.cursorCount()
		buf := make([]byte, holder.ChunkBytes)
		n, readErr := stdout.Read(buf)
		if n > 0 {
			resp, pushErr := t.push(ctx, &fleetv1.Output{Follow: t.id, Offset: off, Data: buf[:n]})
			if pushErr != nil {
				return streamEnd{}, false, fmt.Errorf("node: push follow %s: %w", t.id, pushErr)
			}
			off += int64(n)
			switch {
			case resp.GetNeed() != 0:
				return streamEnd{from: resp.GetNeed()}, true, nil
			case resp.GetHold():
				next, err = t.hold(ctx, nil, seen)
				return next, true, err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return streamEnd{}, false, nil
		}
		if readErr != nil {
			return streamEnd{}, false, fmt.Errorf("node: read the spool of follow %s: %w", t.id, readErr)
		}
	}
}

// hold waits for a cursor after a push that answered hold, and returns the offset that cursor resumes at. A cursor that came
// after the push, counted by seen, resumes at once, since it may be the one the hold waits for. Otherwise conn is detached
// first, so the holder has no reader while the tender holds, and the tender waits for the next cursor. A nil conn is a spooled
// stream, which has no connection to detach.
func (t *tender) hold(ctx context.Context, conn *holder.Conn, seen uint64) (streamEnd, error) {
	t.mu.Lock()
	if t.cursors != seen {
		// The cursor taken since the push resumes the stream at its replay_from, where a restart it asked for resumes too.
		from := t.resume
		t.restart = false
		t.mu.Unlock()
		return streamEnd{from: from}, nil
	}
	t.held = true
	t.mu.Unlock()
	t.detach(conn)
	for {
		select {
		case <-ctx.Done():
			return streamEnd{}, fmt.Errorf("node: follow %s holds: %w", t.id, ctx.Err())
		case <-t.wake:
		}
		t.mu.Lock()
		if t.cursors != seen {
			t.held = false
			from := t.resume
			t.mu.Unlock()
			return streamEnd{from: from}, nil
		}
		t.mu.Unlock()
	}
}

// detach takes conn off the tender, if it is the attached connection, and closes conn, so that the holder has no reader until
// the tender attaches again. A nil conn does nothing.
func (t *tender) detach(conn *holder.Conn) {
	if conn == nil {
		return
	}
	t.mu.Lock()
	if t.conn == conn {
		t.conn = nil
		t.changeLocked()
	}
	t.mu.Unlock()
	if err := conn.Close(); err != nil {
		t.a.cfg.Logger.Warn("node: close a follow's holder connection", "follow", t.id, "err", err)
	}
}

// cursor takes a cursor for the follow. It acks the holder with the cursor's consumed and replay_from when the tender is
// attached, and otherwise keeps the ack for the next attach. A cursor that comes while the tender holds resumes it at
// replay_from. Even the first cursor can register a replacement reader: a restarted node may already have pushed output
// to the old feed. Replay from the new reader's offset when it is behind; the feed drops any overlap it already has.
// The attached connection is detached, and the stream restarts (see takeRestart).
func (t *tender) cursor(spec *fleetv1.Cursor) error {
	consumed, replayFrom := spec.GetConsumed(), spec.GetReplayFrom()
	t.mu.Lock()
	t.cursors++
	t.resume = replayFrom
	t.ack = &cursorAck{consumed: consumed, replayFrom: replayFrom}
	t.last = t.ack
	if t.held {
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
	err := t.sendAckLocked()
	if err != nil || t.held || !t.restartsLocked(spec) {
		t.mu.Unlock()
		return err
	}
	t.restart = true
	stale := t.conn
	t.conn = nil
	t.changeLocked()
	t.mu.Unlock()
	if stale != nil {
		t.detach(stale)
	}
	return nil
}

// restartsLocked reports whether a reader requests replay behind the pushed frontier. The caller holds mu.
func (t *tender) restartsLocked(spec *fleetv1.Cursor) bool {
	return spec.GetRegister() && spec.GetConsumed() == spec.GetReplayFrom() && spec.GetReplayFrom() < t.frontier
}

// takeRestart reports whether a cursor asked the stream to restart, and the offset the stream restarts at, which is the latest
// cursor's replay_from. It clears the request.
func (t *tender) takeRestart() (int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.restart {
		return 0, false
	}
	t.restart = false
	return t.resume, true
}

// advance records that the tender has pushed the stdout below end.
func (t *tender) advance(end int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frontier = max(t.frontier, end)
}

// sendAckLocked sends the pending ack to the holder, with the writes settled since the last ack, and forgets both once it has
// gone. The ack is raised to the offsets the holder has recorded, so the holder does not refuse it, and replay_from stays
// no higher than consumed. With no connection attached, or no ack pending, it sends nothing. The caller holds mu.
func (t *tender) sendAckLocked() error {
	if t.conn == nil || t.ack == nil {
		return nil
	}
	consumed := max(t.ack.consumed, t.floorConsumed)
	replayFrom := min(max(t.ack.replayFrom, t.floorReplayFrom), consumed)
	if err := t.conn.Ack(consumed, replayFrom, t.settled); err != nil {
		return fmt.Errorf("node: ack follow %s: %w", t.id, err)
	}
	t.floorConsumed = consumed
	t.floorReplayFrom = replayFrom
	t.ack = nil
	t.settled = nil
	return nil
}

// settleWrite names the write id as settled, so the holder forgets its id in the ack that carries it. An attached tender sends
// that ack now, since the holder may take no cursor for a while. A send that fails leaves the ack pending for the next attach.
func (t *tender) settleWrite(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.settledWrites[id] = true
	t.settled = append(t.settled, id)
	if t.conn == nil {
		return
	}
	t.dueAckLocked()
	if err := t.sendAckLocked(); err != nil {
		t.a.cfg.Logger.Warn("node: ack the settled writes of a follow", "follow", t.id, "err", err)
	}
}

// dueAckLocked makes the ack that carries the settled writes due when no cursor's ack is pending. It repeats the latest cursor's
// ack, which the holder already has, so it is taken again as a no-op for the offsets. With no cursor taken yet, nothing is due.
// The caller holds mu.
func (t *tender) dueAckLocked() {
	if t.ack == nil && len(t.settled) > 0 {
		t.ack = t.last
	}
}

// write writes data to the holder's stdin under id, and waits for the holder's answer, which it returns with its duplicate
// flag. A write waits for a connection while the tender has none, and a write whose connection ends before its answer is sent
// again on the next one, which the holder answers as a duplicate when it applied the write already. A write whose id has been
// settled is not written again: the holder forgot the id once it was settled, so it is answered as the write's duplicate here.
func (t *tender) write(ctx context.Context, id string, data []byte) (bool, error) {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return false, t.endedErr(id)
	}
	if t.settledWrites[id] {
		t.mu.Unlock()
		return true, nil
	}
	pending := t.writes[id]
	if pending == nil {
		pending = &pendingWrite{data: data, answered: make(chan struct{})}
		t.writes[id] = pending
	}
	for {
		if t.conn != nil && pending.sentOn != t.conn {
			pending.sentOn = t.conn
			if err := t.conn.Write(id, pending.data); err != nil {
				t.mu.Unlock()
				return false, fmt.Errorf("node: write %s to follow %s: %w", id, t.id, err)
			}
		}
		changed := t.changed
		t.mu.Unlock()
		select {
		case <-pending.answered:
			return pending.duplicate, pending.err
		case <-changed:
		case <-ctx.Done():
			return false, fmt.Errorf("node: write %s to follow %s: %w", id, t.id, ctx.Err())
		}
		t.mu.Lock()
		if t.done {
			t.mu.Unlock()
			return false, t.endedErr(id)
		}
	}
}

// answerWrite routes the holder's answer to the write id to the write that waits for it, if one does.
func (t *tender) answerWrite(id string, duplicate bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	pending := t.writes[id]
	if pending == nil {
		return
	}
	delete(t.writes, id)
	pending.duplicate = duplicate
	pending.err = err
	close(pending.answered)
}

// finish marks the tender done, and fails each write still waiting for the holder, since no answer will come once the follow has
// ended.
func (t *tender) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.done = true
	for id, pending := range t.writes {
		pending.err = t.endedErr(id)
		close(pending.answered)
		delete(t.writes, id)
	}
	t.changeLocked()
}

// endedErr is the error of a write that the follow ended before the holder answered.
func (t *tender) endedErr(write string) error {
	return fmt.Errorf("node: follow %s ended before write %s was answered", t.id, write)
}

// stopScope stops the holder's scope once its child has ended, as a launched Process does. A scope that does not stop
// is logged, since the child's exit record is already read.
func (t *tender) stopScope(ctx context.Context) {
	if err := holder.StopScope(context.WithoutCancel(ctx), t.dir, t.a.cfg.Scope); err != nil {
		t.a.cfg.Logger.WarnContext(ctx, "node: stop a follow's holder scope", "follow", t.id, "err", err)
	}
}

// cursorCount returns how many cursors the tender has taken.
func (t *tender) cursorCount() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cursors
}

// changeLocked wakes each write waiting for the connection, which has changed or the tender has finished. The caller holds mu.
func (t *tender) changeLocked() {
	close(t.changed)
	t.changed = make(chan struct{})
}

// ctxOr returns ctx's error when ctx has ended, which is why a read failed once ctx closed the connection, and err otherwise.
func ctxOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("node: follow stream: %w", ctx.Err())
	}
	return err
}

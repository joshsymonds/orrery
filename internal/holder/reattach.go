package holder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// AttachTimeout is how long Reattach waits for a holder to answer its hello and its attach.
const AttachTimeout = 5 * time.Second

// ReattachOption changes how Reattach and ReattachGate attach a holder.
type ReattachOption func(*reattachOptions)

// reattachOptions are the settings a ReattachOption changes.
type reattachOptions struct {
	// attachTimeout bounds the dial, the hello and the attach.
	attachTimeout time.Duration
	// scope is the systemd-run path the holder was launched under, or empty when it was started plainly.
	scope string
}

// WithAttachTimeout bounds the hello and the attach by d in place of AttachTimeout.
func WithAttachTimeout(d time.Duration) ReattachOption {
	return func(o *reattachOptions) {
		o.attachTimeout = d
	}
}

// WithScope names scope, the systemd-run path the holder was launched under, as LaunchConfig.Scope does. The Process
// then stops the holder's user scope once the holder has ended, as a launched holder's Process does. The scope is the
// one the holder's launch named, read from the holder's directory.
func WithScope(scope string) ReattachOption {
	return func(o *reattachOptions) {
		o.scope = scope
	}
}

// newReattachOptions returns the settings opts make, starting from AttachTimeout.
func newReattachOptions(opts []ReattachOption) reattachOptions {
	o := reattachOptions{attachTimeout: AttachTimeout}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// ErrUnattachable means a live holder could not be attached: its lock is held, yet its socket refused the connection,
// did not answer in time, spoke a wire version this controller does not attach, refused the attach, or was cut off.
var ErrUnattachable = errors.New("holder: live holder cannot be attached")

// ErrNoAnswer means the holder's socket took the connection but the holder did not answer within the attach's bound: a
// dial, hello or attach ran out of time. Reattach wraps it in ErrUnattachable. A holder that gave no answer is not asked
// again; Kill ends it.
var ErrNoAnswer = errors.New("holder: no answer in time")

// Reattach takes over the holder that serves dir, a session's holder directory, although this controller did not start
// it. It attaches to the holder at replayFrom, with the hello and the attach bounded by AttachTimeout, or the timeout
// WithAttachTimeout gives, and by ctx. It returns
// the Process, whose stdout starts at replayFrom, and the ids of the writes the holder has already applied to the child's
// stdin. The controller speaks version on the hello and the attach, so the holder must speak version or one less.
//
// ErrGone means no holder holds the session's lock: the dir is missing, or the lock is free, as it is once a holder has
// ended, whether or not its socket still exists. A holder whose exit is written and whose socket is gone has ended too, and
// is ErrGone even while another observer holds its lock. Any other failure to attach a live holder wraps ErrUnattachable.
//
// The holder is not the caller's child, so the Process learns the holder's end from the session lock: once the lock is
// free, the exit record is read for Wait and Stderr. Its fallback Stop is Stop on dir.
func Reattach(
	ctx context.Context,
	dir string,
	replayFrom int64,
	version int,
	opts ...ReattachOption,
) (*Process, []string, error) {
	return reattach(ctx, dir, replayFrom, version, dir, newReattachOptions(opts))
}

// ReattachGate takes over the gate holder that serves dir, as Reattach does, at offset 0. A gate's child starts with
// its stdin closed, so the holder applies no writes and ReattachGate reports none. The Process keeps dir once the
// holder has ended, exit record included, for the caller to clear, as a gate Launch's Process does. Its options and its
// errors are Reattach's.
func ReattachGate(ctx context.Context, dir string, opts ...ReattachOption) (*Process, error) {
	p, _, err := reattach(ctx, dir, 0, WireVersion, "", newReattachOptions(opts))
	return p, err
}

// reattach does the work of Reattach and ReattachGate, attaching at version under settings. The Process removes
// remove once the holder has ended, or keeps its directory when remove is empty.
func reattach(
	ctx context.Context,
	dir string,
	replayFrom int64,
	version int,
	remove string,
	settings reattachOptions,
) (*Process, []string, error) {
	lockPath := filepath.Join(dir, LockName)
	lock, err := os.OpenFile(filepath.Clean(lockPath), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, ErrGone
	}
	if err != nil {
		return nil, nil, unattachable(fmt.Errorf("holder: open lock %s: %w", lockPath, err))
	}
	free, err := tryLock(lock)
	if err != nil {
		return nil, nil, unattachable(errors.Join(err, lock.Close()))
	}
	if free {
		return nil, nil, errors.Join(ErrGone, lock.Close())
	}
	// A live holder whose wire file names another version is never sent a frame. It is refused here, and Stop is the
	// call that stops it.
	holderWire, err := readWire(dir)
	if err != nil {
		return nil, nil, failedAttach(dir, lock, err)
	}
	if holderWire != WireVersion {
		versionErr := &VersionError{Session: filepath.Base(dir), Holder: holderWire, Controller: version}
		return nil, nil, failedAttach(dir, lock, versionErr)
	}
	sock, err := SocketPath(dir)
	if err != nil {
		return nil, nil, failedAttach(dir, lock, err)
	}
	// The scope is the one this holder's launch named, which its directory's nonce gives, so it is read before the attach.
	scope, err := readScopeStopper(dir, settings.scope)
	if err != nil {
		return nil, nil, failedAttach(dir, lock, err)
	}
	conn, attached, err := attachBounded(ctx, sock, replayFrom, version, settings.attachTimeout)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if err != nil {
		return nil, nil, failedAttach(dir, lock, err)
	}
	held := watchHolder(dir, lock)
	// The scope is stopped once the holder ends, long after the attach, so its stop does not end with ctx.
	process := newAttachedProcess(context.WithoutCancel(ctx), held, conn, sock, remove, replayFrom, attached, scope)
	return process, attached.Written, nil
}

// unattachable wraps cause in ErrUnattachable.
func unattachable(cause error) error {
	return fmt.Errorf("%w: %w", ErrUnattachable, cause)
}

// failedAttach returns the error for an attach of the holder in dir, whose session lock lock holds the open file of, which
// failed with cause, and closes lock. A lock free by now means the holder has ended, so the error is ErrGone. A lock still
// held is not proof of a live holder, since every observer of a holder takes the lock to probe it, and a holder that has
// ended keeps it held for as long as such a probe runs. So a holder whose exit is written and whose socket is gone has
// ended, and is ErrGone too. Any other lock still held is a live holder that cannot be attached.
func failedAttach(dir string, lock *os.File, cause error) error {
	free, probeErr := tryLock(lock)
	closeErr := lock.Close()
	switch {
	case probeErr != nil:
		return unattachable(errors.Join(cause, probeErr, closeErr))
	case free:
		return errors.Join(ErrGone, closeErr)
	}
	ended, endedErr := endedHolder(dir)
	switch {
	case endedErr != nil:
		return unattachable(errors.Join(cause, endedErr, closeErr))
	case ended:
		return errors.Join(ErrGone, closeErr)
	default:
		return unattachable(errors.Join(cause, closeErr))
	}
}

// endedHolder reports whether the holder in dir has ended, as its files show it without its session lock: it has written
// its exit record, and its socket is gone. A holder writes its exit record before it closes its listener, which removes the
// socket, so both hold once it has ended. A holder whose socket is still there has not closed its listener, and a holder
// with no exit record has not ended, whatever its socket.
func endedHolder(dir string) (bool, error) {
	sock, err := SocketPath(dir)
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(sock)
	switch {
	case err == nil:
		return false, nil
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("holder: inspect socket %s: %w", sock, err)
	}
	_, found, err := readGoneExit(dir)
	return found, err
}

// tryLock takes the session lock that lock holds the open file of, when no other open file holds it, and reports whether
// it did. A lock taken is held until lock is closed.
func tryLock(lock *os.File) (bool, error) {
	err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return false, nil
	default:
		return false, fmt.Errorf("holder: lock %s: %w", lock.Name(), err)
	}
}

// awaitFree waits until no other open file holds the session lock that lock holds the open file of, then takes it. It
// waits on lock, not on the path, so it waits on the lock the holder held even when the path has since been removed.
func awaitFree(lock *os.File) error {
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, syscall.EINTR):
			continue
		default:
			return fmt.Errorf("holder: wait for lock %s: %w", lock.Name(), err)
		}
	}
}

// attachResult is what the exchange in exchangeBounded returned.
type attachResult struct {
	attached Frame
	err      error
}

// attachBounded dials the holder on sock, greets it at version and attaches it at replayFrom, all within timeout and ctx.
// It returns the connection and the attached frame. The connection's deadline is cleared, since its stream runs on.
// When ctx ends first, the connection is closed, which ends the exchange.
func attachBounded(
	ctx context.Context,
	sock string,
	replayFrom int64,
	version int,
	timeout time.Duration,
) (*Conn, Frame, error) {
	due := time.Now().Add(timeout)
	dialer := net.Dialer{Deadline: due}
	raw, err := dialer.DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, Frame{}, fmt.Errorf("holder: dial %s: %w", sock, dialRanOut(ctx, err))
	}
	return exchangeBounded(ctx, raw, sock, replayFrom, version, due)
}

// exchangeBounded greets the holder on raw and attaches it at replayFrom, speaking version. name names the holder in
// errors. The exchange is bounded by due and ctx. It returns the connection and the attached frame. The connection's
// deadline is cleared, since its stream runs on. When ctx ends first, the connection is closed, which ends the exchange.
func exchangeBounded(
	ctx context.Context,
	raw net.Conn,
	name string,
	replayFrom int64,
	version int,
	due time.Time,
) (*Conn, Frame, error) {
	conn := &Conn{conn: raw, frames: NewFrameReader(raw), controllerVersion: version}
	if err := raw.SetDeadline(due); err != nil {
		return nil, Frame{}, conn.closeAfter(fmt.Errorf("holder: set deadline on %s: %w", name, err))
	}
	exchanged := make(chan attachResult, 1)
	go func() {
		attached, exchangeErr := exchangeAttach(conn, replayFrom)
		exchanged <- attachResult{attached: attached, err: exchangeErr}
	}()
	select {
	case <-ctx.Done():
		return nil, Frame{}, conn.closeAfter(fmt.Errorf("holder: attach to %s: %w", name, ctx.Err()))
	case res := <-exchanged:
		if res.err != nil {
			return nil, Frame{}, res.err
		}
		if err := raw.SetDeadline(time.Time{}); err != nil {
			return nil, Frame{}, conn.closeAfter(fmt.Errorf("holder: clear deadline on %s: %w", name, err))
		}
		return conn, res.attached, nil
	}
}

// dialRanOut returns err, the error of a dial within an attach's bound and ctx, with os.ErrDeadlineExceeded added when
// the dial ran out of the bound. net reports a dial past its deadline as its i/o timeout, which matches
// context.DeadlineExceeded and not os.ErrDeadlineExceeded as a read or write past its deadline does. With ctx still
// live, the deadline the dial ran out of is the bound's, so the holder gave no answer within it, the same as when a hello
// or an attach runs out of the bound.
func dialRanOut(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return fmt.Errorf("%w: %w", os.ErrDeadlineExceeded, err)
	}
	return err
}

// exchangeAttach greets the holder on conn and attaches it at replayFrom. A failure closes conn.
func exchangeAttach(conn *Conn, replayFrom int64) (Frame, error) {
	if err := conn.greet(); err != nil {
		return Frame{}, conn.closeAfter(err)
	}
	return conn.Attach(replayFrom)
}

// attachedHolder is the heldProcess of a holder that Reattach attached. The holder is not the caller's child, so its end
// is the session lock's: done closes once the lock is free. The exit record is read while the lock is still held, so no
// holder's directory is cleared before it is read.
type attachedHolder struct {
	dir string
	// done closes once the holder has ended. gone and err are set before it closes: gone is the holder's end as Gone
	// reports it, and err is why the end could not be read.
	done chan struct{}
	gone *Gone
	err  error
}

// watchHolder returns the heldProcess of the holder in dir whose session lock lock holds the open file of. A goroutine
// waits for the holder's end and reads it, which closes lock and so releases the lock.
func watchHolder(dir string, lock *os.File) *attachedHolder {
	h := &attachedHolder{dir: dir, done: make(chan struct{})}
	go func() {
		defer close(h.done)
		h.gone, h.err = awaitEnd(dir, lock)
	}()
	return h
}

// awaitEnd waits until the session lock that lock holds the open file of is free, then takes it, reads the holder's end
// in dir, and closes lock.
func awaitEnd(dir string, lock *os.File) (*Gone, error) {
	if err := awaitFree(lock); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	gone, err := readEnd(dir)
	return gone, errors.Join(err, lock.Close())
}

// readEnd returns the holder's end in dir as a Gone: the exit record the holder wrote there, if it wrote one. A holder
// killed before it wrote one has a Gone with no exit record, which Gone.Wait reports. The caller holds the session lock.
func readEnd(dir string) (*Gone, error) {
	exit, found, err := readEndedExit(dir)
	if err != nil {
		return nil, err
	}
	gone := &Gone{dir: dir}
	if found {
		gone.exit = &exit
	}
	return gone, nil
}

// Done returns the channel that closes once the holder has ended.
func (h *attachedHolder) Done() <-chan struct{} {
	return h.done
}

// Wait returns the holder's end as Gone.Wait reports it, or the error that kept the end from being read.
func (h *attachedHolder) Wait() error {
	<-h.done
	if h.err != nil {
		return h.err
	}
	return h.gone.Wait()
}

// Stderr returns the exit record's stderr tail once the holder has ended, and "" before then.
func (h *attachedHolder) Stderr() string {
	select {
	case <-h.done:
	default:
		return ""
	}
	if h.gone == nil {
		return ""
	}
	return h.gone.Stderr()
}

// Stop stops the holder serving dir, as Stop does, and gives it holderStopTimeout to end. Process uses it only when the
// holder's socket refuses a stop.
func (h *attachedHolder) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), holderStopTimeout)
	defer cancel()
	return Stop(ctx, h.dir)
}

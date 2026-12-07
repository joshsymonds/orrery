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

// clearLockRetry is how often Clear retries the session lock while a stopped holder still holds it.
const clearLockRetry = 10 * time.Millisecond

// stopKillReserve is the part of ctx's time that Stop keeps back from the wait for a holder's answer. Once that wait
// ends, Stop still needs time to kill the holder and its child and to see the session lock free.
const stopKillReserve = time.Second

// stopAnswerDivisor makes the answer's share of the time left at least 1/stopAnswerDivisor, so a short deadline still
// gives a holder that is stopping a chance to answer.
const stopAnswerDivisor = 2

// Stop ends the holder serving dir, a session's holder directory, and leaves dir in place. It sends stop over the holder's
// socket and waits for the holder to answer stopped, but not past ctx's deadline, so a holder that never answers does not
// hang it. When that fails while the session lock is still held, Stop SIGKILLs the holder that dir's pids record names
// and then the child it records, each only when /proc confirms the recorded start. Stop then waits until the session
// lock is free and releases it. It never creates the lock file: a lock file removed while Stop waits, as a Clear of dir
// running beside it removes it, means the holder has ended and dir is cleared, so Stop returns nil. A holder whose wire
// file names another version than WireVersion, or none, is never sent a frame: Stop stops it by signal the same way, and
// returns an error that wraps ErrUnattachable and a *VersionError. When ctx ends first, Stop returns an error that wraps
// ErrLocked. A dir that does not exist has no holder, so Stop returns nil for it.
func Stop(ctx context.Context, dir string) error {
	return stopWith(ctx, dir, SystemClock{})
}

// stopWith is Stop with the wait for the holder's answer, and the wait for its lock, timed on clock.
func stopWith(ctx context.Context, dir string, clock Clock) error {
	present, err := dirPresent(dir)
	if err != nil || !present {
		return err
	}
	lock, err := stopHolder(ctx, dir, clock, awaitExistingLock)
	if errors.Is(err, ErrGone) {
		// The lock file was removed while Stop waited: the holder has ended, and dir was cleared beside this stop.
		return nil
	}
	var closeErr error
	if lock != nil {
		if closeErr = lock.Close(); closeErr != nil {
			closeErr = fmt.Errorf("holder: release lock of %s: %w", dir, closeErr)
		}
	}
	if err != nil {
		return errors.Join(fmt.Errorf("holder: stop %s: %w", dir, err), closeErr)
	}
	return closeErr
}

// Kill ends the holder serving dir without asking it, for a holder that has already failed to answer: it SIGKILLs the
// holder that dir's pids record names, and then the child it records, as Stop does once a holder gives no answer, and
// returns once the session lock is free. A holder of another wire is found from the live system instead, as Stop finds
// it, since its pids record is not this wire's. Kill signals nothing when the lock is free, when dir holds no pids record,
// or when /proc does not confirm the recorded start of a holder of this wire. Kill never creates the lock file: a lock file
// that is missing, or removed while Kill waits, as a Clear of dir running beside it removes it, means the holder has
// ended, so Kill returns nil. A dir that does not exist has no holder, so Kill returns nil. When ctx has ended, Kill
// signals nothing and returns ctx's error; when ctx ends while the lock is still held, it returns an error that wraps
// ErrLocked.
func Kill(ctx context.Context, dir string) error {
	return killWith(ctx, dir, SystemClock{})
}

// killWith is Kill with the wait for the holder's lock timed on clock.
func killWith(ctx context.Context, dir string, clock Clock) error {
	present, err := dirPresent(dir)
	if err != nil || !present {
		return err
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("holder: kill %s: %w", dir, err)
	}
	if err = killUnattachable(ctx, dir); err != nil {
		return fmt.Errorf("holder: kill %s: %w", dir, err)
	}
	lock, err := awaitExistingLock(ctx, filepath.Join(dir, LockName), clock)
	if errors.Is(err, ErrGone) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("holder: kill %s: %w", dir, err)
	}
	if closeErr := lock.Close(); closeErr != nil {
		return fmt.Errorf("holder: release lock of %s: %w", dir, closeErr)
	}
	return nil
}

// Clear empties the session holder directory dir so a new holder can start there. A holder serving dir's socket is
// stopped first, as Stop stops it, and the session lock stays held until dir is removed. A holder of another wire is
// stopped by signal, and removed with dir all the same. Once the session lock is free, Clear removes dir with everything
// in it. A dir that does not exist is already empty, so Clear returns nil. When ctx ends while the lock is still held,
// Clear returns an error that wraps ErrLocked and leaves dir in place.
func Clear(ctx context.Context, dir string) error {
	return clearWith(ctx, dir, SystemClock{})
}

// clearWith is Clear with the wait for the holder's answer timed on clock.
func clearWith(ctx context.Context, dir string, clock Clock) error {
	present, err := dirPresent(dir)
	if err != nil || !present {
		return err
	}
	// Clear holds the lock while it removes dir, so no holder starts there in between; a dir whose lock file is missing
	// gets one for the removal.
	lock, err := stopHolder(ctx, dir, clock, awaitLock)
	// A holder of another wire is stopped by signal, and its lock comes with the error that names it. Clear's job is the
	// removal, which goes ahead. Any other failure leaves dir in place.
	if err != nil && (lock == nil || !errors.Is(err, ErrUnattachable)) {
		// The controller of a holder that ended removes its directory, and can do so while this clear runs. A
		// directory gone by now is as cleared as this clear would leave it.
		if stillPresent, checkErr := dirPresent(dir); checkErr == nil && !stillPresent {
			return nil
		}
		return fmt.Errorf("holder: clear %s: %w", dir, err)
	}
	removeErr := os.RemoveAll(dir)
	if removeErr != nil {
		removeErr = fmt.Errorf("holder: remove %s: %w", dir, removeErr)
	}
	return errors.Join(removeErr, lock.Close())
}

// dirPresent reports whether dir exists. A dir that does not exist is reported as absent, not as an error.
func dirPresent(dir string) (bool, error) {
	_, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("holder: inspect %s: %w", dir, err)
	}
	return true, nil
}

// lockWait takes the session lock at path once no holder holds it, retrying on clock while one does. awaitLock creates a
// lock file that is missing, and awaitExistingLock never does, and reports a missing or removed one as ErrGone.
type lockWait func(ctx context.Context, path string, clock Clock) (*os.File, error)

// stopHolder stops the holder serving dir, as Stop does, and returns the session lock once wait has found it free and
// taken it. The wait for the holder's answer is timed on clock: it ends answerWait of the time left before ctx's
// deadline, and has no bound when ctx has none. The caller holds the lock until it has left dir or removed it, so no
// holder starts there in between. A wait that finds the lock file missing or removed returns ErrGone, which stopHolder
// returns as it is. The holder is killed only while ctx is live: a caller whose ctx has ended asked Stop to give up, not
// to kill. A live holder whose wire file names another version than WireVersion is never dialed: stopHolder stops it by
// signal, and returns its lock with an error that wraps ErrUnattachable and a *VersionError.
func stopHolder(ctx context.Context, dir string, clock Clock, wait lockWait) (*os.File, error) {
	sock, err := SocketPath(dir)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, LockName)
	held, err := lockHeld(lockPath)
	if err != nil {
		return nil, err
	}
	if held {
		wire, wireErr := readWire(dir)
		if wireErr != nil {
			return nil, wireErr
		}
		if wire != WireVersion {
			versionErr := &VersionError{Session: filepath.Base(dir), Holder: wire, Controller: WireVersion}
			return stopOtherWire(ctx, lockPath, clock, wait, versionErr)
		}
	}
	var due <-chan time.Time
	if deadline, ok := ctx.Deadline(); ok {
		due = clock.After(answerWait(time.Until(deadline)))
	}
	if stopErr := stopBounded(ctx, sock, due); stopErr != nil && ctx.Err() == nil {
		if err = killUnattachable(ctx, dir); err != nil {
			return nil, errors.Join(stopErr, err)
		}
	}
	return wait(ctx, lockPath, clock)
}

// stopOtherWire stops by signal the live holder whose lock is at lockPath and whose wire file names another version,
// which is never sent a frame. Once wait has found the holder's lock free, it returns the lock with an error that wraps
// ErrUnattachable and versionErr; a lock file that wait reports gone (ErrGone) is returned as no lock, with that error.
// The holder is killed only while ctx is live, as stopHolder kills a holder.
func stopOtherWire(
	ctx context.Context, lockPath string, clock Clock, wait lockWait, versionErr *VersionError,
) (*os.File, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		// The lock is still held, and the caller gave up: it is ErrLocked, as awaitLock reports it.
		return nil, errors.Join(versionErr, ErrLocked, ctxErr)
	}
	if err := killOtherWire(ctx, lockPath); err != nil {
		return nil, unattachable(errors.Join(versionErr, err))
	}
	lock, err := wait(ctx, lockPath, clock)
	if err != nil && !errors.Is(err, ErrGone) {
		return nil, errors.Join(versionErr, err)
	}
	return lock, fmt.Errorf("%w: %w", ErrUnattachable, versionErr)
}

// clearUnwiredEnded clears dir when it is the directory of an ended holder of another wire: its session lock file is
// free, and its wire file names a version other than WireVersion, or none. It holds the lock while it removes dir, so
// no holder starts there meanwhile, and reports whether it cleared dir. A dir with no lock file holds no holder, and is
// left alone. A dir whose lock is held is a live holder's: it is left alone too, and the error wraps ErrUnattachable.
func clearUnwiredEnded(dir string) (bool, error) {
	version, err := readWire(dir)
	if err != nil || version == WireVersion {
		return false, err
	}
	lockPath := filepath.Join(dir, LockName)
	file, err := openLock(lockPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lock, err := takeLock(file, lockPath)
	if errors.Is(err, ErrLocked) {
		versionErr := &VersionError{Session: filepath.Base(dir), Holder: version, Controller: WireVersion}
		return false, unattachable(versionErr)
	}
	if err != nil {
		return false, err
	}
	removeErr := os.RemoveAll(dir)
	closeErr := lock.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("holder: release lock %s: %w", lockPath, closeErr)
	}
	if removeErr != nil {
		removeErr = fmt.Errorf("holder: clear ended holder of wire %d in %s: %w", version, dir, removeErr)
		return false, errors.Join(removeErr, closeErr)
	}
	return true, closeErr
}

// answerWait returns how long a stop waits for a holder's answer when left is the time before ctx's deadline: the longer
// of left less stopKillReserve and the share of left that stopAnswerDivisor names, so a holder that never answers still
// leaves time to be killed and for the lock to be seen free.
func answerWait(left time.Duration) time.Duration {
	return max(left-stopKillReserve, left/stopAnswerDivisor)
}

// stopBounded dials the holder on sock, sends it stop and waits for it to answer stopped. due bounds each step: the dial,
// the hello the holder answers, and the wait for stopped all end once it delivers, with an error that wraps
// os.ErrDeadlineExceeded, or once ctx ends. A nil due leaves them bounded by ctx alone. Dial waits for the hello with no
// deadline, so the exchange runs here, on a goroutine whose connection is closed when the bound or ctx ends first.
func stopBounded(ctx context.Context, sock string, due <-chan time.Time) error {
	answerCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if due != nil {
		go func() {
			select {
			case <-due:
				cancel(os.ErrDeadlineExceeded)
			case <-answerCtx.Done():
			}
		}()
	}
	var dialer net.Dialer
	raw, err := dialer.DialContext(answerCtx, "unix", sock)
	if err != nil {
		return fmt.Errorf("holder: dial %s: %w", sock, errors.Join(err, context.Cause(answerCtx)))
	}
	conn := &Conn{conn: raw, frames: NewFrameReader(raw), controllerVersion: WireVersion}
	stopped := make(chan error, 1)
	go func() {
		if greetErr := conn.greet(); greetErr != nil {
			stopped <- conn.closeAfter(greetErr)
			return
		}
		stopped <- conn.Stop()
	}()
	select {
	case err = <-stopped:
		return err
	case <-answerCtx.Done():
	}
	// An answer that came as the bound fired still counts.
	select {
	case err = <-stopped:
		return err
	default:
	}
	return conn.closeAfter(fmt.Errorf("holder: stop %s: no answer: %w", sock, context.Cause(answerCtx)))
}

// killUnattachable SIGKILLs the holder of dir and the child it started, when the session lock is still held, and returns
// once both have stopped. A holder of this wire is named by the pids record it wrote, and killUnattachable does nothing
// when the lock is free, when dir holds no pids record, or when /proc does not confirm the recorded start of the holder,
// so it signals no process that the record does not name. A killed holder frees its session lock while it exits, before
// /proc shows it stopped, so the wait is on /proc, not on the lock. A holder of another wire is found from the live
// system by killOtherWire, since its record is not one this build can read.
func killUnattachable(ctx context.Context, dir string) error {
	lockPath := filepath.Join(dir, LockName)
	held, err := lockHeld(lockPath)
	if err != nil || !held {
		return err
	}
	wire, err := readWire(dir)
	if err != nil {
		return err
	}
	if wire != WireVersion {
		return killOtherWire(ctx, lockPath)
	}
	pids, err := ReadPids(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	running, err := Running(pids.Holder, pids.HolderStart)
	if err != nil || !running {
		return err
	}
	if err = syscall.Kill(pids.Holder, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("holder: kill holder %d: %w", pids.Holder, err)
	}
	if childErr := stopRecordedChild(ctx, dir); childErr != nil {
		return childErr
	}
	return awaitProcsStopped(ctx, []procRef{{pid: pids.Holder, start: pids.HolderStart}})
}

// killOtherWire SIGKILLs the live holder that holds the session lock at lockPath, and the child that holder started, and
// returns once both have stopped: a killed holder frees its lock while it exits, before /proc shows it stopped, so a
// caller that waited on the lock alone could find it still running. It is for a holder of another wire, whose records this build cannot decode, so it
// reads nothing in the holder's directory. The holder is the process lockHolder names, and the child is each process whose
// parent is the holder. Only those processes are signaled. The children are found, and their starts read, before the
// holder is killed, since a child of a dead holder has a new parent and can no longer be named.
func killOtherWire(ctx context.Context, lockPath string) error {
	holder, err := awaitLockHolder(ctx, lockPath, SystemClock{}, lockHolder)
	if err != nil || holder == 0 {
		return err
	}
	holderStart, err := procStartTime(holder)
	if err != nil || holderStart == "" {
		return err
	}
	children, err := childrenOf(holder)
	if err != nil {
		return err
	}
	for _, child := range children {
		running, runErr := Running(child.pid, child.start)
		if runErr != nil {
			return runErr
		}
		if !running {
			continue
		}
		// StartChild gives the child a process group of its own, so the group holds the child and whatever it started.
		if err = syscall.Kill(-child.pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("holder: kill child group %d: %w", child.pid, err)
		}
	}
	running, err := Running(holder, holderStart)
	if err != nil || !running {
		return err
	}
	if err = syscall.Kill(holder, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("holder: kill holder %d: %w", holder, err)
	}
	return awaitProcsStopped(ctx, append(children, procRef{pid: holder, start: holderStart}))
}

// lockHeld reports whether the session lock at path is held. A lock that is free is taken and released again. A lock
// file that does not exist is no holder: lockHeld reports it not held and never creates it.
func lockHeld(path string) (bool, error) {
	file, err := openLock(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lock, err := takeLock(file, path)
	if errors.Is(err, ErrLocked) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if closeErr := lock.Close(); closeErr != nil {
		return false, fmt.Errorf("holder: release lock %s: %w", path, closeErr)
	}
	return false, nil
}

// awaitLock takes the session lock at path, creating its file when it is missing. While another holder still holds it,
// awaitLock retries every clearLockRetry on clock. When ctx ends first, it returns the last ErrLocked error.
func awaitLock(ctx context.Context, path string, clock Clock) (*os.File, error) {
	for {
		lock, err := Lock(path)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, ErrLocked) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-clock.After(clearLockRetry):
		}
	}
}

// awaitExistingLock takes the session lock at path without creating its file, so a wait on a holder's end never
// recreates a lock that is gone. A lock file that does not exist is ErrGone, and so is one removed while it waits.
// While another holder still holds the lock, awaitExistingLock retries every clearLockRetry on clock. When ctx ends
// first, it returns the last ErrLocked error.
func awaitExistingLock(ctx context.Context, path string, clock Clock) (*os.File, error) {
	for {
		file, err := openLock(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrGone
		}
		if err != nil {
			return nil, err
		}
		lock, err := takeLock(file, path)
		if errors.Is(err, ErrLocked) {
			select {
			case <-ctx.Done():
				return nil, err
			case <-clock.After(clearLockRetry):
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		named, err := namesLock(path, lock)
		if err != nil {
			return nil, errors.Join(err, lock.Close())
		}
		if named {
			return lock, nil
		}
		// The lock was removed, or a newer lock file took its place, while this wait ran. Open the path again: a
		// missing file is ErrGone, and a newer lock is waited on in turn.
		if closeErr := lock.Close(); closeErr != nil {
			return nil, fmt.Errorf("holder: release lock %s: %w", path, closeErr)
		}
	}
}

// namesLock reports whether path still names the file that lock has open. A path that does not exist names no file,
// and neither does one with a file where a directory above it was.
func namesLock(path string, lock *os.File) (bool, error) {
	held, err := lock.Stat()
	if err != nil {
		return false, fmt.Errorf("holder: inspect lock %s: %w", path, err)
	}
	current, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("holder: inspect lock %s: %w", path, err)
	}
	return os.SameFile(held, current), nil
}

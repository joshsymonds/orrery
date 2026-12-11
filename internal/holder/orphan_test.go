package holder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// orphanChildScript is the child an orphan test's holder runs. exec makes the child the sleep, so the child's pid is
// the sleep's.
const orphanChildScript = "exec sleep 600"

// procStatOf reads process pid's state letter and start time from /proc in one read. ok is false when /proc holds no
// stat for pid, which includes a process reaped between the open and the read (ESRCH). The test reads /proc itself, so
// its checks do not depend on the code they test.
func procStatOf(t *testing.T, pid int) (state, start string, ok bool) {
	t.Helper()
	state, start, _, ok = procStatFlags(t, pid)
	return state, start, ok
}

// procStatFlags returns process pid's state, start time and kernel flags from /proc, with ok false once /proc no
// longer holds it.
func procStatFlags(t *testing.T, pid int) (state, start string, flags uint64, ok bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return "", "", 0, false
	}
	if err != nil {
		t.Fatalf("read /proc/%d/stat: %v", pid, err)
	}
	fields := strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:]))
	if len(fields) <= pidsStartField {
		t.Fatalf("/proc/%d/stat has %d fields after its command name: %q", pid, len(fields), raw)
	}
	flags, err = strconv.ParseUint(fields[procFlagsField], 10, 64)
	if err != nil {
		t.Fatalf("/proc/%d/stat flags %q: %v", pid, fields[procFlagsField], err)
	}
	return fields[0], fields[pidsStartField], flags, true
}

const (
	// procFlagsField is the index of field 9, the kernel flags, among the fields after a stat line's command name.
	procFlagsField = 9 - 3
	// procExiting is the kernel's PF_EXITING flag. The kernel sets it when a process starts to exit, before it closes
	// the process's files and so frees its locks, and well before the process is a zombie.
	procExiting = 0x4
)

// procRunning reports whether /proc holds process pid with start start that is neither a zombie nor exiting. A killed
// process frees its locks while it exits, so a caller that saw its lock free sees it exiting here, never running.
func procRunning(t *testing.T, pid int, start string) bool {
	t.Helper()
	state, got, flags, ok := procStatFlags(t, pid)
	return ok && state != "Z" && flags&procExiting == 0 && got == start
}

// pidfdOf opens a pidfd for the process that holds pid now. The pidfd stays with that process, so it becomes readable
// when that process exits even if pid is reused later. ok is false when no process holds pid: the process has exited
// and been reaped already.
func pidfdOf(t *testing.T, pid int) (int, bool) {
	t.Helper()
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return 0, false
	}
	if err != nil {
		t.Fatalf("pidfd_open %d: %v", pid, err)
	}
	return fd, true
}

// closePidfd closes fd, a pidfd a wait opened.
func closePidfd(t *testing.T, fd int) {
	t.Helper()
	if err := unix.Close(fd); err != nil {
		t.Errorf("close pidfd: %v", err)
	}
}

// awaitPidfdExit blocks until the process of pidfd fd exits, which the kernel reports by making the pidfd readable. It
// then closes fd. The poll has no timeout of its own: a process that never exits ends the wait only at the test
// binary's timeout.
func awaitPidfdExit(t *testing.T, fd, pid int) {
	t.Helper()
	defer closePidfd(t, fd)
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		_, err := unix.Poll(fds, -1)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			t.Fatalf("poll the pidfd of process %d: %v", pid, err)
		}
		break
	}
	if fds[0].Revents&unix.POLLIN == 0 {
		t.Fatalf("the pidfd of process %d polled %#x, want it readable", pid, fds[0].Revents)
	}
}

// awaitExit waits until process pid exits, as a zombie or gone, with no deadline of its own. A pid no process holds has
// already exited.
func awaitExit(t *testing.T, pid int) {
	t.Helper()
	fd, ok := pidfdOf(t, pid)
	if !ok {
		return
	}
	awaitPidfdExit(t, fd, pid)
}

// awaitStopped waits until process pid with start start no longer runs, with no deadline of its own. The pidfd is opened
// before the first check, so it names the process that check saw, and not one that later takes pid.
func awaitStopped(t *testing.T, pid int, start string) {
	t.Helper()
	fd, ok := pidfdOf(t, pid)
	if !ok {
		return
	}
	if !procRunning(t, pid, start) {
		closePidfd(t, fd)
		return
	}
	awaitPidfdExit(t, fd, pid)
	if procRunning(t, pid, start) {
		t.Fatalf("process %d still runs after its pidfd reported it exited", pid)
	}
}

// awaitState waits until process pid is a zombie, with no deadline of its own. A process reaches state Z only by
// exiting, so the wait blocks on the exit; want must be Z, and any other state fails at once, since no exit leads to it.
func awaitState(t *testing.T, pid int, want string) {
	t.Helper()
	if want != "Z" {
		t.Fatalf("awaitState waits for process %d to exit, so it can only await state Z, not %s", pid, want)
	}
	awaitExit(t, pid)
	state, _, ok := procStatOf(t, pid)
	if !ok || state != want {
		t.Fatalf("process %d is not in state %s after it exited: present %v, state %q", pid, want, ok, state)
	}
}

// pidExited returns a channel that closes once process pid has exited: /proc no longer holds it, or holds it as a
// zombie. The poll stops when the test ends.
func pidExited(t *testing.T, pid int) <-chan struct{} {
	t.Helper()
	ctx := t.Context()
	stat := filepath.Join("/proc", strconv.Itoa(pid), "stat")
	exited := make(chan struct{})
	go func() {
		ticker := time.NewTicker(holderPoll)
		defer ticker.Stop()
		for {
			raw, err := os.ReadFile(stat)
			if err != nil {
				break
			}
			if fields := strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:])); len(fields) == 0 ||
				fields[0] == "Z" || fields[0] == "X" {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
		close(exited)
	}()
	return exited
}

// killGroupAndAwait SIGKILLs the process group led by pid when process pid with start still runs, and waits until it
// has stopped. A process that has already stopped is left alone.
func killGroupAndAwait(t *testing.T, pid int, start string) {
	t.Helper()
	if !procRunning(t, pid, start) {
		return
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Errorf("kill process group %d: %v", pid, err)
	}
	awaitStopped(t, pid, start)
}

// reap kills cmd's process unless the test already waited for it, then waits for it so it is not left a zombie.
func reap(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if cmd.ProcessState != nil {
		return
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("kill process %d: %v", cmd.Process.Pid, err)
	}
	// Wait reports the signal that killed the process, which is the expected end.
	_ = cmd.Wait()
}

// startSleeper starts a sleep in its own process group, so a test can signal the group as StopOrphan does. The test's
// cleanup kills the group and reaps the sleep. It returns the sleep's pid and start time.
func startSleeper(t *testing.T) (int, string) {
	t.Helper()
	cmd := exec.Command(shPath(t), "-c", orphanChildScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleeper: %v", err)
	}
	pid := cmd.Process.Pid
	start := procStartOf(t, pid)
	t.Cleanup(func() {
		killGroupAndAwait(t, pid, start)
		reap(t, cmd)
	})
	return pid, start
}

// startOrphan runs a holder whose child sleeps, then SIGKILLs the holder once the holder's pids record is written. The
// child outlives its holder. It returns the session's holder dir and the record. The test's cleanup kills the child.
func startOrphan(t *testing.T) (string, Pids) {
	t.Helper()
	root := launchRoot(t)
	dir, err := SessionDir(filepath.Join(root, holdersName), testSession)
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}
	holder := exec.Command(orreryPath(t), "holder", "--session", testSession, "--state-dir", root, "--",
		shPath(t), "-c", orphanChildScript)
	if err = holder.Start(); err != nil {
		t.Fatalf("start holder: %v", err)
	}
	t.Cleanup(func() { reap(t, holder) })
	recordPath := filepath.Join(dir, PidsName)
	awaitFile(t, pidExited(t, holder.Process.Pid), recordPath)
	pids := readPidsRecord(t, recordPath)
	t.Cleanup(func() { killGroupAndAwait(t, pids.Child, pids.ChildStart) })

	if err = holder.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL holder %d: %v", holder.Process.Pid, err)
	}
	// Wait reports the signal that killed the holder, which is the expected end.
	if waitErr := holder.Wait(); waitErr == nil {
		t.Fatalf("holder %d exited without error after SIGKILL", holder.Process.Pid)
	}
	if !procRunning(t, pids.Child, pids.ChildStart) {
		t.Fatalf("child %d ended with its holder, so the test has no orphan", pids.Child)
	}
	return dir, pids
}

// sessionDir returns an empty, private holder dir for one session under a short root that the test removes.
func sessionDir(t *testing.T) string {
	t.Helper()
	dir, err := SessionDir(filepath.Join(launchRoot(t), holdersName), testSession)
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}
	if err = PrepareDir(dir); err != nil {
		t.Fatalf("PrepareDir: %v", err)
	}
	return dir
}

// writeRecord writes a pids record into dir that names child with start childStart and this test process as the
// holder.
func writeRecord(t *testing.T, dir string, pids Pids) {
	t.Helper()
	if err := WritePids(filepath.Join(dir, PidsName), pids); err != nil {
		t.Fatalf("WritePids: %v", err)
	}
}

func TestOrphanReadPidsReturnsTheRecordWritten(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	want := Pids{Holder: 11, HolderStart: "100", Child: 22, ChildStart: "200"}
	if err := WritePids(filepath.Join(dir, PidsName), want); err != nil {
		t.Fatalf("WritePids: %v", err)
	}
	got, err := ReadPids(dir)
	if err != nil {
		t.Fatalf("ReadPids: %v", err)
	}
	if got != want {
		t.Errorf("ReadPids = %+v, want %+v", got, want)
	}
}

func TestOrphanReadPidsWithoutARecordWrapsNotExist(t *testing.T) {
	t.Parallel()

	_, err := ReadPids(t.TempDir())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadPids error = %v, want one wrapping fs.ErrNotExist", err)
	}
}

func TestOrphanRunningReportsALiveProcessWithItsStart(t *testing.T) {
	pid, start := startSleeper(t)
	got, err := Running(pid, start)
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	if !got {
		t.Errorf("Running(%d, %s) = false, want true for a live process", pid, start)
	}
}

func TestOrphanRunningRefusesAStartThatDiffers(t *testing.T) {
	pid, start := startSleeper(t)
	got, err := Running(pid, start+"1")
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	if got {
		t.Errorf("Running(%d, %s) = true, want false for a start the process does not have", pid, start+"1")
	}
}

func TestOrphanRunningReportsAnAbsentPidAsNotRunning(t *testing.T) {
	t.Parallel()

	got, err := Running(absentPid, "1")
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	if got {
		t.Errorf("Running(%d) = true, want false for a pid no process holds", absentPid)
	}
}

func TestOrphanRunningReportsAZombieAsNotRunning(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	// The shell reads its stdin to the end and exits. Nothing reaps it, so it stays a zombie until the cleanup waits.
	cmd := exec.Command(shPath(t), "-c", "read line")
	cmd.Stdin = r
	if err = cmd.Start(); err != nil {
		t.Fatalf("start shell: %v", err)
	}
	t.Cleanup(func() { reap(t, cmd) })
	if err = r.Close(); err != nil {
		t.Fatalf("close read end: %v", err)
	}
	pid := cmd.Process.Pid
	start := procStartOf(t, pid)
	if err = w.Close(); err != nil {
		t.Fatalf("close write end: %v", err)
	}
	awaitState(t, pid, "Z")

	got, err := Running(pid, start)
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	if got {
		t.Errorf("Running(%d, %s) = true, want false for a zombie", pid, start)
	}
}

func TestOrphanStopOrphanKillsTheChildOfAKilledHolder(t *testing.T) {
	dir, pids := startOrphan(t)
	if err := StopOrphan(t.Context(), dir); err != nil {
		t.Fatalf("StopOrphan: %v", err)
	}
	if procRunning(t, pids.Child, pids.ChildStart) {
		t.Fatalf("child %d still runs after StopOrphan", pids.Child)
	}
}

func TestOrphanStopOrphanWithAnExitFileSignalsNothing(t *testing.T) {
	dir, pids := startOrphan(t)
	if err := WriteExit(filepath.Join(dir, ExitName), Exit{Reason: ReasonExited}); err != nil {
		t.Fatalf("WriteExit: %v", err)
	}
	if err := StopOrphan(t.Context(), dir); err != nil {
		t.Fatalf("StopOrphan: %v", err)
	}
	if !procRunning(t, pids.Child, pids.ChildStart) {
		t.Fatalf("child %d was stopped although its exit file is present", pids.Child)
	}
}

func TestOrphanStopOrphanWithoutAPidsRecordSignalsNothing(t *testing.T) {
	dir, pids := startOrphan(t)
	if err := os.Remove(filepath.Join(dir, PidsName)); err != nil {
		t.Fatalf("remove pids record: %v", err)
	}
	if err := StopOrphan(t.Context(), dir); err != nil {
		t.Fatalf("StopOrphan: %v", err)
	}
	if !procRunning(t, pids.Child, pids.ChildStart) {
		t.Fatalf("child %d was stopped although its pids record is absent", pids.Child)
	}
}

func TestOrphanStopOrphanSignalsNothingWhenTheChildStartNoLongerMatches(t *testing.T) {
	dir := sessionDir(t)
	pid, start := startSleeper(t)
	self := os.Getpid()
	writeRecord(t, dir, Pids{
		Holder:      self,
		HolderStart: procStartOf(t, self),
		Child:       pid,
		ChildStart:  start + "1",
	})
	if err := StopOrphan(t.Context(), dir); err != nil {
		t.Fatalf("StopOrphan: %v", err)
	}
	if !procRunning(t, pid, start) {
		t.Fatalf("process %d was signaled though its recorded start %s no longer matches", pid, start+"1")
	}
}

func TestOrphanStopOrphanWithAnEmptyStartReturnsAnErrorAndSignalsNothing(t *testing.T) {
	cases := []struct {
		name        string
		emptyHolder bool
	}{
		{name: "empty child start"},
		{name: "empty holder start", emptyHolder: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := sessionDir(t)
			pid, start := startSleeper(t)
			self := os.Getpid()
			pids := Pids{Holder: self, HolderStart: procStartOf(t, self), Child: pid, ChildStart: start}
			if tc.emptyHolder {
				pids.HolderStart = ""
			} else {
				pids.ChildStart = ""
			}
			writeRecord(t, dir, pids)
			if err := StopOrphan(t.Context(), dir); err == nil {
				t.Fatalf("StopOrphan = nil, want an error for a record with an empty start")
			}
			if !procRunning(t, pid, start) {
				t.Fatalf("process %d was signaled although its record has an empty start", pid)
			}
		})
	}
}

func TestOrphanStopOrphanFailsOnceItsContextIsDone(t *testing.T) {
	dir, pids := startOrphan(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StopOrphan(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("StopOrphan = %v, want context.Canceled", err)
	}
	// The group was signaled before the wait gave up, so the child still stops.
	awaitStopped(t, pids.Child, pids.ChildStart)
}

// awaitLockHolderRun runs awaitLockHolder on a session lock the test holds, with find naming no holder on its first read
// and next on every read after it, under a fake clock. A read after the second fails when next names a holder, since
// awaitLockHolder returns the holder the second read gives. It returns the clock, the channel the result arrives on, a
// channel that closes once awaitLockHolder has returned, and the held lock. The first read names no holder, so
// awaitLockHolder must arm its retry before it can return.
func awaitLockHolderRun(t *testing.T, next int) (*fakeClock, <-chan lockHolderResult, <-chan struct{}, *os.File) {
	t.Helper()
	path := filepath.Join(t.TempDir(), LockName)
	lock, err := Lock(path)
	if err != nil {
		t.Fatalf("Lock(%s): %v", path, err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	reads := 0
	find := func(got string) (int, error) {
		if got != path {
			return 0, fmt.Errorf("read the holder of %s, want the test's lock %s", got, path)
		}
		reads++
		switch {
		case reads == 1:
			return 0, nil
		case reads > 2 && next != 0:
			return 0, fmt.Errorf("read %d of the lock's holder after read 2 named %d, want none", reads, next)
		}
		return next, nil
	}
	clock := newFakeClock()
	result := make(chan lockHolderResult, 1)
	returned := make(chan struct{})
	go func() {
		holder, err := awaitLockHolder(t.Context(), path, clock, find)
		result <- lockHolderResult{holder: holder, err: err}
		close(returned)
	}()
	return clock, result, returned, lock
}

// lockHolderResult is what awaitLockHolder returned.
type lockHolderResult struct {
	holder int
	err    error
}

// TestAwaitLockHolderReadsAgainWhileTheLockIsHeld checks that a held lock whose holder one read of /proc/locks did not
// name is read again, and that the holder the next read names is returned. The kernel hands /proc/locks out a piece per
// read, so a lock taken or freed between pieces can move the holder's line out of a read; a stop that took that read for
// no holder killed nothing and waited on the live holder's lock for good.
func TestAwaitLockHolderReadsAgainWhileTheLockIsHeld(t *testing.T) {
	t.Parallel()
	clock, result, returned, _ := awaitLockHolderRun(t, 4242)
	if !clock.waitArmedOr(1, returned) {
		got := <-result
		t.Fatalf("awaitLockHolder = %d, %v before it read again, want it to wait on the held lock", got.holder, got.err)
	}
	clock.Advance(clearLockRetry)
	if got := <-result; got.holder != 4242 || got.err != nil {
		t.Fatalf("awaitLockHolder = %d, %v, want the holder the second read names, 4242", got.holder, got.err)
	}
}

// TestAwaitLockHolderReturnsNoHolderOnceTheLockIsFree checks that a held lock whose holder no read names, and which is then
// freed, gives no holder and no error: the holder ended on its own, and nothing is left to kill.
func TestAwaitLockHolderReturnsNoHolderOnceTheLockIsFree(t *testing.T) {
	t.Parallel()
	clock, result, returned, lock := awaitLockHolderRun(t, 0)
	if !clock.waitArmedOr(1, returned) {
		got := <-result
		t.Fatalf("awaitLockHolder = %d, %v before it read again, want it to wait on the held lock", got.holder, got.err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("free the lock: %v", err)
	}
	// The freed lock can still read as held for a moment: a process another parallel test forks carries the lock's file
	// description until its exec closes it. awaitLockHolder then reads again after clearLockRetry, so the clock is
	// advanced each time it waits, until it returns.
	for clock.waitArmedOr(1, returned) {
		clock.Advance(clearLockRetry)
	}
	if got := <-result; got.holder != 0 || got.err != nil {
		t.Fatalf("awaitLockHolder of a freed lock = %d, %v, want 0, nil", got.holder, got.err)
	}
}

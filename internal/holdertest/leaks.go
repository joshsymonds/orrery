package holdertest

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// procRoot is the proc file system Leaked reads.
const procRoot = "/proc"

// exitGuardMillis bounds how long reportLeaks waits for a holder whose session lock is free to exit. A holder releases
// its lock as its last act before it exits, so a passing run never waits near this long; it only keeps a holder that
// never exits from hanging the run.
const exitGuardMillis = 60_000

// Leak is a holder process a test run may have left running: its pid, its command line with its arguments joined by
// spaces, and the path of its session lock, which is empty when its command line names no session or state directory.
type Leak struct {
	PID     int
	Command string
	Lock    string
}

// Leaked returns the holders running from the orrery binary at bin, read from the proc file system at root: each live
// process whose first argument is bin and whose second is holder, with the session lock its --session and --state-dir
// name. A holder detaches from the test binary that started it, so one a test does not stop outlives the run,
// reparented to init, until its idle timeout. A process that has exited and waits to be reaped has an empty command
// line, so it is never named. A process that ends while it is read, or whose files this user cannot read, is left out.
func Leaked(root, bin string) ([]Leak, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	var leaks []Leak
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil || pid == os.Getpid() {
			continue
		}
		cmdline, readErr := os.ReadFile(filepath.Clean(filepath.Join(root, entry.Name(), "cmdline")))
		if leftOut(readErr) {
			continue
		}
		if readErr != nil {
			return nil, fmt.Errorf("read the command line of process %d: %w", pid, readErr)
		}
		args := bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0})
		if len(args) < 2 || string(args[0]) != bin || string(args[1]) != "holder" {
			continue
		}
		leaks = append(leaks, Leak{PID: pid, Command: string(bytes.Join(args, []byte(" "))), Lock: lockOf(args)})
	}
	return leaks, nil
}

// leftOut reports whether err, from reading a process's command line, leaves the process out of Leaked: the process
// ended while it was read, which a read of its proc files gives as a missing file or as ESRCH once its proc directory
// was listed, or this user cannot read its files.
func leftOut(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) || errors.Is(err, fs.ErrPermission)
}

// lockOf returns the session lock of a holder with command line args, as the holder takes it:
// <state-dir>/holders/<session>/holder.lock. It returns "" when args name no session or no state directory.
func lockOf(args [][]byte) string {
	var session, stateDir string
	for i := 2; i+1 < len(args); i++ {
		switch string(args[i]) {
		case "--":
			return joinLock(stateDir, session)
		case "--session":
			session = string(args[i+1])
		case "--state-dir":
			stateDir = string(args[i+1])
		}
	}
	return joinLock(stateDir, session)
}

// joinLock returns the lock path of session under stateDir, or "" when either is empty.
func joinLock(stateDir, session string) string {
	if stateDir == "" || session == "" {
		return ""
	}
	return filepath.Join(stateDir, "holders", session, "holder.lock")
}

// leaking reports whether leak is a holder the run left running. A holder that still holds its session lock, or whose
// lock cannot be named, is one. A holder whose lock is free has been stopped and is exiting: holder.Run releases its
// lock before the process ends, so a stop a test made can return while the holder is still alive. Such a holder is
// waited for until it exits (awaitExit), and is a leak only when it does not.
func leaking(leak Leak) (bool, error) {
	if leak.Lock == "" {
		return true, nil
	}
	held, err := lockHeld(leak.Lock)
	if err != nil || held {
		return true, err
	}
	exited, err := awaitExit(leak.PID, exitGuardMillis)
	return !exited, err
}

// lockHeld reports whether another open file holds the exclusive flock a holder takes on its session lock at path. A
// lock file that does not exist is not held. The probe opens the file without creating it.
func lockHeld(path string) (bool, error) {
	file, err := os.OpenFile(filepath.Clean(path), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open lock %s: %w", path, err)
	}
	defer file.Close()
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, fmt.Errorf("probe lock %s: %w", path, err)
	}
	return false, nil
}

// awaitExit waits for process pid to exit, on a pidfd, which the kernel makes readable when the process ends, and
// reports whether it did within guardMillis. A process already gone has exited.
func awaitExit(pid, guardMillis int) (bool, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("open a pidfd for process %d: %w", pid, err)
	}
	pidfd := os.NewFile(uintptr(fd), "pidfd")
	defer pidfd.Close()
	if fd < math.MinInt32 || fd > math.MaxInt32 {
		return false, fmt.Errorf("pidfd %d of process %d does not fit a poll", fd, pid)
	}
	polled := int32(fd)
	fds := []unix.PollFd{{Fd: polled, Events: unix.POLLIN}}
	// One deadline holds across a poll an interrupt restarts, so restarts never stretch the guard.
	deadline := time.Now().Add(time.Duration(guardMillis) * time.Millisecond)
	for {
		left := int(time.Until(deadline).Milliseconds())
		if left <= 0 {
			return false, nil
		}
		n, pollErr := unix.Poll(fds, left)
		if errors.Is(pollErr, unix.EINTR) {
			continue
		}
		if pollErr != nil {
			return false, fmt.Errorf("wait for process %d: %w", pid, pollErr)
		}
		return n > 0, nil
	}
}

// killHolder kills the holder at pid with its process group, which holds the child it runs, when still reports that
// pid is still that holder. A pidfd is opened first and still is read after it, so a pid reused once the holder exited
// is never signaled: while the pidfd is open the holder cannot be reaped, and its group id, its own pid, cannot be
// reused either. The holder itself is signaled through the pidfd. A holder gone before the pidfd opens is no error.
func killHolder(pid int, still func() bool) error {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open a pidfd for holder %d: %w", pid, err)
	}
	pidfd := os.NewFile(uintptr(fd), "pidfd")
	defer pidfd.Close()
	if !still() {
		return nil
	}
	if killErr := syscall.Kill(-pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
		return fmt.Errorf("kill the process group of holder %d: %w", pid, killErr)
	}
	if sendErr := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); sendErr != nil && !errors.Is(sendErr, unix.ESRCH) {
		return fmt.Errorf("kill holder %d: %w", pid, sendErr)
	}
	return nil
}

// commandAt returns the command line of process pid in the proc file system at root, its arguments joined by spaces,
// or "" when it cannot be read.
func commandAt(root string, pid int) string {
	cmdline, err := os.ReadFile(filepath.Clean(filepath.Join(root, strconv.Itoa(pid), "cmdline")))
	if err != nil {
		return ""
	}
	return string(bytes.Join(bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0}), []byte(" ")))
}

// reportLeaks names each holder from the orrery binary at bin that the run left running (leaking) on stderr, kills it
// with its process group, which holds the child it runs, and returns 1 when it found any, so the run fails as a test
// that leaves a tmux server behind does. It returns code otherwise. A run whose proc file system cannot be read keeps
// code.
func reportLeaks(code int, bin string) int {
	candidates, err := Leaked(procRoot, bin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "holder leak check: %v\n", err)
		return code
	}
	var leaks []Leak
	for _, candidate := range candidates {
		leaked, leakErr := leaking(candidate)
		if leakErr != nil {
			fmt.Fprintf(os.Stderr, "holder leak check: %v\n", leakErr)
		}
		if leaked {
			leaks = append(leaks, candidate)
		}
	}
	if len(leaks) == 0 {
		return code
	}
	fmt.Fprintf(os.Stderr, "tests left %d orrery holder processes running (stop each session or holder a test "+
		"starts, as holder.Clear does); they are killed now:\n", len(leaks))
	for _, leak := range leaks {
		fmt.Fprintf(os.Stderr, "  pid %d: %s\n", leak.PID, leak.Command)
		// A holder leads its own session, so its group id is its pid and the group holds the child it runs.
		still := func() bool { return commandAt(procRoot, leak.PID) == leak.Command }
		if killErr := killHolder(leak.PID, still); killErr != nil {
			fmt.Fprintf(os.Stderr, "  %v\n", killErr)
		}
	}
	return 1
}

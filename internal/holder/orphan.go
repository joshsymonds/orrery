package holder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"

	holderv1 "github.com/joshsymonds/orrery/internal/gen/orrery/holder/v1"
)

// orphanPoll is how often StopOrphan checks whether the recorded child has stopped.
const orphanPoll = 10 * time.Millisecond

// zombieState is the state /proc gives a process that has ended and is not yet reaped.
const zombieState = "Z"

// ReadPids reads the pids record of the holder in dir. The error wraps fs.ErrNotExist when dir holds no record.
func ReadPids(dir string) (Pids, error) {
	path := filepath.Clean(filepath.Join(dir, PidsName))
	data, err := os.ReadFile(path)
	if err != nil {
		return Pids{}, fmt.Errorf("holder: read pids: %w", err)
	}
	var msg holderv1.Pids
	if err = proto.Unmarshal(data, &msg); err != nil {
		return Pids{}, fmt.Errorf("holder: decode pids %s: %w", path, err)
	}
	return pidsFromMessage(&msg), nil
}

// Running reports whether pid is a live process, not a zombie, whose /proc start time equals start. A pid that /proc
// holds no stat for is not running.
func Running(pid int, start string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	// A process reaped between the open and the read fails the read with ESRCH; it is gone all the same.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("holder: read stat of pid %d: %w", pid, err)
	}
	state, err := stateOf(raw)
	if err != nil {
		return false, err
	}
	got, err := startTimeOf(raw)
	if err != nil {
		return false, err
	}
	return state != zombieState && got == start, nil
}

// StopOrphan stops the child that a gone holder in dir recorded. It does nothing when dir holds an exit file, since the
// child ended, or no pids record. Otherwise, while Running confirms the recorded child, it sends SIGKILL to the child's
// process group and waits until the child stops. It fails when the record has an empty start, which cannot be checked,
// and when ctx ends before the child stops. A dir that holds the directory of an ended holder of another wire is cleared
// first, unread, as clearUnwiredEnded does.
func StopOrphan(ctx context.Context, dir string) error {
	cleared, err := clearUnwiredEnded(dir)
	if err != nil || cleared {
		return err
	}
	return stopRecordedChild(ctx, dir)
}

// stopRecordedChild is StopOrphan without its wire check. killUnattachable uses it, since the holder it kills is live
// and its directory is not an ended one.
func stopRecordedChild(ctx context.Context, dir string) error {
	pids, found, err := orphanRecord(dir)
	if err != nil || !found {
		return err
	}
	if pids.HolderStart == "" || pids.ChildStart == "" {
		return fmt.Errorf("holder: pids record %s has an empty start, so its processes cannot be checked",
			filepath.Join(dir, PidsName))
	}
	running, err := Running(pids.Child, pids.ChildStart)
	if err != nil || !running {
		return err
	}
	if err = syscall.Kill(-pids.Child, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("holder: kill orphan group %d: %w", pids.Child, err)
	}
	for {
		if err = ctx.Err(); err != nil {
			return fmt.Errorf("holder: wait for orphan child %d to stop: %w", pids.Child, err)
		}
		running, err = Running(pids.Child, pids.ChildStart)
		if err != nil || !running {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(orphanPoll):
		}
	}
}

// orphanRecord returns the pids record in dir and whether there is one to stop. found is false when dir holds an exit
// file, which means the child ended, or holds no pids record.
func orphanRecord(dir string) (pids Pids, found bool, err error) {
	_, statErr := os.Lstat(filepath.Join(dir, ExitName))
	switch {
	case statErr == nil:
		return Pids{}, false, nil
	case !errors.Is(statErr, fs.ErrNotExist):
		return Pids{}, false, fmt.Errorf("holder: inspect exit file: %w", statErr)
	}
	pids, err = ReadPids(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return Pids{}, false, nil
	}
	if err != nil {
		return Pids{}, false, err
	}
	return pids, true, nil
}

// stateOf returns the state letter of a /proc/PID/stat line: field 3, the first field after the command name.
func stateOf(stat []byte) (string, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return "", fmt.Errorf("holder: stat has no command name: %q", stat)
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) == 0 {
		return "", fmt.Errorf("holder: stat has no state after its command name: %q", stat)
	}
	return fields[0], nil
}

// flockLocksPath is the file where the kernel lists the file locks of every process, each with the pid of the process
// that took it.
const flockLocksPath = "/proc/locks"

// parentFieldIndex is the index of field 4, the parent's pid, among the fields after the command name. Field 3, the state,
// is index 0.
const parentFieldIndex = 4 - 3

// procRef names a process by its pid and the start time /proc gives it, which Running checks.
type procRef struct {
	pid   int
	start string
}

// awaitLockHolder returns the pid of the process that holds the session lock at lockPath, as find names it, or 0 once the
// lock is free. find is lockHolder outside tests. lockHolder reads /proc/locks, which the kernel hands out a piece per
// read, walking its list of locks again for each piece, so a lock taken or freed between two pieces can move the holder's
// line out of the read: a held lock whose holder one read did not name is read again each clearLockRetry on clock while it
// stays held. A lock that only this process holds is never named, and is waited on until it is free. When ctx ends first,
// it returns an error that wraps ErrLocked.
func awaitLockHolder(
	ctx context.Context, lockPath string, clock Clock, find func(string) (int, error),
) (int, error) {
	for {
		holder, err := find(lockPath)
		if err != nil || holder != 0 {
			return holder, err
		}
		held, err := lockHeld(lockPath)
		if err != nil || !held {
			return 0, err
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("holder: name the holder of %s: %w", lockPath, errors.Join(ErrLocked, ctx.Err()))
		case <-clock.After(clearLockRetry):
		}
	}
}

// lockHolder returns the pid of the process that holds the session lock file at lockPath under an flock, or 0 when no
// other process does. A process that only has the lock file open, such as a controller probing the lock, holds no flock and
// is not the holder. A process /proc/locks names is the holder only when one of its open files is the lock file, as
// os.SameFile compares the two, and this process is never the holder.
func lockHolder(lockPath string) (int, error) {
	info, err := os.Stat(lockPath)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("holder: inspect lock %s: %w", lockPath, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("holder: lock %s has no inode", lockPath)
	}
	pids, err := flockPids(st.Ino)
	if err != nil {
		return 0, err
	}
	for _, pid := range pids {
		if pid == os.Getpid() {
			continue
		}
		holds, holdErr := holdsFile(pid, info)
		if holdErr != nil {
			return 0, holdErr
		}
		if holds {
			return pid, nil
		}
	}
	return 0, nil
}

// flockPids returns the pids that hold an flock on the file whose inode is ino, from /proc/locks. A line of /proc/locks is
// `id: FLOCK ADVISORY WRITE pid major:minor:inode start end`, and a process waiting for a lock has its line begin with
// "->", so it is not listed. The device is not matched: a file on a stacked filesystem can name another device in
// /proc/locks than its stat reports, and holdsFile confirms the file the inode names.
func flockPids(ino uint64) ([]int, error) {
	data, err := os.ReadFile(flockLocksPath)
	if err != nil {
		return nil, fmt.Errorf("holder: read %s: %w", flockLocksPath, err)
	}
	want := strconv.FormatUint(ino, 10)
	var pids []int
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[1] != "FLOCK" {
			continue
		}
		device := strings.Split(fields[5], ":")
		if len(device) != 3 || device[2] != want {
			continue
		}
		pid, convErr := strconv.Atoi(fields[4])
		if convErr != nil {
			return nil, fmt.Errorf("holder: pid %q in %s: %w", fields[4], flockLocksPath, convErr)
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// holdsFile reports whether process pid has an open file that is the file info was taken of. A process that has ended, or
// whose descriptors this process may not read, is not known to hold it, so it is not named.
func holdsFile(pid int, info fs.FileInfo) (bool, error) {
	fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(fdDir)
	if unreadable(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("holder: read the open files of pid %d: %w", pid, err)
	}
	for _, entry := range entries {
		open, statErr := os.Stat(filepath.Join(fdDir, entry.Name()))
		if unreadable(statErr) {
			continue
		}
		if statErr != nil {
			return false, fmt.Errorf("holder: inspect an open file of pid %d: %w", pid, statErr)
		}
		if os.SameFile(open, info) {
			return true, nil
		}
	}
	return false, nil
}

// unreadable reports whether err says a process's /proc entry is gone or may not be read: the process ended, or belongs to
// another user.
func unreadable(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) || errors.Is(err, fs.ErrPermission)
}

// childrenOf returns the processes whose parent is parent, each with its start time, from every /proc/PID/stat. A process
// that ends while /proc is read is in no list.
func childrenOf(parent int) ([]procRef, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("holder: read /proc: %w", err)
	}
	var children []procRef
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if unreadable(readErr) {
			continue
		}
		if readErr != nil {
			return nil, fmt.Errorf("holder: read stat of pid %d: %w", pid, readErr)
		}
		ppid, parentErr := parentOf(raw)
		if parentErr != nil {
			return nil, parentErr
		}
		if ppid != parent {
			continue
		}
		start, startErr := startTimeOf(raw)
		if startErr != nil {
			return nil, startErr
		}
		children = append(children, procRef{pid: pid, start: start})
	}
	return children, nil
}

// parentOf returns field 4, the parent's pid, of a /proc/PID/stat line.
func parentOf(stat []byte) (int, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, fmt.Errorf("holder: stat has no command name: %q", stat)
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) <= parentFieldIndex {
		return 0, fmt.Errorf("holder: stat has %d fields after its command name, want more than %d: %q",
			len(fields), parentFieldIndex, stat)
	}
	ppid, err := strconv.Atoi(fields[parentFieldIndex])
	if err != nil {
		return 0, fmt.Errorf("holder: stat parent %q: %w", fields[parentFieldIndex], err)
	}
	return ppid, nil
}

// awaitProcsStopped waits until none of procs runs, polling every orphanPoll. When ctx ends first, it returns an error that
// wraps ctx's.
func awaitProcsStopped(ctx context.Context, procs []procRef) error {
	for _, proc := range procs {
		for {
			running, err := Running(proc.pid, proc.start)
			if err != nil {
				return err
			}
			if !running {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("holder: wait for process %d to stop: %w", proc.pid, ctx.Err())
			case <-time.After(orphanPoll):
			}
		}
	}
	return nil
}

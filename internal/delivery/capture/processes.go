package capture

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// stopRounds bounds the scans of one stop. Each round kills all it finds, so more than a few means that the
	// processes start others faster than they can be killed.
	stopRounds = 100
	// deathGuard is how long a killed process may take to end. The kernel ends it at once unless it is stuck in the
	// kernel itself.
	deathGuard = 5 * time.Second
)

// processTree identifies the processes of one run: those in the session root leads, those holding mark in their
// environment or the execution file, and their children.
type processTree struct {
	root    int
	mark    string
	file    string
	worker  string
	witness string
}

// process is one entry of the process table.
type process struct {
	pid, parent, session int
	// started tells this process from a later one given the same pid.
	started string
	dead    bool
	witness bool
}

// stop kills the processes of t and returns once none is running. A process can start another between a scan and its
// own death, so stop scans until it finds none.
func (t processTree) stop() error {
	for range stopRounds {
		found, err := t.running()
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return nil
		}
		var failed []error
		for _, p := range found {
			if err = p.kill(); err != nil {
				failed = append(failed, err)
			}
		}
		if len(failed) > 0 {
			return errors.Join(failed...)
		}
	}
	return errors.New("capture: the command's processes start others faster than they can be stopped")
}

// running returns the processes of t that have not ended.
func (t processTree) running() ([]process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("capture: list processes: %w", err)
	}
	children := map[int][]process{}
	var found, witnesses, others []process
	for _, entry := range entries {
		pid, parseErr := strconv.Atoi(entry.Name())
		if parseErr != nil {
			continue
		}
		p, ok := readProcess(pid)
		if !ok || p.dead {
			continue
		}
		marked, witness := t.marked(p)
		if witness {
			p.witness = true
			witnesses = append(witnesses, p)
			continue
		}
		children[p.parent] = append(children[p.parent], p)
		if p.session == t.root || marked {
			found = append(found, p)
		} else if t.witness != "" {
			others = append(others, p)
		}
	}
	found = append(found, sessionMembers(witnesses, others)...)
	if len(found) == 0 {
		return witnesses, nil
	}
	// found grows while it is walked, so grandchildren are reached through the children added here.
	for i := 0; i < len(found); i++ {
		for _, child := range children[found[i].pid] {
			if !slices.Contains(found, child) {
				found = append(found, child)
			}
		}
	}
	return found, nil
}

// A live witness pins its session ID even after the leader dies.
// Validate after collecting candidates so reuse during the scan
// cannot authorize a later session. Keep it through the last scan
// that finds work, including across interrupted cleanup attempts.
func sessionMembers(witnesses, others []process) []process {
	var members []process
	for _, w := range witnesses {
		now, ok := readProcess(w.pid)
		if !ok || now.dead || now.started != w.started || now.session != w.session {
			continue
		}
		for _, p := range others {
			if p.session == w.session {
				members = append(members, p)
			}
		}
	}
	return members
}

// marked reports whether pid holds the mark. A process that has ended, or that belongs to another user, does not.
func (t processTree) marked(p process) (marked, witness bool) {
	pid := p.pid
	if t.file != "" {
		name, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/3", pid))
		if err == nil && name == t.file {
			return true, false
		}
		if strings.HasPrefix(name, t.witness) && name == t.witness+strconv.Itoa(p.session)+" (deleted)" {
			return false, true
		}
	}
	environ, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	// One stop looks at every process, and nearly all lack the mark, so they are not split into entries.
	if err != nil || !bytes.Contains(environ, []byte(markName+"=")) {
		return false, false
	}
	return slices.ContainsFunc(bytes.Split(environ, []byte{0}), func(entry []byte) bool {
		return string(entry) == t.mark || (t.worker != "" && string(entry) == t.worker)
	}), false
}

// readProcess reads pid from the process table. It reports false when the process is gone.
func readProcess(pid int) (process, bool) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return process{}, false
	}
	// The command name, in parentheses, may itself hold spaces and parentheses. The fields are counted after it.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	const state, parent, session, started = 0, 1, 3, 19
	if len(fields) <= started {
		return process{}, false
	}
	p := process{pid: pid, started: fields[started], dead: fields[state] == "Z" || fields[state] == "X"}
	var parentErr, sessionErr error
	p.parent, parentErr = strconv.Atoi(fields[parent])
	p.session, sessionErr = strconv.Atoi(fields[session])
	return p, parentErr == nil && sessionErr == nil
}

// kill kills p and returns once it has ended. The pidfd holds the process it was opened for, so a pid the kernel has
// since given to another process is recognized by its start time and left alone.
func (p process) kill() (err error) {
	fd, err := unix.PidfdOpen(p.pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("capture: open process %d: %w", p.pid, err)
	}
	defer func() { err = errors.Join(err, unix.Close(fd)) }()
	if now, ok := readProcess(p.pid); !ok || now.started != p.started {
		return nil
	}
	if err = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("capture: kill process %d: %w", p.pid, err)
	}
	err = awaitDeath(fd, p.pid)
	if err != nil {
		return err
	}
	if p.witness && p.parent == os.Getpid() {
		// The worker owns the witness on the normal path.
		if err = unix.Waitid(unix.P_PIDFD, fd, nil, unix.WEXITED, nil); err != nil && !errors.Is(err, unix.ECHILD) {
			return fmt.Errorf("capture: wait for witness: %w", err)
		}
	}
	return nil
}

// awaitDeath returns once the process of the pidfd fd has ended.
func awaitDeath(fd, pid int) error {
	// A pidfd reads as ready once its process has ended.
	ended := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} //nolint:gosec // a descriptor is a small int
	for {
		n, err := unix.Poll(ended, int(deathGuard.Milliseconds()))
		switch {
		case errors.Is(err, unix.EINTR):
		case err != nil:
			return fmt.Errorf("capture: wait for process %d to end: %w", pid, err)
		case n == 0:
			return fmt.Errorf("capture: process %d is still running after it was killed", pid)
		default:
			return nil
		}
	}
}

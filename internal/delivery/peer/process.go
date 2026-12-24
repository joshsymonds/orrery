package peer

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	// The indexes of a /proc/PID/stat line's fields after the command name: fields 3, 5, 6, 7 and 22 of the whole line.
	stateField    = 0
	groupField    = 2
	sessionField  = 3
	terminalField = 4
	startField    = 19

	zombie = "Z"

	// holder.Launch names the scope of a held session orrery-hold-SESSION-NONCE.scope.
	scopePrefix = "orrery-hold-"
	scopeSuffix = ".scope"
)

// process is a running process as /proc describes it. ticks is start as a number. session is the kernel's, the pid of
// the process that led it, and tty is 0 without a controlling terminal. cgroup is the whole of its cgroup file.
type process struct {
	pid, parent, group int
	session, tty       int
	start, cgroup      string
	ticks              uint64
}

// inspect reads process pid. It fails with errEnded for one that is gone, or has ended and is not reaped.
func inspect(pid int) (process, error) {
	// The start is read last, so a check of it covers the group too.
	cgroup, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return process{}, errEnded
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return process{}, errEnded
	}
	parent, err := holder.ParentOf(raw)
	if err != nil {
		return process{}, errEnded
	}
	// The command name can hold spaces and parentheses, so the fields are counted after the last one.
	line := string(raw)
	fields := strings.Fields(line[strings.LastIndexByte(line, ')')+1:])
	if len(fields) <= startField || fields[stateField] == zombie {
		return process{}, errEnded
	}
	p := process{pid: pid, parent: parent, start: fields[startField], cgroup: string(cgroup)}
	for field, into := range map[int]*int{groupField: &p.group, sessionField: &p.session, terminalField: &p.tty} {
		if *into, err = strconv.Atoi(fields[field]); err != nil {
			return process{}, errEnded
		}
	}
	if p.ticks, err = strconv.ParseUint(p.start, 10, 64); err != nil {
		return process{}, errEnded
	}
	return p, nil
}

// lineage returns the caller, its parent, and so on up to the first process. No process is older than its parent, so a
// younger parent is another process that took the pid of one that ended meanwhile.
func lineage(from caller) ([]process, error) {
	p, err := inspect(from.pid)
	if err != nil {
		return nil, err
	}
	if p.start != from.start {
		return nil, errEnded
	}
	line := []process{p}
	for p.parent != 0 {
		next, nextErr := inspect(p.parent)
		if nextErr != nil {
			return nil, nextErr
		}
		if next.ticks > p.ticks {
			return nil, errEnded
		}
		p = next
		line = append(line, p)
	}
	return line, nil
}

func descends(line []process, pid int, start string) bool {
	for _, p := range line {
		if p.pid == pid && p.start == start {
			return true
		}
	}
	return false
}

// detached reports whether line can be that of a process root[0] started, directly or not, whose parent has ended. The
// kernel gives such an orphan to an ancestor of root[0], so only the process where the two lines meet can have adopted
// one, and only the process below it in line can be one. That process is cleared when it is older than root[0], or in
// another control group: a process starts in its parent's. Otherwise it needs a sign that the process above started it.
func detached(line, root []process) bool {
	meet := slices.IndexFunc(line, func(p process) bool { return descends(root, p.pid, p.start) })
	if meet < 1 {
		return false
	}
	below, above := line[meet-1], line[meet]
	switch {
	case below.cgroup != root[0].cgroup || below.ticks < root[0].ticks:
		return false
	case above.pid == 1 || above.cgroup != below.cgroup:
		// The first process and the user's service manager adopt every orphan.
		return true
	case below.session == below.pid:
		// A terminal's shell leads a session, and so does a daemon, which has no terminal.
		return below.tty == 0
	default:
		return below.session != above.session
	}
}

// marked reports whether a process of line inherited the marker of an orrery session. A marker that own, the
// controller's line, has as well is of a session the controller itself runs in, and tells nothing. An environment that
// cannot be read, as a login's cannot, is no evidence.
func marked(line, own []process) (bool, error) {
	outer := map[string]bool{"": true}
	for _, p := range own {
		outer[marker(p.pid)] = true
	}
	for _, p := range line {
		if outer[marker(p.pid)] {
			continue
		}
		// The marker is the process's only if the pid still is.
		now, err := inspect(p.pid)
		if err != nil {
			return false, err
		}
		if now.start != p.start {
			return false, errEnded
		}
		return true, nil
	}
	return false, nil
}

// marker returns the orrery session in the environment process pid started with, or "".
func marker(pid int) string {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		if session, ok := strings.CutPrefix(entry, protocol.EnvSession+"="); ok {
			return session
		}
	}
	return ""
}

// foreignScope returns the holder scope that p runs in, or "" when it runs in none or in this controller's. A daemon
// that has left its session's line and group is still in its scope. A controller under test can itself run in a session,
// whose scope says nothing about its callers.
func foreignScope(p process) (string, error) {
	scope := holderScope(p.cgroup)
	if scope == "" {
		return "", nil
	}
	own, err := inspect(os.Getpid())
	if err != nil || scope == holderScope(own.cgroup) {
		return "", err
	}
	return scope, nil
}

// holderScope returns the innermost holder scope in the cgroup v2 path of a /proc/PID/cgroup file, or "".
func holderScope(cgroup string) string {
	var scope string
	for line := range strings.Lines(cgroup) {
		group, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "0::")
		if !ok {
			continue
		}
		for unit := range strings.SplitSeq(group, "/") {
			if strings.HasPrefix(unit, scopePrefix) && strings.HasSuffix(unit, scopeSuffix) {
				scope = unit
			}
		}
	}
	return scope
}

// sessionOf returns the session of a holder scope. The nonce after the last dash holds none.
func sessionOf(scope string) string {
	name := strings.TrimSuffix(strings.TrimPrefix(scope, scopePrefix), scopeSuffix)
	return name[:max(strings.LastIndexByte(name, '-'), 0)]
}

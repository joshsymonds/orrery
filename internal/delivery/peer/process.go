package peer

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/holder"
)

const (
	// The indexes of a /proc/PID/stat line's fields after the command name: fields 3, 5 and 22 of the whole line.
	stateField = 0
	groupField = 2
	startField = 19

	zombie = "Z"

	// holder.Launch names the scope of a held session orrery-hold-SESSION-NONCE.scope.
	scopePrefix = "orrery-hold-"
	scopeSuffix = ".scope"
)

// process is a running process as /proc describes it. ticks is start as a number.
type process struct {
	pid, parent, group int
	start              string
	ticks              uint64
}

// inspect reads process pid. It fails with errEnded for one that is gone, or has ended and is not reaped.
func inspect(pid int) (process, error) {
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
	group, err := strconv.Atoi(fields[groupField])
	if err != nil {
		return process{}, errEnded
	}
	ticks, err := strconv.ParseUint(fields[startField], 10, 64)
	if err != nil {
		return process{}, errEnded
	}
	return process{pid: pid, parent: parent, group: group, start: fields[startField], ticks: ticks}, nil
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

// foreignScope returns the holder scope that process pid runs in, or "" when it runs in none or in this controller's. A
// daemon that has left its session's line and group is still in its scope. A controller under test can itself run in a
// session, whose scope says nothing about its callers.
func foreignScope(pid int) (string, error) {
	scope, err := scopeOf(pid)
	if err != nil || scope == "" {
		return "", err
	}
	own, err := scopeOf(os.Getpid())
	if err != nil || scope == own {
		return "", err
	}
	return scope, nil
}

func scopeOf(pid int) (string, error) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return "", errEnded
	}
	return holderScope(string(raw)), nil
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

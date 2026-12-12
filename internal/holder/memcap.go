package holder

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// procSelfCgroup is the file that names the cgroup the holder runs in.
const procSelfCgroup = "/proc/self/cgroup"

// cgroupRoot is where the cgroup v2 hierarchy is mounted.
const cgroupRoot = "/sys/fs/cgroup"

// memoryCap reads the memory accounting of the scope a holder runs in: the oom_kill count of its memory.events, which
// counts each process the kernel killed in the scope, and its memory.max, the cap. Both are read under root, the cgroup v2
// mount, for the cgroup that the file at self names. parent is the cgroup file of the holder's parent process, which
// tells a holder whose scope is its parent's apart from one with a scope of its own; it is empty when no parent is
// named.
type memoryCap struct {
	self   string
	parent string
	root   string
}

// systemMemoryCap returns the memoryCap of the running holder.
func systemMemoryCap() memoryCap {
	return memoryCap{
		self:   procSelfCgroup,
		parent: fmt.Sprintf("/proc/%d/cgroup", os.Getppid()),
		root:   cgroupRoot,
	}
}

// dir returns the directory of the holder's cgroup, and false when the holder runs in no holder scope: the file at
// self names no cgroup v2 group, the group's name is not orrery-hold-*.scope, as Launch names a scope, or the holder's
// parent process runs in that group too. A holder started plainly runs in its parent's group, whose events are not its
// own, so it reads none. A holder launched in a fake scope inherits its parent's group the same way, and when the
// parent is itself in a holder scope, that group is the parent's, not the holder's.
func (m memoryCap) dir() (string, bool) {
	data, err := os.ReadFile(m.self)
	if err != nil {
		return "", false
	}
	for line := range strings.Lines(string(data)) {
		group, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), "0::")
		if !ok {
			continue
		}
		name := path.Base(group)
		if !strings.HasPrefix(name, scopeUnitPrefix) || !strings.HasSuffix(name, ".scope") {
			return "", false
		}
		if m.parentIn(group) {
			return "", false
		}
		return filepath.Join(m.root, filepath.FromSlash(group)), true
	}
	return "", false
}

// parentIn reports whether the holder's parent process runs in the cgroup group. A scope a launch makes holds the
// holder and its child, and the process that started it runs outside it, so a parent in group means the group is not
// the holder's own. An unreadable parent file, or none named, means the parent is in no group the holder can see.
func (m memoryCap) parentIn(group string) bool {
	if m.parent == "" {
		return false
	}
	data, err := os.ReadFile(m.parent)
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(data)) {
		if strings.TrimRight(line, "\n") == "0::"+group {
			return true
		}
	}
	return false
}

// kills returns the oom_kill count of the holder's scope, and false when the holder runs in no holder scope or the
// count cannot be read.
func (m memoryCap) kills() (int, bool) {
	dir, ok := m.dir()
	if !ok {
		return 0, false
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "memory.events")))
	if err != nil {
		return 0, false
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		value, found := strings.CutPrefix(scanner.Text(), "oom_kill ")
		if !found {
			continue
		}
		count, convErr := strconv.Atoi(strings.TrimSpace(value))
		return count, convErr == nil
	}
	return 0, false
}

// limit returns the holder scope's memory.max as the file gives it, a count of bytes or "max", and "unknown" when it
// cannot be read.
func (m memoryCap) limit() string {
	dir, ok := m.dir()
	if !ok {
		return "unknown"
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "memory.max")))
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(data))
}

// cost reads what the holder's scope has cost: the usage_usec of its cpu.stat, the CPU time it used, and its memory.peak,
// the most memory it reached. Both are read from the scope's directory. It also reads the full total of its cpu.pressure,
// the time the scope counts as full, into HeldUsec; a cpu.pressure file that is missing or malformed leaves HeldUsec nil
// and does not stop the rest. It returns why the cost cannot be read, and a zero GateCost: the holder runs in no holder
// scope, or cpu.stat or memory.peak is missing or malformed. Otherwise the reason is empty.
func (m memoryCap) cost() (GateCost, string) {
	dir, ok := m.dir()
	if !ok {
		return GateCost{}, "no holder scope"
	}
	cpu, ok := readCPUUsec(filepath.Join(dir, "cpu.stat"))
	if !ok {
		return GateCost{}, "cpu.stat missing or malformed"
	}
	peak, ok := readCount(filepath.Join(dir, "memory.peak"))
	if !ok {
		return GateCost{}, "memory.peak missing or malformed"
	}
	cost := GateCost{CPUUsec: cpu, PeakBytes: peak}
	if held, read := readHeldUsec(filepath.Join(dir, "cpu.pressure")); read {
		cost.HeldUsec = &held
	}
	return cost, ""
}

// readHeldUsec returns the total of the full line of the cpu.pressure file at path, in microseconds, and false when the
// file cannot be read or has no full line holding a total count. The some line is not read.
func readHeldUsec(path string) (int64, bool) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		rest, found := strings.CutPrefix(line, "full ")
		if !found {
			continue
		}
		for field := range strings.FieldsSeq(rest) {
			if value, ok := strings.CutPrefix(field, "total="); ok {
				return parseCount(value)
			}
		}
		return 0, false
	}
	return 0, false
}

// readCPUUsec returns the usage_usec line of the cpu.stat file at path, and false when the file cannot be read or has no
// such line holding a count.
func readCPUUsec(path string) (int64, bool) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		value, found := strings.CutPrefix(line, "usage_usec ")
		if found {
			return parseCount(value)
		}
	}
	return 0, false
}

// readCount returns the count the file at path holds, and false when the file cannot be read or holds no count.
func readCount(path string) (int64, bool) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, false
	}
	return parseCount(string(data))
}

// parseCount returns the non-negative decimal count in s, and false when s holds no such count.
func parseCount(s string) (int64, bool) {
	count, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return count, err == nil && count >= 0
}

// memoryCapLine is the line the holder adds to the exit record's stderr when the scope's memory cap killed kills
// processes while the child ran. limit is the scope's memory.max.
func memoryCapLine(kills int, limit string) string {
	noun := "processes"
	if kills == 1 {
		noun = "process"
	}
	return fmt.Sprintf("orrery holder: the scope's memory cap (memory.max %s) killed %d %s", limit, kills, noun)
}

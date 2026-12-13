package holder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The keys of /proc/<pid>/io a sample reads: the bytes a process has read and written through any read or write call,
// disk and sockets alike.
const (
	ioRcharKey = "rchar"
	ioWcharKey = "wchar"
)

// ioProc is one process a sample kept, as the running byte total takes it: its pid and parent, and the bytes its io
// file gave. A process whose io file could not be read has no bytes and is unreadable.
type ioProc struct {
	start      int64
	pid, ppid  int
	bytes      int64
	unreadable bool
}

// readIOProc reads the io file of process pid under procfs, whose parent is ppid, and returns the process as the
// running byte total takes it. A file that cannot be read, or that does not give both counts, leaves the process with
// no bytes and counts it unreadable.
func readIOProc(procfs string, pid, ppid int) ioProc {
	moved, err := readPidIO(procfs, pid)
	if err != nil {
		return ioProc{pid: pid, ppid: ppid, unreadable: true}
	}
	return ioProc{pid: pid, ppid: ppid, bytes: moved}
}

// readPidIO reads the io file of process pid under procfs, and returns the bytes the process has read and written so
// far.
func readPidIO(procfs string, pid int) (int64, error) {
	path := filepath.Join(procfs, strconv.Itoa(pid), "io")
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, fmt.Errorf("holder: read process io %s: %w", path, err)
	}
	moved, err := parsePidIO(string(data))
	if err != nil {
		return 0, fmt.Errorf("holder: process io %s: %w", path, err)
	}
	return moved, nil
}

// parsePidIO parses the text of a /proc/<pid>/io file and returns the bytes it gives: rchar plus wchar. Both lines
// must be there.
func parsePidIO(data string) (int64, error) {
	var rchar, wchar int64
	var hasRchar, hasWchar bool
	for _, line := range strings.Split(data, "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found || (key != ioRcharKey && key != ioWcharKey) {
			continue
		}
		count, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", key, err)
		}
		if key == ioRcharKey {
			rchar, hasRchar = count, true
		} else {
			wchar, hasWchar = count, true
		}
	}
	if !hasRchar || !hasWchar {
		return 0, errors.New("no rchar and wchar lines")
	}
	return rchar + wchar, nil
}

// ioSeen is what the previous sample saw of one process it kept: the process's parent and the bytes it had then.
type ioSeen struct {
	start int64
	ppid  int
	bytes int64
}

// ioTally keeps a scope's running total of the bytes its processes have moved since the command started, and counts
// each byte once. The kernel adds a reaped child's bytes to its parent's count, so a process that departs has its last
// bytes kept in the total only where no process in the sample has taken them up: when its parent is still in the
// sample, they are taken to be folded into the parent's count; when the parent is outside the scope or gone, they are
// kept. Its zero value is ready for the first sample. Its owner takes one sample at a time.
type ioTally struct {
	// seen is what the previous sample saw of each process it kept.
	seen map[int]ioSeen
	// kept is the bytes of departed processes that no process in a sample has taken up.
	kept int64
}

// observe takes a sample of procs, the processes it kept, and returns the running byte total with the number of procs
// whose io file could not be read. A process the previous sample kept and this one does not has departed.
func (t *ioTally) observe(procs []ioProc) (int64, int) {
	here := make(map[int]int64, len(procs))
	for _, p := range procs {
		here[p.pid] = p.start
	}
	for pid, prev := range t.seen {
		if start, found := here[pid]; found && start == prev.start {
			continue
		}
		if start, found := here[prev.ppid]; !found || start != t.seen[prev.ppid].start {
			t.kept += prev.bytes
		}
	}
	total := t.kept
	unreadable := 0
	seen := make(map[int]ioSeen, len(procs))
	for _, p := range procs {
		total += p.bytes
		if p.unreadable {
			unreadable++
		}
		seen[p.pid] = ioSeen{start: p.start, ppid: p.ppid, bytes: p.bytes}
	}
	t.seen = seen
	return total, unreadable
}

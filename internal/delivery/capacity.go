package delivery

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// hostSample is what a host has used since it booted. The controller compares two samples, so that use between them
// counts even if nothing was running at either moment.
type hostSample struct {
	Platform string `json:"platform"`
	Root     string `json:"root"`
	Boot     string `json:"boot"`
	// Busy is the processor time of the whole host, and Memory what is not available now.
	Busy   time.Duration `json:"busy"`
	Memory int64         `json:"memory"`
	// Placed is the use of each live worker and its descendants, by the fence of its attempt.
	Placed map[int64]placedUse `json:"placed"`
	// Rate is the unmanaged processor use, in thousandths of a CPU, over a moment just now.
	Rate int64 `json:"rate"`
	// Heaviest names the unmanaged program that has used the most processor time over that moment.
	Heaviest string `json:"heaviest"`
}

type placedUse struct {
	CPU    time.Duration `json:"cpu"`
	Memory int64         `json:"memory"`
}

const (
	// ticksPerSecond is USER_HZ, which Linux fixes at 100 for every architecture Go supports.
	ticksPerSecond = 100
	glance         = 200 * time.Millisecond
)

func measure(fsys fs.FS, root string) (hostSample, error) {
	first, err := sampleHost(fsys, root)
	if err != nil {
		return hostSample{}, err
	}
	begin := time.Now()
	<-time.After(glance)
	second, err := sampleHost(fsys, root)
	if err != nil {
		return hostSample{}, err
	}
	passed := time.Since(begin)
	out := second.hostSample
	placed := time.Duration(0)
	for fence, use := range second.Placed {
		if before, ok := first.Placed[fence]; ok {
			placed += use.CPU - before.CPU
		}
	}
	out.Rate = perMille(second.Busy-first.Busy-placed, passed)
	most := time.Duration(0)
	for name, use := range second.others {
		if grew := use - first.others[name]; grew > most {
			most, out.Heaviest = grew, name
		}
	}
	return out, nil
}

func perMille(use, over time.Duration) int64 {
	if over <= 0 || use <= 0 {
		return 0
	}
	return int64(use) * milliPerCPU / int64(over)
}

type fullSample struct {
	hostSample

	others map[string]time.Duration
}

type hostProcess struct {
	pid, parent int
	name        string
	cpu         time.Duration
	memory      int64
	// fence names the attempt whose worker this process is, or descends from. Zero is none.
	fence int64
}

func sampleHost(fsys fs.FS, root string) (fullSample, error) {
	out := fullSample{others: map[string]time.Duration{}}
	out.Placed = map[int64]placedUse{}
	var err error
	if out.Busy, err = busyTime(fsys); err != nil {
		return out, err
	}
	if out.Memory, err = usedMemory(fsys); err != nil {
		return out, err
	}
	for _, p := range hostProcesses(fsys, root) {
		if p.fence == 0 {
			out.others[p.name] += p.cpu
			continue
		}
		use := out.Placed[p.fence]
		use.CPU += p.cpu
		use.Memory += p.memory
		out.Placed[p.fence] = use
	}
	return out, nil
}

func ticks(n int64) time.Duration { return time.Duration(n) * time.Second / ticksPerSecond }

// busyTime sums the time every CPU spent on work, which leaves out idling and waiting for a disk.
func busyTime(fsys fs.FS) (time.Duration, error) {
	data, err := fs.ReadFile(fsys, "proc/stat")
	if err != nil {
		return 0, fmt.Errorf("read processor use: %w", err)
	}
	line, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(line)
	const idle, wait, guest = 4, 5, 9
	if len(fields) <= wait || fields[0] != "cpu" {
		return 0, errors.New("proc/stat has no processor line")
	}
	var total int64
	for i, field := range fields[1:] {
		// Guest time is already in the user time.
		if at := i + 1; at == idle || at == wait || at >= guest {
			continue
		}
		n, parseErr := strconv.ParseInt(field, 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("read processor use: %w", parseErr)
		}
		total += n
	}
	return ticks(total), nil
}

func usedMemory(fsys fs.FS) (int64, error) {
	data, err := fs.ReadFile(fsys, "proc/meminfo")
	if err != nil {
		return 0, fmt.Errorf("read memory use: %w", err)
	}
	values := map[string]int64{}
	for line := range strings.Lines(string(data)) {
		name, rest, ok := strings.Cut(line, ":")
		fields := strings.Fields(rest)
		if !ok || len(fields) == 0 {
			continue
		}
		if n, parseErr := strconv.ParseInt(fields[0], 10, 64); parseErr == nil {
			values[name] = n * kibibyte
		}
	}
	if values["MemTotal"] == 0 || values["MemAvailable"] > values["MemTotal"] {
		return 0, errors.New("proc/meminfo does not say how much memory is available")
	}
	return values["MemTotal"] - values["MemAvailable"], nil
}

const kibibyte = 1024

// hostProcesses lists what runs, each with the attempt it belongs to. A worker adopts its orphaned descendants, so the
// parents lead to it. A process that ends while it is read is left out.
func hostProcesses(fsys fs.FS, root string) []hostProcess {
	entries, err := fs.ReadDir(fsys, "proc")
	if err != nil {
		return nil
	}
	all := map[int]*hostProcess{}
	for _, entry := range entries {
		pid, parseErr := strconv.Atoi(entry.Name())
		if parseErr != nil {
			continue
		}
		if p := readHostProcess(fsys, pid, root); p != nil {
			all[pid] = p
		}
	}
	out := make([]hostProcess, 0, len(all))
	for _, p := range all {
		one := *p
		for at, steps := p, 0; at != nil && steps < len(all); at, steps = all[at.parent], steps+1 {
			if at.fence != 0 {
				one.fence = at.fence
				one.memory = proportional(fsys, p.pid, p.memory)
				break
			}
		}
		out = append(out, one)
	}
	return out
}

// proportional is a process's part of the memory it uses. What several processes share is divided among them, so that a
// run of many processes is charged for it once. It needs a kernel that reports this, and falls back to resident.
func proportional(fsys fs.FS, pid int, resident int64) int64 {
	data, err := fs.ReadFile(fsys, fmt.Sprintf("proc/%d/smaps_rollup", pid))
	if err != nil {
		return resident
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		const parts = 3
		if len(fields) != parts || fields[0] != "Pss:" {
			continue
		}
		if n, parseErr := strconv.ParseInt(fields[1], 10, 64); parseErr == nil {
			return n * kibibyte
		}
	}
	return resident
}

func readHostProcess(fsys fs.FS, pid int, root string) *hostProcess {
	dir := fmt.Sprintf("proc/%d/", pid)
	data, err := fs.ReadFile(fsys, dir+"stat")
	if err != nil {
		return nil
	}
	text := string(data)
	open, shut := strings.IndexByte(text, '('), strings.LastIndexByte(text, ')')
	if open < 0 || shut < open {
		return nil
	}
	// The fields after the name begin with the state. The last four times are the process's own and those of the
	// children it waited for, so time a child used is not lost when the child ends.
	fields := strings.Fields(text[shut+1:])
	const parent, user, waited, resident = 1, 11, 14, 21
	if len(fields) <= resident {
		return nil
	}
	p := &hostProcess{pid: pid, name: text[open+1 : shut]}
	if p.parent, err = strconv.Atoi(fields[parent]); err != nil {
		return nil
	}
	for _, field := range fields[user : waited+1] {
		n, parseErr := strconv.ParseInt(field, 10, 64)
		if parseErr != nil {
			return nil
		}
		p.cpu += ticks(n)
	}
	if pages, parseErr := strconv.ParseInt(fields[resident], 10, 64); parseErr == nil {
		p.memory = pages * int64(os.Getpagesize())
	}
	command, err := fs.ReadFile(fsys, dir+"cmdline")
	if err == nil && strings.HasSuffix(string(command), "\x00"+WorkerFlag+"\x00") {
		// Another enrollment on this machine is unmanaged use to this one.
		var h job
		if at, linkErr := fs.ReadLink(fsys, dir+"cwd"); linkErr == nil && strings.HasPrefix(at, root+"/") &&
			readPrivate(filepath.Join(at, "request"), &h) == nil {
			p.fence = h.Attempt.GetPlacement().GetFence()
		}
	}
	return p
}

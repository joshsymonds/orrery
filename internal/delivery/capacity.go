package delivery

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

// hostSample is what a host has used since it booted. The controller compares two samples, so that use between them
// counts even if nothing was running at either moment.
type hostSample struct {
	Platform string `json:"platform"`
	Root     string `json:"root"`
	Boot     string `json:"boot"`
	// Busy is the processor time of the whole host, and Memory what is not available now.
	StorageCPU time.Duration `json:"storageCpu,omitempty"`
	Busy       time.Duration `json:"busy"`
	Memory     int64         `json:"memory"`
	// Storage is measured in bytes. Only CPU counters are needed for comparisons across samples.
	AvailableStorage int64            `json:"-"`
	WorkStorage      map[string]int64 `json:"-"`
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
	return glanceSample(first, second, time.Since(begin)), nil
}

func glanceSample(first, second fullSample, passed time.Duration) hostSample {
	out := second.hostSample
	var placed, observed, most time.Duration
	for fence, use := range second.Placed {
		placed += max(use.CPU-first.Placed[fence].CPU, 0)
	}
	for pid, p := range second.processes {
		before := first.processes[pid]
		if p.fence != 0 || before.fence != 0 {
			continue
		}
		// A parent can inherit a finished worker's CPU in its waited-child counters.
		grew := max(p.own-before.own, 0)
		observed += grew
		if grew > most {
			most, out.Heaviest = grew, p.name
		}
	}
	other := second.Busy - first.Busy - placed
	for fence := range first.Placed {
		if _, running := second.Placed[fence]; !running {
			// The worker's final burst is still in Busy. Count only directly observed
			// outside work until hostWatch can reconcile the interval with its receipt.
			other = min(other, observed)
			break
		}
	}
	out.Rate = perMille(other, passed)
	return out
}

func perMille(use, over time.Duration) int64 {
	if over <= 0 || use <= 0 {
		return 0
	}
	return int64(use) * milliPerCPU / int64(over)
}

type fullSample struct {
	hostSample

	processes map[int]hostProcess
}

type hostProcess struct {
	pid, parent int
	name        string
	own, cpu    time.Duration // own processor time and total including waited children
	memory      int64
	// fence names the attempt whose worker this process is, or descends from. Zero is none.
	fence int64
}

func sampleHost(fsys fs.FS, root string) (fullSample, error) {
	var out fullSample
	out.Placed = map[int64]placedUse{}
	var err error
	if out.Busy, err = busyTime(fsys); err != nil {
		return out, err
	}
	if out.Memory, err = usedMemory(fsys); err != nil {
		return out, err
	}
	out.processes = hostProcesses(fsys, root)
	for _, p := range out.processes {
		if p.fence == 0 {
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
	total, available, err := memoryCapacity(fsys)
	return total - available, err
}

func memoryCapacity(fsys fs.FS) (int64, int64, error) {
	data, err := fs.ReadFile(fsys, "proc/meminfo")
	if err != nil {
		return 0, 0, fmt.Errorf("read memory use: %w", err)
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
		return 0, 0, errors.New("proc/meminfo does not say how much memory is available")
	}
	return boundedMemory(fsys, values["MemTotal"], values["MemAvailable"])
}

const kibibyte = 1024

// hostProcesses lists what runs, each with the attempt it belongs to. A worker adopts its orphaned descendants, so the
// parents lead to it. A process that ends while it is read is left out.
func hostProcesses(fsys fs.FS, root string) map[int]hostProcess {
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
	out := make(map[int]hostProcess, len(all))
	for _, p := range all {
		one := *p
		for at, steps := p, 0; at != nil && steps < len(all); at, steps = all[at.parent], steps+1 {
			if at.fence != 0 {
				one.fence = at.fence
				one.memory = proportional(fsys, p.pid, p.memory)
				break
			}
		}
		out[p.pid] = one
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
	const parent, user, system, waited, resident = 1, 11, 12, 14, 21
	if len(fields) <= resident {
		return nil
	}
	p := &hostProcess{pid: pid, name: text[open+1 : shut]}
	if p.parent, err = strconv.Atoi(fields[parent]); err != nil {
		return nil
	}
	for i := user; i <= waited; i++ {
		field := fields[i]
		n, parseErr := strconv.ParseInt(field, 10, 64)
		if parseErr != nil {
			return nil
		}
		p.cpu += ticks(n)
		if i == system {
			p.own = p.cpu
		}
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

// Only charge this walk, never other work concurrent in the node process.
// Its CPU appears in the interval starting at the Busy sample just taken.
func (s *hostSample) sampleStorage(root string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var start, end syscall.Rusage
	first := syscall.Getrusage(syscall.RUSAGE_THREAD, &start)
	err := s.measureStorage(root)
	if first == nil && syscall.Getrusage(syscall.RUSAGE_THREAD, &end) == nil {
		s.StorageCPU = time.Duration(end.Utime.Nano() + end.Stime.Nano() - start.Utime.Nano() - start.Stime.Nano())
	}
	return err
}

// measureStorage includes transferred packs before there is a worker, and files left until cleanup.
func (s *hostSample) measureStorage(root string) error {
	dir := filepath.Join(root, "commands")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		dir = root
	} else if err != nil {
		return fmt.Errorf("list commands: %w", err)
	}
	s.WorkStorage = make(map[string]int64)
	s.AvailableStorage = 0
	complete := true
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		size, failure := commandStorage(filepath.Join(dir, entry.Name()))
		if failure != nil {
			complete = false
			continue
		}
		if size > 0 {
			s.WorkStorage[entry.Name()] = size
		}
	}
	// A checkout can contain unreadable directories. Keep identity and the
	// other commands' measurements available for recovery, but offer no
	// headroom against the host's storage limit until a complete walk.
	if !complete {
		return nil
	}
	var stat syscall.Statfs_t
	if err = syscall.Statfs(dir, &stat); err != nil {
		return fmt.Errorf("available space: %w", err)
	}
	if stat.Bsize <= 0 || stat.Bavail > math.MaxInt64 || int64(stat.Bavail) > math.MaxInt64/stat.Bsize {
		return errors.New("invalid filesystem capacity")
	}
	s.AvailableStorage = int64(stat.Bavail) * stat.Bsize
	return nil
}

// Count allocated blocks once per command, without following links outside its workspace.
func commandStorage(dir string) (int64, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("open command: %w", err)
	}
	size, err := allocatedStorage(root.FS())
	return size, errors.Join(err, root.Close())
}

func allocatedStorage(fsys fs.FS) (int64, error) {
	const workDir = "work"
	const blockBytes = 512
	seen := map[[2]uint64]bool{}
	var size int64
	count := func(_ string, entry fs.DirEntry, failure error) error {
		if errors.Is(failure, fs.ErrNotExist) {
			return nil
		}
		if failure != nil {
			return failure
		}
		info, failure := entry.Info()
		if errors.Is(failure, fs.ErrNotExist) {
			return nil
		}
		if failure != nil {
			return fmt.Errorf("read allocation: %w", failure)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return errors.New("unknown storage allocation")
		}
		if stat.Nlink > 1 && !info.IsDir() {
			key := [2]uint64{stat.Dev, stat.Ino}
			if seen[key] {
				return nil
			}
			seen[key] = true
		}
		size += stat.Blocks * blockBytes
		return nil
	}
	for _, name := range []string{workDir, "tmp"} {
		if err := fs.WalkDir(fsys, name, count); err != nil {
			return 0, fmt.Errorf("measure %s: %w", name, err)
		}
	}
	return size, nil
}

// observeStorage bounds the offered capacity by space available on disk. The ledger charges
// each reservation separately, so add back the bytes those reservations already occupy.
func (s *hostSample) observeStorage(snap fleet.Snapshot, o *fleet.Observation) {
	var capacity int64
	for _, st := range snap.Hosts {
		if st.Host.ID == o.Host {
			capacity = st.Host.Capacity.Storage
			break
		}
	}
	if capacity == 0 {
		return
	}
	var total, managed int64
	for _, size := range s.WorkStorage {
		total += size
	}
	for _, r := range snap.Live {
		if r.Host != o.Host {
			continue
		}
		use := o.Usage[r.Ticket.Fence]
		use.Storage = s.WorkStorage[r.Ticket.Request]
		o.Usage[r.Ticket.Fence] = use
		managed += use.Storage
	}
	// Zero also signals an incomplete walk. Keep the full hold even after
	// the ledger releases the readable commands and their separate charges.
	if s.AvailableStorage == 0 {
		o.Unmanaged.Storage = capacity
		return
	}
	o.Unmanaged.Storage = max(total-managed, capacity-s.AvailableStorage-managed)
}

// Package hostload reads a host's load from its proc filesystem: the one-minute load average as a percent of its CPUs,
// and the memory in use as a percent of MemTotal. It is how a host fills node.Load.
package hostload

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/node"
)

// pressureFile is the memory pressure file, relative to the root of a host's filesystem. It is absent on a kernel
// without PSI.
const pressureFile = "proc/pressure/memory"

// bytesPerKB is the number of bytes in the kB unit /proc/meminfo reports in.
const bytesPerKB = 1024

// Local reads the load of the running host, with runtime.NumCPU CPUs, from the root of its proc filesystem.
func Local() (node.Load, error) {
	return Read(os.DirFS("/"), runtime.NumCPU())
}

// Read reads proc/loadavg and proc/meminfo from fsys and returns the load of the host they describe over cpus CPUs.
// LoadPercent is the first loadavg field over cpus, times 100, uncapped. MemoryPercent is (MemTotal - MemAvailable)
// over MemTotal, times 100. Read returns an error naming the file or value if a file is missing or malformed, if
// MemTotal is 0, or if cpus is below 1.
func Read(fsys fs.FS, cpus int) (node.Load, error) {
	if cpus < 1 {
		return node.Load{}, fmt.Errorf("hostload: cpus %d, want at least 1", cpus)
	}
	loadavg, err := fs.ReadFile(fsys, "proc/loadavg")
	if err != nil {
		return node.Load{}, fmt.Errorf("hostload: read proc/loadavg: %w", err)
	}
	load1, err := parseLoadavg(loadavg)
	if err != nil {
		return node.Load{}, err
	}
	meminfo, err := fs.ReadFile(fsys, "proc/meminfo")
	if err != nil {
		return node.Load{}, fmt.Errorf("hostload: read proc/meminfo: %w", err)
	}
	total, available, err := parseMeminfo(meminfo)
	if err != nil {
		return node.Load{}, err
	}
	return node.Load{
		LoadPercent:   load1 / float64(cpus) * 100,
		MemoryPercent: float64(total-available) / float64(total) * 100,
	}, nil
}

// statFile is the CPU counters file, relative to the root of a host's filesystem.
const statFile = "proc/stat"

// The fields of the aggregate cpu line after its name are user, nice, system, idle, iowait and the rest. cpuIdleField and
// cpuIowaitField are the indexes of the idle and iowait fields, and cpuMinFields is the number of fields a line must have
// to reach iowait.
const (
	cpuIdleField   = 3
	cpuIowaitField = 4
	cpuMinFields   = 5
)

// CPUSampler reads how many of a host's CPUs are busy, from the aggregate cpu line of proc/stat over cpus CPUs. It keeps
// the previous sample, so each Read answers for the time since the read before it.
type CPUSampler struct {
	cpus    int
	prev    cpuJiffies
	hasPrev bool
}

// cpuJiffies are the jiffies of the aggregate cpu line at one sample: all of them, and the idle ones, which are the idle
// and iowait fields.
type cpuJiffies struct {
	total uint64
	idle  uint64
}

// NewCPUSampler returns a sampler of the busy CPUs of a host with cpus CPUs. Its first Read has no previous sample.
func NewCPUSampler(cpus int) *CPUSampler {
	return &CPUSampler{cpus: cpus}
}

// Read reads proc/stat from fsys and returns the busy CPUs of the host: the jiffies in use between the previous sample
// and this one, over all the jiffies between them, times the sampler's CPUs. The idle and iowait jiffies are not in use.
// Read returns 0 for the first sample, which has no previous one, and for a sample whose total did not advance. A
// missing proc/stat returns 0 with no error, and leaves the previous sample as it was. Read returns an error naming
// proc/stat if the file is malformed, and then keeps the previous sample.
func (s *CPUSampler) Read(fsys fs.FS) (float64, error) {
	data, err := fs.ReadFile(fsys, statFile)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("hostload: read %s: %w", statFile, err)
	}
	cur, err := parseCPULine(data)
	if err != nil {
		return 0, err
	}
	prev, hadPrev := s.prev, s.hasPrev
	s.prev, s.hasPrev = cur, true
	if !hadPrev {
		return 0, nil
	}
	total := cur.total - prev.total
	if cur.total <= prev.total || cur.idle < prev.idle || cur.idle-prev.idle > total {
		return 0, nil
	}
	idle := cur.idle - prev.idle
	busy := total - idle
	return float64(busy) / float64(total) * float64(s.cpus), nil
}

// parseCPULine returns the jiffies of the aggregate cpu line of a proc/stat file. The line's fields are user, nice,
// system, idle, iowait and the rest; the total is all of them and the idle is the idle and iowait ones. Every field
// must be an unsigned number, and there must be at least the five through iowait.
func parseCPULine(data []byte) (cpuJiffies, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "cpu" {
			continue
		}
		values := fields[1:]
		if len(values) < cpuMinFields {
			return cpuJiffies{}, fmt.Errorf(
				"hostload: %s cpu line has %d fields, want at least %d", statFile, len(values), cpuMinFields)
		}
		return parseJiffies(values)
	}
	return cpuJiffies{}, fmt.Errorf("hostload: %s has no cpu line", statFile)
}

func parseJiffies(values []string) (cpuJiffies, error) {
	var jiffies cpuJiffies
	for i, field := range values {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuJiffies{}, fmt.Errorf("hostload: %s cpu field %q is malformed: %w", statFile, field, err)
		}
		// guest and guest_nice are already included in user and nice.
		const distinctFields = 8
		if i >= distinctFields {
			continue
		}
		if value > math.MaxUint64-jiffies.total {
			return cpuJiffies{}, errors.New("hostload: proc/stat cpu overflow")
		}
		jiffies.total += value
		if i == cpuIdleField || i == cpuIowaitField {
			jiffies.idle += value
		}
	}
	return jiffies, nil
}

// LocalState reads the state of the running host: ReadState over the root of its filesystem, for the gate slice of the
// running user, with runtime.NumCPU CPUs.
func LocalState() (grants.HostState, error) {
	return ReadState(os.DirFS("/"), GateSliceDir(os.Getuid()), runtime.NumCPU())
}

// GateSliceDir returns the directory of the gate slice of user uid, relative to the root of a host's filesystem: the
// holder.GateSlice slice under the user's service manager.
func GateSliceDir(uid int) string {
	return fmt.Sprintf(
		"sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service/app.slice/%s",
		uid, uid, holder.GateSlice,
	)
}

// ReadState reads the state of a host from fsys: its memory pressure, its memory, its CPUs, and the gate slice whose
// directory under fsys is sliceDir. PressureSomeAvg10 is the avg10 of the some line of proc/pressure/memory, and
// PressureRead is false, with no error, when that file does not exist, as on a kernel without PSI. MemTotal and
// MemAvailable are proc/meminfo's kB in bytes. The slice's usage is its cpu.stat usage_usec and its memory.current,
// and Scopes holds the memory.current of each *.scope directory under it, by name. A scope that ends after the slice is
// listed, so that its directory or memory.current no longer exists, is left out of Scopes. A slice directory that does
// not exist reads as no gate work: zero usage and no scopes. ReadState returns an error naming the file if one is
// malformed or missing, and an error if cpus is below 1.
func ReadState(fsys fs.FS, sliceDir string, cpus int) (grants.HostState, error) {
	if cpus < 1 {
		return grants.HostState{}, fmt.Errorf("hostload: cpus %d, want at least 1", cpus)
	}
	state := grants.HostState{CPUs: cpus, Scopes: make(map[string]uint64)}
	if err := readPressure(fsys, &state); err != nil {
		return grants.HostState{}, err
	}
	if err := readMemory(fsys, &state); err != nil {
		return grants.HostState{}, err
	}
	if err := readGateSlice(fsys, sliceDir, &state); err != nil {
		return grants.HostState{}, err
	}
	return state, nil
}

// readPressure sets the memory pressure fields of state from proc/pressure/memory. A missing file leaves
// PressureRead false and is not an error.
func readPressure(fsys fs.FS, state *grants.HostState) error {
	pressure, err := fs.ReadFile(fsys, pressureFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("hostload: read %s: %w", pressureFile, err)
	}
	avg10, err := parsePressure(pressure)
	if err != nil {
		return err
	}
	state.PressureSomeAvg10 = avg10
	state.PressureRead = true
	return nil
}

// readMemory sets MemTotal and MemAvailable of state, in bytes, from proc/meminfo.
func readMemory(fsys fs.FS, state *grants.HostState) error {
	meminfo, err := fs.ReadFile(fsys, "proc/meminfo")
	if err != nil {
		return fmt.Errorf("hostload: read proc/meminfo: %w", err)
	}
	total, available, err := parseMeminfo(meminfo)
	if err != nil {
		return err
	}
	state.MemTotal = total * bytesPerKB
	state.MemAvailable = available * bytesPerKB
	return nil
}

// readGateSlice sets the gate slice fields of state from the slice directory sliceDir. A slice directory that does not
// exist leaves zero usage and no scopes.
func readGateSlice(fsys fs.FS, sliceDir string, state *grants.HostState) error {
	_, err := fs.Stat(fsys, sliceDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("hostload: stat %s: %w", sliceDir, err)
	}
	if state.GateSliceCPUUsec, err = readCPUUsec(fsys, path.Join(sliceDir, "cpu.stat")); err != nil {
		return err
	}
	if state.GateSliceMemory, err = readBytes(fsys, path.Join(sliceDir, "memory.current")); err != nil {
		return err
	}
	entries, err := fs.ReadDir(fsys, sliceDir)
	if err != nil {
		return fmt.Errorf("hostload: read directory %s: %w", sliceDir, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasSuffix(entry.Name(), ".scope") {
			continue
		}
		scope, scopeErr := readBytes(fsys, path.Join(sliceDir, entry.Name(), "memory.current"))
		if errors.Is(scopeErr, fs.ErrNotExist) {
			// The scope ended after the listing, so it holds no memory now and is left out.
			continue
		}
		if scopeErr != nil {
			return scopeErr
		}
		state.Scopes[entry.Name()] = scope
	}
	return nil
}

// readCPUUsec returns the usage_usec line of the cpu.stat file name, in microseconds.
func readCPUUsec(fsys fs.FS, name string) (uint64, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return 0, fmt.Errorf("hostload: read %s: %w", name, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "usage_usec" {
			continue
		}
		usec, parseErr := strconv.ParseUint(fields[1], 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("hostload: %s usage_usec %q is malformed: %w", name, fields[1], parseErr)
		}
		return usec, nil
	}
	return 0, fmt.Errorf("hostload: %s has no usage_usec line", name)
}

// readBytes returns the number in the file name, a byte count such as a memory.current.
func readBytes(fsys fs.FS, name string) (uint64, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return 0, fmt.Errorf("hostload: read %s: %w", name, err)
	}
	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("hostload: %s %q is not a byte count: %w", name, data, err)
	}
	return value, nil
}

// parsePressure returns the avg10 of the some line of a memory pressure file, such as
// "some avg10=0.00 avg60=0.07 avg300=0.05 total=N". It must be a finite, non-negative number.
func parsePressure(data []byte) (float64, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "some" {
			continue
		}
		for _, field := range fields[1:] {
			value, ok := strings.CutPrefix(field, "avg10=")
			if !ok {
				continue
			}
			avg10, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(avg10) || math.IsInf(avg10, 0) || avg10 < 0 {
				return 0, fmt.Errorf("hostload: %s some avg10 %q is not a percentage", pressureFile, value)
			}
			return avg10, nil
		}
		return 0, fmt.Errorf("hostload: %s some line has no avg10", pressureFile)
	}
	return 0, fmt.Errorf("hostload: %s has no some line", pressureFile)
}

// parseLoadavg returns the first field of a loadavg file, the one-minute load average. It must be a finite,
// non-negative number.
func parseLoadavg(data []byte) (float64, error) {
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("hostload: proc/loadavg is empty")
	}
	load1, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(load1) || math.IsInf(load1, 0) || load1 < 0 {
		return 0, fmt.Errorf("hostload: proc/loadavg first field %q is not a load average", fields[0])
	}
	return load1, nil
}

// parseMeminfo returns MemTotal and MemAvailable, in kB, from a meminfo file. Every line must be a name, a colon, an
// unsigned number and an optional kB unit. MemTotal must be set and non-zero, and MemAvailable must be set and not
// above it.
func parseMeminfo(data []byte) (total, available uint64, err error) {
	values := make(map[string]uint64)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, value, lineErr := parseMeminfoLine(line)
		if lineErr != nil {
			return 0, 0, lineErr
		}
		values[name] = value
	}
	total, ok := values["MemTotal"]
	if !ok {
		return 0, 0, errors.New("hostload: proc/meminfo has no MemTotal")
	}
	available, ok = values["MemAvailable"]
	if !ok {
		return 0, 0, errors.New("hostload: proc/meminfo has no MemAvailable")
	}
	if total == 0 {
		return 0, 0, errors.New("hostload: proc/meminfo MemTotal is 0")
	}
	if available > total {
		return 0, 0, fmt.Errorf("hostload: proc/meminfo MemAvailable %d is above MemTotal %d", available, total)
	}
	return total, available, nil
}

// parseMeminfoLine splits one meminfo line, such as "MemTotal:  16318956 kB", into its name and value.
func parseMeminfoLine(line string) (string, uint64, error) {
	fields := strings.Fields(line)
	if len(fields) < 2 || len(fields) > 3 || !strings.HasSuffix(fields[0], ":") ||
		(len(fields) == 3 && fields[2] != "kB") {
		return "", 0, fmt.Errorf("hostload: proc/meminfo line %q is malformed", line)
	}
	value, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("hostload: proc/meminfo line %q is malformed: %w", line, err)
	}
	return strings.TrimSuffix(fields[0], ":"), value, nil
}

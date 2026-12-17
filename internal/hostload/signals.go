package hostload

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	bootFile    = "proc/sys/kernel/random/boot_id"
	netFile     = "proc/net/dev"
	tcpFile     = "proc/net/snmp"
	unavailable = "absent or malformed"
	first       = "first sample"
	dropped     = "counter dropped"
	busyPath    = "busy_cores"
)

// Linux normalizes controller-selected files. Jiffies are deliberately not a wire
// metric. Keep just the baseline corresponding to the caller's predecessor.
type Linux struct {
	mu  sync.Mutex
	cpu map[string]cpuBaseline
}

type cpuBaseline struct {
	id      string
	jiffies cpuJiffies
}

// NodeFiles reads counters independently, so failure of e.g. PSI doesn't discard
// memory or network. A node without a boot identity cannot bind a sample.
func NodeFiles(root fs.FS, name string, at time.Time, cpus int) fleet.RawSample {
	raw := fleet.RawSample{
		Source:   "node",
		Observed: at,
		Files:    make(map[string][]byte),
		Missing:  make(map[string]string),
	}
	for _, key := range []string{bootFile, statFile, "proc/meminfo", pressureFile, "proc/pressure/cpu", "proc/pressure/io", "proc/vmstat", netFile, tcpFile} {
		data, err := fs.ReadFile(root, key)
		if err != nil {
			raw.Missing[key] = "unreadable"
			continue
		}
		raw.Files[key] = data
	}
	storageFiles(root, raw.Files)
	raw.Files["cpus"] = []byte(strconv.Itoa(cpus))
	raw.BootID = strings.TrimSpace(string(raw.Files[bootFile]))
	raw.Machine = &fleetv1.FleetMachine{MachineId: name, Incarnation: raw.BootID}
	return raw
}

// Normalize implements fleet.Normalizer. Received is absent at the sender and
// assigned by the controller exactly once, never when polling cached health.
func (l *Linux) Normalize(raw fleet.RawSample, prev *fleetv1.FleetSample) (*fleetv1.FleetSample, error) {
	if raw.Machine.GetMachineId() == "" || raw.Machine.GetIncarnation() == "" || raw.Source == "" ||
		raw.Observed.IsZero() {
		return nil, errors.New("unbound destination observation")
	}
	sample, err := observation(raw)
	if err != nil {
		return nil, err
	}
	if len(raw.Files) == 0 && raw.Health.GetReadings().GetSample() != nil {
		return sample, nil
	}
	reason := continuity(sample, prev)
	if reason != "" {
		prev = nil
	} else {
		sample.IntervalUsec = proto.Int64(raw.Observed.Sub(prev.Observed.AsTime()).Microseconds())
	}
	l.busy(sample, prev, reason, raw.Files)
	memory(sample, raw.Files["proc/meminfo"])
	sample.Cpu = psi(sample, "cpu", raw.Files["proc/pressure/cpu"])
	sample.Memory = psi(sample, "memory", raw.Files[pressureFile])
	sample.Io = psi(sample, "io", raw.Files["proc/pressure/io"])
	sample.OomKills = fieldNumber(raw.Files["proc/vmstat"], "oom_kill")
	if sample.OomKills == nil {
		sample.Missing["oom_kills"] = unavailable
	} else if prev.GetOomKills() > *sample.OomKills {
		sample.Reset_ = append(sample.Reset_, "oom_kills")
	}
	network(sample, prev, reason, raw.Files)
	storage(sample, prev, raw.Files)
	devices(sample, raw.Files[nvidiaSMI])
	return sample, nil
}

func observation(raw fleet.RawSample) (*fleetv1.FleetSample, error) {
	if raw.SampleID == "" {
		key := fmt.Sprintf(
			"%q/%q/%q/%q/%s",
			raw.Machine.MachineId,
			raw.Machine.Incarnation,
			raw.BootID,
			raw.Source,
			raw.Observed.UTC().Format(time.RFC3339Nano),
		)
		raw.SampleID = fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	}
	sample := proto.CloneOf(raw.Health.GetReadings().GetSample())
	if sample == nil {
		sample = &fleetv1.FleetSample{
			Machine:  proto.CloneOf(raw.Machine),
			BootId:   raw.BootID,
			Source:   raw.Source,
			Observed: timestamppb.New(raw.Observed),
		}
	} else if !proto.Equal(sample.Machine, raw.Machine) || sample.BootId != raw.BootID || sample.Source != raw.Source || !sample.Observed.IsValid() || !sample.Observed.AsTime().Equal(raw.Observed) {
		return nil, errors.New("observation identity or time mismatch")
	}
	if sample.Missing == nil {
		sample.Missing = make(map[string]string)
	}
	maps.Copy(sample.Missing, raw.Missing)
	if sample.SampleId == "" {
		sample.SampleId = raw.SampleID
	}
	if !raw.Received.IsZero() {
		sample.Received = timestamppb.New(raw.Received)
	}
	if sample.Capacity == nil {
		sample.Capacity = &fleetv1.FleetDimensions{}
	}
	return sample, nil
}

func continuity(sample, prev *fleetv1.FleetSample) string {
	switch {
	case sample.BootId == "":
		return "unknown boot"
	case prev == nil:
		return first
	case !proto.Equal(sample.Machine, prev.Machine) || sample.Source != prev.Source || prev.BootId != sample.BootId:
		sample.Reset_ = append(sample.Reset_, "identity")
		return "boot, machine or source changed"
	case !prev.Observed.IsValid() || sample.Observed.AsTime().Sub(prev.Observed.AsTime()).Microseconds() <= 0:
		sample.Missing["interval_usec"] = "out of order"
		return "out of order"
	case prev.Missing["interval_usec"] != "":
		return "no ordered baseline"
	default:
		return ""
	}
}

func (l *Linux) busy(sample, prev *fleetv1.FleetSample, reason string, files map[string][]byte) {
	cpus, err := strconv.Atoi(strings.TrimSpace(string(files["cpus"])))
	if err != nil || cpus <= 0 {
		cpus = strings.Count(string(files[statFile]), "\ncpu")
	}
	if cpus > 0 {
		sample.Capacity.CpuCores = proto.Float64(float64(cpus))
	}
	cur, err := parseCPULine(files[statFile])
	if err != nil || cpus <= 0 {
		sample.Missing[busyPath] = unavailable
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cpu == nil {
		l.cpu = make(map[string]cpuBaseline)
	}
	key := sample.Machine.MachineId
	base := l.cpu[key]
	if sample.Missing["interval_usec"] == "" {
		l.cpu[key] = cpuBaseline{sample.SampleId, cur}
	}
	old := base.jiffies
	switch {
	case reason != "":
		sample.Missing[busyPath] = reason
	case base.id == "" || base.id != prev.SampleId:
		sample.Missing[busyPath] = "no jiffy baseline"
	case cur.total < old.total || cur.idle < old.idle || cur.total-old.total < cur.idle-old.idle:
		sample.Reset_ = append(sample.Reset_, busyPath)
		sample.Missing[busyPath] = dropped
	case cur.total == old.total:
		sample.Missing[busyPath] = "no elapsed ticks"
	default:
		total := cur.total - old.total
		sample.BusyCores = proto.Float64(float64(total-(cur.idle-old.idle)) / float64(total) * float64(cpus))
	}
}

func fieldNumber(data []byte, name string) *uint64 {
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == name {
			return number(fields[1])
		}
	}
	return nil
}

func number(text string) *uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return nil
	}
	return &v
}

func memory(sample *fleetv1.FleetSample, data []byte) {
	kb := func(name string) *int64 {
		value := fieldNumber(data, name)
		if value == nil || *value > math.MaxInt64/bytesPerKB {
			return nil
		}
		return proto.Int64(int64(*value) * bytesPerKB)
	}
	total, available := kb("MemTotal:"), kb("MemAvailable:")
	if total != nil && *total > 0 {
		sample.Capacity.RamBytes = total
	} else {
		sample.Missing["capacity.ram_bytes"] = unavailable
	}
	if available == nil || (total != nil && *available > *total) {
		sample.Missing["available_ram_bytes"] = unavailable
		return
	}
	sample.AvailableRamBytes = available
	if sample.Capacity.RamBytes != nil {
		sample.UsedRamBytes = proto.Int64(*sample.Capacity.RamBytes - *available)
	}
}

func percent(text string) *float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsNaN(value) || value < 0 || value > percentPerGPU {
		return nil
	}
	return &value
}

func psi(sample *fleetv1.FleetSample, resource string, data []byte) *fleetv1.FleetPressure {
	fields := make(map[string]*float64)
	for line := range strings.Lines(string(data)) {
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		for _, pair := range parts[1:] {
			name, value, ok := strings.Cut(pair, "=")
			if ok {
				fields[parts[0]+"_"+name] = percent(value)
			}
		}
	}
	read := func(key string) *float64 {
		if fields[key] == nil {
			sample.Missing[resource+"."+key] = unavailable
		}
		return fields[key]
	}
	return &fleetv1.FleetPressure{
		SomeAvg10: read("some_avg10"),
		SomeAvg60: read("some_avg60"),
		FullAvg10: read("full_avg10"),
		FullAvg60: read("full_avg60"),
	}
}

func retransmits(data []byte) *uint64 {
	index := -1
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "Tcp:" {
			continue
		}
		if index >= 0 && index < len(fields) {
			return number(fields[index])
		}
		index = slices.Index(fields, "RetransSegs")
	}
	return nil
}

func network(sample, prev *fleetv1.FleetSample, reason string, files map[string][]byte) {
	prior := make(map[string]*fleetv1.FleetNetwork)
	for _, value := range prev.GetNetwork() {
		prior[value.InterfaceId] = value
	}
	const txIndex = 8
	for line := range strings.Lines(string(files[netFile])) {
		id, data, ok := strings.Cut(line, ":")
		id = strings.TrimSpace(id)
		if !ok || id == "" {
			continue
		}
		fields := strings.Fields(data)
		value := &fleetv1.FleetNetwork{InterfaceId: id}
		if len(fields) > 0 {
			value.RxBytes = number(fields[0])
		}
		if len(fields) > txIndex {
			value.TxBytes = number(fields[txIndex])
		}
		old := prior[id]
		if old == nil {
			old = &fleetv1.FleetNetwork{}
		}
		value.RxBytesPerSecond = rate(sample, reason, id+".rx_bytes", value.RxBytes, old.RxBytes)
		value.TxBytesPerSecond = rate(sample, reason, id+".tx_bytes", value.TxBytes, old.TxBytes)
		sample.Network = append(sample.Network, value)
	}
	if len(sample.Network) == 0 {
		sample.Missing["network.interfaces"] = unavailable
	}
	tcp := &fleetv1.FleetNetwork{Retransmits: retransmits(files[tcpFile])}
	var old *uint64
	if host := prior[""]; host != nil {
		old = host.Retransmits
	}
	tcp.RetransmitsPerSecond = rate(sample, reason, "retransmits", tcp.Retransmits, old)
	if tcp.Retransmits != nil {
		sample.Network = append(sample.Network, tcp)
	}
}

func rate(sample *fleetv1.FleetSample, reason, path string, value, old *uint64) *float64 {
	path = "network." + path
	switch {
	case value == nil:
		sample.Missing[path] = unavailable
		return nil
	case reason != "": // no comparable interval
	case old == nil:
		reason = first
	case *value < *old:
		reason = dropped
		sample.Reset_ = append(sample.Reset_, path)
	default:
		return proto.Float64(float64(*value-*old) * 1e6 / float64(sample.GetIntervalUsec()))
	}
	sample.Missing[path+"_per_second"] = reason
	return nil
}

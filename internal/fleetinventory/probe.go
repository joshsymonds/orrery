package fleetinventory

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

//go:embed probe.py
var linuxProbe string

// Connection is one existing authenticated destination, not a dialer. Peer
// returns the controller's current binding for THIS connection, never a name
// inferred from command output. Command must preserve argv and cwd literally.
type Connection interface {
	Peer() (fleet.Authority, bool)
	Command(context.Context, hostexec.CommandCall) ([]byte, error)
}

// ToolPin relates a system executable's digest to a controller-verified
// locked environment. A discovered name alone cannot establish a lock.
type ToolPin struct {
	Name, SHA256 string
	Chain        fleet.Toolchain
}

// ProbePolicy is private, like Reader.Trust. Rotate Mapping on any change.
type ProbePolicy struct {
	Now    func() time.Time
	MaxAge time.Duration
	Tools  []ToolPin
}

// Remote implements Observer with a fixed source and peer.
type Remote struct {
	ProbePolicy
	conn   Connection
	source string
}

// Node binds the fixed read requests to an existing node inbox.
func (p ProbePolicy) Node(conn Connection) Remote {
	return Remote{ProbePolicy: p, conn: conn, source: "node"}
}

// SSH takes only an existing authenticated destination channel. No launch,
// forwarding host, address, fallback command or SSH configuration lives here.
func (p ProbePolicy) SSH(conn Connection) Remote {
	return Remote{ProbePolicy: p, conn: conn, source: "ssh"}
}

// Pinned requires independent identifiers, not just a private host name.
func Pinned(host fleet.Authority) bool {
	return host.Name != "" && host.Mapping != "" && host.BootID != "" &&
		host.Machine.GetMachineId() != "" && host.Machine.GetIncarnation() != ""
}

// SameBinding also compares the authority behind the pin. In particular a
// controller name or a new device authorization cannot reuse the old read.
func SameBinding(left, right fleet.Authority) bool {
	return Pinned(left) && left.Name == right.Name && left.Mapping == right.Mapping && left.BootID == right.BootID &&
		left.Machine.GetMachineId() == right.Machine.GetMachineId() &&
		left.Machine.GetIncarnation() == right.Machine.GetIncarnation() && left.Worker == right.Worker &&
		left.OriginPC == right.OriginPC && left.Controller == right.Controller && left.LaunchedClass == right.LaunchedClass &&
		slices.Equal(left.DeviceIDs, right.DeviceIDs) && slices.Equal(left.Resources, right.Resources)
}

func (r Remote) authorized(host fleet.Authority) error {
	switch {
	case r.conn == nil:
		return fmt.Errorf("no authorized %s channel: %w", r.source, fleet.ErrSignalsUnavailable)
	case host.Controller || !host.Worker && !host.OriginPC || r.source == "node" && host.LaunchedClass != "":
		return errors.New("unauthorized probe destination")
	case r.Now == nil || r.MaxAge <= 0:
		return errors.New("unknown observation validity")
	}
	peer, ok := r.conn.Peer()
	if !ok || !SameBinding(peer, host) {
		return errors.New("unknown peer identity or stale mapping")
	}
	return nil
}

type report struct {
	Machine  string             `json:"machine"`
	Boot     string             `json:"boot"`
	Observed int64              `json:"observed"`
	Sample   string             `json:"sample"`
	Files    map[string]*string `json:"files"`
	Arch     string             `json:"arch"`
	Affinity int64              `json:"affinity"`
	Levels   [][]string         `json:"levels"`
	Tools    map[string]string  `json:"tools"`
	Nodes    map[string]string  `json:"nodes"`
	Vulkan   string             `json:"vulkan"`
}

func (r Remote) read(ctx context.Context, host fleet.Authority, mode string) (report, fleet.RawSample, error) {
	var data report
	var raw fleet.RawSample
	if err := r.authorized(host); err != nil {
		return data, raw, err
	}
	out, readErr := r.conn.Command(ctx, probeCall(mode))
	if readErr != nil {
		return data, raw, fmt.Errorf("%s destination read failed: %w", r.source, fleet.ErrSignalsUnavailable)
	}
	received := r.Now()
	if err := r.authorized(host); err != nil {
		return data, raw, err
	}
	if json.Unmarshal(out, &data) != nil || strings.TrimSpace(data.Sample) == "" || data.Observed <= 0 {
		return data, raw, errors.New("invalid destination sample or source time")
	}
	if strings.TrimSpace(data.Machine) != host.Machine.GetMachineId() || strings.TrimSpace(data.Boot) != host.BootID {
		return data, raw, errors.New("destination machine or boot changed")
	}
	observed := time.Unix(0, data.Observed)
	if received.Before(observed) || !received.Before(observed.Add(r.MaxAge)) {
		return data, raw, errors.New("stale destination observation or clock skew")
	}
	raw = fleet.RawSample{
		Machine: &fleetv1.FleetMachine{
			MachineId:   host.Machine.GetMachineId(),
			Incarnation: host.Machine.GetIncarnation(),
		},
		Source:   r.source,
		BootID:   host.BootID,
		SampleID: strings.TrimSpace(data.Sample),
		Observed: observed,
		Received: received,
		Files:    make(map[string][]byte),
		Missing:  make(map[string]string),
	}
	for _, name := range []string{"/proc/stat", "/proc/meminfo", "/proc/pressure/cpu", "/proc/pressure/memory",
		"/proc/pressure/io", "/proc/vmstat", "/proc/net/dev", "/proc/net/snmp"} {
		if value := data.Files[name]; value != nil && *value != "" {
			raw.Files[name] = []byte(*value)
		} else {
			raw.Missing[name] = "destination counter unavailable"
		}
	}
	return data, raw, nil
}

// ReadSample reads destination counters with the source's clock and boot.
func (r Remote) ReadSample(ctx context.Context, host fleet.Authority) (fleet.RawSample, error) {
	host = host.Snapshot()
	mode := countersMode
	if len(host.DeviceIDs) != 0 {
		mode = devicesMode
	}
	data, raw, readErr := r.read(ctx, host, mode)
	if readErr != nil {
		return fleet.RawSample{}, readErr
	}
	if err := data.graphics(host, &fleet.Observation{}); err != nil {
		return fleet.RawSample{}, err
	}
	const gpu = "nvidia-smi"
	if rows := data.Files[gpu]; rows != nil {
		for row := range strings.Lines(*rows) {
			key, _, found := strings.Cut(row, ",")
			id := strings.ToLower(strings.TrimPrefix(key, "GPU-"))
			if found && slices.Contains(host.DeviceIDs, id) {
				raw.Files[gpu] = append(raw.Files[gpu], row...)
			}
		}
	}
	if len(raw.Files[gpu]) == 0 {
		raw.Missing[gpu] = "no verified destination GPU counters"
	}
	return raw, nil
}

// Observe collects a new inventory; asOf is the start of the validation, not the source time.
func (r Remote) Observe(ctx context.Context, host fleet.Authority, asOf time.Time) (fleet.Observation, error) {
	host = host.Snapshot()
	data, raw, readErr := r.read(ctx, host, inventoryMode)
	if readErr != nil {
		return fleet.Observation{}, readErr
	}
	fresh := fleet.Freshness{Authenticated: true, ObservedAt: raw.Observed, ValidUntil: raw.Observed.Add(r.MaxAge)}
	if !asOf.Before(fresh.ValidUntil) {
		return fleet.Observation{}, errors.New("expired destination inventory")
	}
	obs := fleet.Observation{
		Host:      host.Name,
		Machine:   raw.Machine,
		BootID:    raw.BootID,
		Mapping:   host.Mapping,
		Freshness: fresh,
	}
	if err := data.capacity(raw.Files, &obs); err != nil {
		return fleet.Observation{}, err
	}
	if err := data.graphics(host, &obs); err != nil {
		return fleet.Observation{}, err
	}
	for _, pin := range r.Tools {
		if !validDigest(pin.SHA256) || data.Tools[pin.Name] != pin.SHA256 {
			continue
		}
		obs.Tools = append(obs.Tools, pin.Name)
		if validDigest(pin.Chain.LockSHA256) && pin.Chain.Entry != "" && pin.Chain.Lock != "" {
			obs.Toolchains = append(obs.Toolchains, pin.Chain)
		}
	}
	return obs, nil
}

func validDigest(text string) bool {
	digest, err := hex.DecodeString(text)
	return err == nil && len(digest) == sha256.Size
}

const (
	integratedGPU   = "PHYSICAL_DEVICE_TYPE_INTEGRATED_GPU"
	discreteGPU     = "PHYSICAL_DEVICE_TYPE_DISCRETE_GPU"
	kibibyte        = 1024
	controllerFiles = 2 // cpu.max and memory.max
	quotaFields     = 2 // quota and period
)

var (
	cpuLine     = regexp.MustCompile(`(?m)^cpu[0-9]+\s`)
	gpuHeading  = regexp.MustCompile(`(?m)^GPU[0-9]+:[ \t]*$`)
	heapHeading = regexp.MustCompile(`(?m)^[ \t]*memoryHeaps\[[0-9]+\]:[ \t]*$`)
	uuid        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// vulkaninfo's default text report contains the loaded ICD, physical
// device UUID and memory heaps together. Never join separate GPU lists by
// index, count software implementations, or add together multiple heaps.
func (data report) graphics(host fleet.Authority, obs *fleet.Observation) error {
	if len(host.DeviceIDs) == 0 {
		return nil
	}
	if data.Vulkan == "" {
		return errors.New("unknown device limits: Vulkan or ICD unavailable")
	}
	seen := make(map[string]bool)
	for _, block := range gpuHeading.Split(data.Vulkan, -1)[1:] {
		props := properties(block)
		kind := strings.TrimPrefix(props["deviceType"], "VK_")
		if kind != integratedGPU && kind != discreteGPU {
			continue
		}
		id := strings.ToLower(props["deviceUUID"])
		if !uuid.MatchString(id) || id == "00000000-0000-0000-0000-000000000000" || seen[id] {
			return errors.New("unknown or ambiguous Vulkan device identity")
		}
		seen[id] = true
		if !slices.Contains(host.DeviceIDs, id) {
			continue
		}
		device := fleet.Device{ID: id, Freshness: obs.Freshness, ICD: props["driverID"], Fork: props["driverName"]}
		if props["vendorID"] != "" && props["deviceID"] != "" {
			device.GPU = props["vendorID"] + "-" + props["deviceID"]
		}
		heap := localHeap(block, id, kind == integratedGPU)
		if heap.TotalBytes == nil {
			return errors.New("unknown Vulkan device heap limit")
		}
		device.HeapIDs = []string{heap.ID}
		obs.Devices = append(obs.Devices, device)
		mergeHeap(obs, heap)
	}
	if len(obs.Devices) != len(host.DeviceIDs) {
		return errors.New("stale mapping: missing or replaced device incarnation")
	}
	obs.Hardware.GPUCount = new(int64(len(seen)))
	obs.Limits.GPUCount = new(int64(len(obs.Devices)))
	return nil
}

func properties(block string) map[string]string {
	result := make(map[string]string)
	for line := range strings.Lines(block) {
		key, value, found := strings.Cut(line, "=")
		if found {
			result[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return result
}

func localHeap(block, id string, integrated bool) fleet.Heap {
	heap := fleet.Heap{ID: id, Kind: fleet.HeapDedicated}
	if integrated {
		heap.ID, heap.Kind = "system-ram", fleet.HeapShared
	}
	memoryBlock, _, _ := strings.Cut(block, "memoryTypes:")
	for _, entry := range heapHeading.Split(memoryBlock, -1)[1:] {
		if !strings.Contains(entry, "MEMORY_HEAP_DEVICE_LOCAL_BIT") {
			continue
		}
		size, _, _ := strings.Cut(properties(entry)["size"], " ")
		bytes, err := strconv.ParseInt(size, 10, 64)
		if err == nil && bytes > 0 && (heap.TotalBytes == nil || bytes > *heap.TotalBytes) {
			heap.TotalBytes = &bytes
		}
	}
	return heap
}

func mergeHeap(obs *fleet.Observation, heap fleet.Heap) {
	if heap.Kind == fleet.HeapShared {
		for i, other := range obs.Heaps {
			if other.ID == heap.ID {
				obs.Heaps[i].TotalBytes = new(min(*other.TotalBytes, *heap.TotalBytes))
				return
			}
		}
		heap.LimitBytes = obs.Limits.RAMBytes
	}
	obs.Heaps = append(obs.Heaps, heap)
}

func (data report) capacity(files map[string][]byte, obs *fleet.Observation) error {
	obs.Platform = map[string]string{"x86_64": "linux-amd64", "aarch64": "linux-arm64"}[data.Arch]
	cores := float64(len(cpuLine.FindAll(files["/proc/stat"], -1)))
	ram := memory(files["/proc/meminfo"], "MemTotal:")
	if cores == 0 || ram == nil || *ram <= 0 {
		return errors.New("unknown destination hardware totals")
	}
	obs.Hardware = fleet.Dimensions{CPUCores: &cores, RAMBytes: ram}
	obs.Free.RAMBytes = memory(files["/proc/meminfo"], "MemAvailable:")
	if data.Affinity <= 0 || data.Levels == nil {
		return errors.New("unknown CPU or memory limits")
	}
	cpu, mem := min(float64(data.Affinity), cores), *ram
	for _, level := range data.Levels {
		if len(level) != controllerFiles {
			return errors.New("incomplete cgroup limits")
		}
		quota, ok := cpuLimit(level[0], cpu)
		if !ok {
			return errors.New("unknown CPU limit")
		}
		cpu = quota
		if value := strings.TrimSpace(level[1]); value != "max" {
			limit, err := strconv.ParseInt(value, 10, 64)
			if err != nil || limit < 0 {
				return errors.New("unknown memory limit")
			}
			mem = min(mem, limit)
		}
	}
	obs.Limits = fleet.Dimensions{CPUCores: &cpu, RAMBytes: &mem}
	return nil
}

func memory(contents []byte, key string) *int64 {
	for line := range strings.Lines(string(contents)) {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == key && fields[2] == "kB" {
			value, err := strconv.ParseInt(fields[1], 10, 64)
			if err == nil && value >= 0 && value <= math.MaxInt64/kibibyte {
				return new(value * kibibyte)
			}
		}
	}
	return nil
}

func cpuLimit(text string, ceiling float64) (float64, bool) {
	fields := strings.Fields(text)
	if len(fields) != quotaFields {
		return 0, false
	}
	period, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || period <= 0 {
		return 0, false
	}
	if fields[0] == "max" {
		return ceiling, true
	}
	quota, err := strconv.ParseInt(fields[0], 10, 64)
	return min(ceiling, float64(quota)/float64(period)), err == nil && quota > 0
}

func probeCall(mode string) hostexec.CommandCall {
	return hostexec.CommandCall{Dir: "/", Argv: []string{
		"/usr/bin/env", "-i", "PATH=/run/current-system/sw/bin:/usr/bin:/bin", "HOME=/nonexistent", "LC_ALL=C",
		"MESA_SHADER_CACHE_DISABLE=true", "__GL_SHADER_DISK_CACHE=0", "VK_LOADER_LAYERS_DISABLE=~implicit~",
		"python3", "-I", "-S", "-B", "-c", linuxProbe, mode,
	}}
}

type renderIdentity struct {
	Kind, ICD, Driver, Vendor, Device string
}

// InstallationFacts are private service measurements. The caller authenticates
// the transport and checks deployment scope before and after this fixed read.
type InstallationFacts struct {
	Machine, Boot, Sample string
	Devices               map[string][]string
	Hardware              map[string]renderIdentity
	ValidUntil            time.Time
}

// MeasureInstallation joins only explicitly granted render nodes to Vulkan
// hardware. A model name, ordinal or generic character device cannot do this.
func (p ProbePolicy) MeasureInstallation(ctx context.Context,
	command func(context.Context, hostexec.CommandCall) ([]byte, error), nodes []string,
) (InstallationFacts, error) {
	if command == nil || p.Now == nil || p.MaxAge <= 0 {
		return InstallationFacts{}, errors.New("missing installation reader")
	}
	out, err := command(ctx, probeCall("installation"))
	var data report
	if err != nil || json.Unmarshal(out, &data) != nil {
		return InstallationFacts{}, errors.New("installation read unavailable")
	}
	now, observed := p.Now(), time.Unix(0, data.Observed)
	facts := InstallationFacts{
		Machine:    strings.TrimSpace(data.Machine),
		Boot:       strings.TrimSpace(data.Boot),
		Sample:     strings.TrimSpace(data.Sample),
		Devices:    make(map[string][]string),
		Hardware:   make(map[string]renderIdentity),
		ValidUntil: observed.Add(p.MaxAge),
	}
	if facts.Machine == "" || facts.Boot == "" || facts.Sample == "" || data.Observed <= 0 ||
		now.Before(observed) || !now.Before(observed.Add(p.MaxAge)) {
		return InstallationFacts{}, errors.New("missing or stale installation facts")
	}
	for _, node := range nodes {
		id, hardware := data.renderID(node)
		if id == "" || facts.Devices[id] != nil {
			return InstallationFacts{}, errors.New("unsupported or ambiguous installed equipment")
		}
		facts.Devices[id] = []string{node}
		facts.Hardware[id] = hardware
	}
	return facts, nil
}

func (data report) renderMinor(node string) string {
	minor, ok := strings.CutPrefix(node, "/dev/dri/renderD")
	number, err := strconv.ParseUint(minor, 10, 32)
	if !ok || err != nil || strconv.FormatUint(number, 10) != minor || data.Nodes[node] != "226:"+minor {
		return ""
	}
	return minor
}

func (data report) renderID(node string) (string, renderIdentity) {
	var hardware renderIdentity
	minor := data.renderMinor(node)
	if minor == "" {
		return "", hardware
	}
	var id string
	for _, block := range gpuHeading.Split(data.Vulkan, -1)[1:] {
		props := properties(block)
		if props["renderMajor"] != "226" || props["renderMinor"] != minor {
			continue
		}
		kind := strings.TrimPrefix(props["deviceType"], "VK_")
		if id != "" || props["hasRender"] != "true" || props["driverID"] == "" || props["driverName"] == "" ||
			(kind != integratedGPU && kind != discreteGPU) {
			return "", hardware
		}
		hardware = renderIdentity{kind, props["driverID"], props["driverName"], props["vendorID"], props["deviceID"]}
		id = strings.ToLower(props["deviceUUID"])
		if !uuid.MatchString(id) || id == "00000000-0000-0000-0000-000000000000" {
			return "", hardware
		}
	}
	return id, hardware
}

const (
	inventoryMode = "inventory"
	devicesMode   = "devices"
	countersMode  = "counters"
)

// FixedProbe reconstructs an installed service read from its mode alone.
// No command, directory or environment crosses the private relay.
func FixedProbe(mode string) (hostexec.CommandCall, bool) {
	switch mode {
	case "installation", inventoryMode, devicesMode, countersMode:
		return probeCall(mode), true
	default:
		return hostexec.CommandCall{}, false
	}
}

// ProbeRequest recognizes only observation requests made by Remote.
func ProbeRequest(call hostexec.CommandCall) bool {
	for _, mode := range []string{inventoryMode, devicesMode, countersMode} {
		want := probeCall(mode)
		if call.Dir == want.Dir && slices.Equal(call.Argv, want.Argv) {
			return true
		}
	}
	return false
}

// CheckEquipment verifies the independent live report on a measured connection.
// CPU-only counter reads carry no equipment.
func (facts InstallationFacts) CheckEquipment(out []byte) error {
	var data report
	if json.Unmarshal(out, &data) != nil || strings.TrimSpace(data.Sample) == facts.Sample {
		return errors.New("invalid or repeated installation sample")
	}
	for id, nodes := range facts.Devices {
		if len(nodes) != 1 {
			return errors.New("invalid equipment grant")
		}
		live, hardware := data.renderID(nodes[0])
		if live != id || hardware != facts.Hardware[id] {
			return errors.New("live equipment binding changed")
		}
	}
	return nil
}

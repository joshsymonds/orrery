package fleet

import (
	"io/fs"
	"math"
	"slices"
	"strings"
)

// Constraints checks exactly the supplied endpoints and device selection.
// It has no fallback, ranking, clock, I/O or reservation side effects.
type Constraints struct{}

type evaluation struct {
	Candidate
	result     Check
	allocation Allocation
}

// Check evaluates a typed profile against private facts. Findings contain
// static text only; each cause and field can be tested independently.
func (Constraints) Check(candidate Candidate) Check {
	result, _ := (Constraints{}).Pack(candidate, nil)
	return result
}

// Allocation records one physical charge per distinct selected heap in a
// lease. RAM includes the shared domains. No estimate participates.
type Allocation struct {
	CPU     float64          `json:"cpu"`
	RAM     int64            `json:"ram"`
	Devices int64            `json:"devices"`
	Heaps   map[string]int64 `json:"heaps,omitempty"`
}

// Pack checks the exact selection against outstanding charges on this incarnation.
func (Constraints) Pack(candidate Candidate, active []Allocation) (Check, Allocation) {
	eval := evaluation{Candidate: candidate}
	origin := eval.authority(candidate.Origin, "origin")
	worker := eval.authority(candidate.Destination, "destination")
	eval.reach(origin, worker)
	eval.inputs()
	eval.outputs()
	sample := eval.observations(origin, worker)
	eval.capabilities(sample)
	eval.exclusive(worker, sample)
	eval.totals(worker, sample)
	eval.pack(sample, active)
	eval.result.Satisfied = len(eval.result.Findings) == 0
	return eval.result, eval.allocation
}

func (e *evaluation) deny(code, field, summary string) {
	finding := Diagnostic{Code: code, Field: field, Summary: summary}
	if !slices.Contains(e.result.Findings, finding) {
		e.result.Findings = append(e.result.Findings, finding)
	}
}

func (e *evaluation) inputs() {
	local := sameMachine(e.Origin, e.Destination)
	inputs := e.Profile.Inputs
	if e.Profile.Locality != LocalityPortable && (!local || e.Profile.Locality != LocalityOrigin) {
		e.deny("locality", "locality", "work confined to the authorized originating PC")
	}
	if len(inputs.SiteBound) > 0 && (!local || e.Profile.Locality != LocalityOrigin) {
		e.deny("site", "inputs.site_bound", "site-bound input cannot move")
	}
	for _, path := range e.Inputs {
		declared := slices.Contains(inputs.Portable, path) || local && slices.Contains(inputs.SiteBound, path)
		if !safeCandidatePath(path) || !declared {
			e.deny("input", "inputs", "unsafe or undeclared input")
		}
	}
}

func safeCandidatePath(path string) bool {
	return fs.ValidPath(path) && path != "." && !strings.ContainsAny(path, "\\\x00*?[]") &&
		!slices.Contains(strings.Split(path, "/"), ".git")
}

func permits(bound, request Delivery) bool {
	switch request {
	case DeliveryDeny:
		return true
	case DeliveryLocal:
		return bound == DeliveryLocal || bound == DeliveryReturn
	case DeliveryReturn:
		return bound == DeliveryReturn
	default:
		return false
	}
}

func (e *evaluation) outputs() {
	policy, bound := e.Profile.Outputs, e.Inventory.OutputCap
	if !permits(bound.Return, policy.Return) || len(e.Profile.Inputs.SiteBound) > 0 && policy.Return == DeliveryReturn {
		e.deny("return", "outputs.return", "return exceeds private or site boundary")
	}
	if !permits(policy.Return, policy.Dump) || !permits(bound.Dump, policy.Dump) {
		e.deny("dump", "outputs.dump", "dump exceeds return or private boundary")
	}
	remaining := policy.MaxBytes
	if remaining < 0 || remaining > bound.MaxBytes {
		e.deny("size", "outputs.max_bytes", "declared ceiling exceeds private restriction")
	}
	for _, path := range policy.Paths {
		if !safeCandidatePath(path) || !slices.Contains(bound.Paths, path) {
			e.deny("path", "outputs.paths", "output outside private allowlist")
		}
	}
	e.artifacts(policy, remaining)
}

func (e *evaluation) artifacts(policy Outputs, remaining int64) {
	for _, artifact := range e.Outputs {
		if !artifact.Regular || !slices.Contains(policy.Paths, artifact.Path) {
			e.deny("artifact", "outputs.paths", "unlisted or nonregular output")
		}
		if artifact.Bytes < 0 || artifact.Bytes > remaining {
			e.deny("size", "outputs.max_bytes", "invalid or excessive combined output size")
		} else {
			remaining -= artifact.Bytes
		}
		if artifact.Delivery == DeliveryDeny || !permits(policy.Return, artifact.Delivery) {
			e.deny("return", "outputs.return", "output delivery forbidden")
		}
		if artifact.Dump && !permits(policy.Dump, artifact.Delivery) {
			e.deny("dump", "outputs.dump", "dump delivery forbidden")
		}
	}
}

func (e *evaluation) known(field, name string, catalog []string) {
	if name == "" || !slices.Contains(catalog, name) {
		e.deny("unknown", field, "unknown capability")
	}
}

func (e *evaluation) capabilities(sample Observation) {
	catalog, required := e.Inventory.Known, e.Profile.Capabilities
	e.known("capabilities.platform", required.Platform, catalog.Platforms)
	if required.Platform != sample.Platform {
		e.deny("platform", "capabilities.platform", "platform mismatch")
	}
	for _, tool := range required.Tools {
		e.known("capabilities.tools", tool, catalog.Tools)
		if !slices.Contains(sample.Tools, tool) {
			e.deny("tool", "capabilities.tools", "required tool unavailable")
		}
	}
	chain := e.Profile.Toolchain
	e.known("toolchain.entry", chain.Entry, catalog.Entries)
	if !slices.ContainsFunc(sample.Toolchains, func(item Toolchain) bool {
		return chain.Entry == item.Entry && chain.Lock == item.Lock && chain.Cache == item.Cache &&
			(chain.LockSHA256 == "" || chain.LockSHA256 == item.LockSHA256)
	}) {
		e.deny("toolchain", "toolchain", "locked toolchain or cache boundary unavailable")
	}
	if required.GPU != "" {
		e.known("capabilities.gpu", required.GPU, catalog.GPUs)
	}
	if required.ICD != "" {
		e.known("capabilities.icd", required.ICD, catalog.ICDs)
	}
	if required.Fork != "" {
		e.known("capabilities.fork", required.Fork, catalog.Forks)
	}
}

func overlap(left, right []string) bool {
	return slices.ContainsFunc(left, func(name string) bool { return slices.Contains(right, name) })
}

func (e *evaluation) resources(worker Authority, sample Observation) {
	for _, name := range e.Profile.Exclusive.Resources {
		pooled := slices.ContainsFunc(e.Inventory.Pools, func(pool Pool) bool {
			return pool.Host == worker.Name && slices.Contains(pool.Members, name)
		})
		if !pooled && !slices.Contains(worker.Resources, name) {
			e.deny("membership", "exclusive.resources", "resource outside private membership")
		}
		if !slices.Contains(sample.Resources, name) {
			e.deny("resource", "exclusive.resources", "required resource unavailable")
		}
	}
}

func (e *evaluation) exclusive(worker Authority, sample Observation) {
	e.resources(worker, sample)
	scope := e.Profile.Exclusive
	for _, record := range e.Inventory.Facts.Leases {
		lease := record.GetLease()
		if lease.GetReleased() {
			continue
		}
		machine := lease.GetMachine()
		if machine.GetMachineId() == "" || machine.GetIncarnation() == "" {
			e.deny("lease", "exclusive", "unresolved reservation identity")
			continue
		}
		if !sameMachine(machine, worker.Machine) {
			continue
		}
		if lease.GetExclusiveHost() || scope.Host {
			e.deny("busy", "exclusive.host", "conflicting host lease")
		}
		if overlap(lease.GetDeviceIds(), e.DeviceIDs) {
			e.deny("busy", "exclusive.device", "conflicting device lease")
		}
		if overlap(lease.GetResources(), scope.Resources) {
			e.deny("busy", "exclusive.resources", "conflicting resource lease")
		}
	}
	for _, pool := range e.Inventory.Pools {
		e.pool(worker, pool)
	}
}

func (e *evaluation) pool(worker Authority, pool Pool) {
	wanted := func(member string) bool {
		return slices.Contains(e.Profile.Exclusive.Resources, member) || slices.Contains(e.DeviceIDs, member)
	}
	if !slices.ContainsFunc(pool.Members, wanted) {
		return
	}
	if pool.Host != worker.Name || pool.Host != e.Inventory.Facts.Origin.Host {
		e.deny("membership", "pools.host", "pool member outside its authorized host")
		return
	}
	occupied := 0
	for _, member := range pool.Members {
		held, counts := e.poolHold(worker, member)
		if held && wanted(member) {
			e.deny("busy", "pools.members", "pool member already held")
		}
		if wanted(member) || counts {
			occupied++
		}
	}
	if occupied > pool.Cap {
		e.deny("cap", "pools.cap", "per-project machine pool cap exceeded")
	}
}

// A lease alone does not identify the project. Charge it unless the
// controller has positively attributed that occupied member elsewhere.
func (e *evaluation) poolHold(worker Authority, member string) (held, counts bool) {
	facts := e.Inventory.Facts
	for _, hold := range facts.PoolHolds {
		if hold.Host == worker.Name && hold.Member == member {
			held = true
			counts = counts || !hold.OtherProject
		}
	}
	if held {
		return held, counts
	}
	for _, record := range facts.Leases {
		lease := record.GetLease()
		if !lease.GetReleased() && sameMachine(lease.GetMachine(), worker.Machine) &&
			(slices.Contains(lease.GetResources(), member) || slices.Contains(lease.GetDeviceIds(), member)) {
			return true, true
		}
	}
	return false, false
}

// A ceiling is not evidence of hardware. Never replace a missing total by a
// limit, a free sample, or an estimate.
func limited[T int64 | float64](total, limit *T) *T {
	if total == nil || !validTotal(*total) {
		return nil
	}
	if limit == nil {
		return copyAmount(total)
	}
	if !validTotal(*limit) {
		return nil
	}
	return new(min(*total, *limit))
}

func validTotal[T int64 | float64](value T) bool {
	return value >= 0 && !math.IsInf(float64(value), 0)
}

func minimum[T int64 | float64](eval *evaluation, field string, need, total *T) {
	if need == nil {
		return
	}
	switch {
	case !validTotal(*need):
		eval.deny("invalid", field, "invalid hard minimum")
	case *need == 0:
		return
	case total == nil:
		eval.deny("missing", field, "missing usable total")
	case *total < *need:
		eval.deny("insufficient", field, "insufficient usable total")
	}
}

func (e *evaluation) totals(worker Authority, sample Observation) {
	hardware, limits := sample.Hardware, sample.Limits
	usable := &e.result.Usable
	usable.CPUCores = limited(hardware.CPUCores, limits.CPUCores)
	usable.RAMBytes = limited(hardware.RAMBytes, limits.RAMBytes)
	e.result.Free = sample.Free
	need := e.Profile.Minimum
	minimum(e, "minimum.cpu_cores", need.CPUCores, usable.CPUCores)
	minimum(e, "minimum.ram_bytes", need.RAMBytes, usable.RAMBytes)
	e.devices(worker, sample)
	minimum(e, "minimum.gpu_count", need.GPUCount, usable.GPUCount)
	minimum(e, "minimum.vram_bytes", need.VRAMBytes, usable.VRAMBytes)
}

func (e *evaluation) requireDevices() {
	required := e.Profile.Capabilities
	need := e.Profile.Minimum
	deviceRequired := required.GPU != "" || required.ICD != "" || required.Fork != "" || required.Heap != "" ||
		e.Profile.Exclusive.Device || need.VRAMBytes != nil && *need.VRAMBytes > 0
	if deviceRequired && len(e.DeviceIDs) == 0 {
		e.deny("device", "devices", "eligible device required")
	}
}

func (e *evaluation) devices(worker Authority, sample Observation) {
	e.requireDevices()
	selected := make(map[string]bool)
	shared := make(map[string]bool)
	var weakest *int64
	for _, id := range e.DeviceIDs {
		if selected[id] || id == "" || !slices.Contains(worker.DeviceIDs, id) {
			e.deny("identity", "devices", "duplicate or unauthorized device incarnation")
			continue
		}
		device, found := single(sample.Devices, func(item Device) bool { return item.ID == id })
		if !found {
			e.deny("observation", "devices", "missing or changed device incarnation")
			continue
		}
		if !e.deviceProperties(device) {
			continue
		}
		heap := e.deviceHeap(sample, device)
		if heap.ID == "" && e.Profile.Capabilities.Heap != "" {
			e.deny("heap", "capabilities.heap", "required heap unavailable")
			continue
		}
		switch {
		case len(selected) == 0:
			weakest = heap.TotalBytes
		case heap.TotalBytes == nil:
			weakest = nil
		default:
			weakest = limited(weakest, heap.TotalBytes)
		}
		selected[id] = true
		e.chargeHeap(heap)
		if heap.Kind == HeapShared {
			shared[heap.ID] = true
		}
	}
	e.result.Usable.VRAMBytes = weakest
	e.deviceCount(sample, int64(len(selected)))
	e.sharedMemory(int64(len(shared)))
}

func (e *evaluation) chargeHeap(heap Heap) {
	if need := e.Profile.Minimum.VRAMBytes; heap.ID != "" && need != nil && *need > 0 {
		if e.allocation.Heaps == nil {
			e.allocation.Heaps = make(map[string]int64)
		}
		e.allocation.Heaps[heap.ID] = *need
	}
}

func (e *evaluation) deviceCount(sample Observation, count int64) {
	usable := &e.result.Usable
	ceiling := limited(sample.Hardware.GPUCount, sample.Limits.GPUCount)
	usable.GPUCount = limited(ceiling, &count)
	if count > 0 && (ceiling == nil || count > *ceiling) {
		e.deny("device_limit", "devices", "selection exceeds known device capacity")
	}
}

func (e *evaluation) deviceProperties(device Device) bool {
	eligible := e.fresh(device.Freshness, "devices")
	required := e.Profile.Capabilities
	if required.GPU != "" && device.GPU != required.GPU {
		e.deny("gpu", "capabilities.gpu", "GPU mismatch")
		eligible = false
	}
	if required.ICD != "" && device.ICD != required.ICD {
		e.deny("icd", "capabilities.icd", "required ICD not on selected device")
		eligible = false
	}
	if required.Fork != "" && device.Fork != required.Fork {
		e.deny("fork", "capabilities.fork", "required fork not on selected device")
		eligible = false
	}
	return eligible
}

// Only one heap can satisfy a per-device minimum. A sufficient dedicated
// domain needs no shared charge. Do not sum separate allocations.
func (e *evaluation) deviceHeap(sample Observation, device Device) Heap {
	kind := e.Profile.Capabilities.Heap
	var best Heap
	for _, id := range device.HeapIDs {
		heap, found := single(sample.Heaps, func(item Heap) bool { return item.ID == id })
		if !found || !heap.matches(kind) {
			continue
		}
		heap.TotalBytes = e.heapBytes(sample, heap)
		minimumBytes := e.Profile.Minimum.VRAMBytes
		if heap.Kind == HeapDedicated &&
			(minimumBytes == nil || heap.TotalBytes != nil && *heap.TotalBytes >= *minimumBytes) {
			return heap
		}
		if best.ID == "" || heap.TotalBytes != nil && (best.TotalBytes == nil || *heap.TotalBytes > *best.TotalBytes) {
			best = heap
		}
	}
	return best
}

func (heap Heap) matches(kind HeapKind) bool {
	return heap.ID != "" && (heap.Kind == HeapDedicated || heap.Kind == HeapShared) &&
		(kind == "" || kind == HeapEither || kind == heap.Kind)
}

func (e *evaluation) heapBytes(sample Observation, heap Heap) *int64 {
	total := limited(heap.TotalBytes, heap.LimitBytes)
	if heap.Kind == HeapShared {
		if e.result.Usable.RAMBytes == nil {
			return nil
		}
		total = limited(total, e.result.Usable.RAMBytes)
	} else {
		total = limited(total, sample.Hardware.VRAMBytes)
	}
	return limited(total, sample.Limits.VRAMBytes)
}

func (e *evaluation) sharedMemory(domains int64) {
	need := e.Profile.Minimum
	if domains == 0 || need.VRAMBytes == nil || *need.VRAMBytes <= 0 {
		return
	}
	ram := e.result.Usable.RAMBytes
	if ram == nil {
		e.deny("missing", "minimum.ram_bytes", "shared heap requires physical RAM total")
		return
	}
	available := *ram
	if need.RAMBytes != nil && *need.RAMBytes > 0 {
		available -= *need.RAMBytes
	}
	if available/domains < *need.VRAMBytes {
		e.deny("shared", "minimum.ram_bytes", "combined shared heap and RAM minima exceed physical memory")
		return
	}
	e.allocation.RAM = domains * *need.VRAMBytes
}

func (e *evaluation) pack(sample Observation, active []Allocation) {
	if len(e.result.Findings) > 0 {
		return
	}
	need := e.Profile.Minimum
	if need.CPUCores != nil {
		e.allocation.CPU = *need.CPUCores
	}
	if need.RAMBytes != nil {
		e.allocation.RAM += *need.RAMBytes
	}
	e.allocation.Devices = int64(len(e.DeviceIDs))
	if len(active) == 0 {
		return
	}
	all := append(slices.Clone(active), e.allocation)
	fitsCharges(e, "minimum.cpu_cores", e.result.Usable.CPUCores, all, func(a Allocation) float64 { return a.CPU })
	fitsCharges(e, "minimum.ram_bytes", e.result.Usable.RAMBytes, all, func(a Allocation) int64 { return a.RAM })
	fitsCharges(
		e,
		"minimum.gpu_count",
		limited(sample.Hardware.GPUCount, sample.Limits.GPUCount),
		all,
		func(a Allocation) int64 { return a.Devices },
	)
	for id := range e.allocation.Heaps {
		heap, _ := single(sample.Heaps, func(h Heap) bool { return h.ID == id })
		fitsCharges(
			e,
			"minimum.vram_bytes",
			e.heapBytes(sample, heap),
			all,
			func(a Allocation) int64 { return a.Heaps[id] },
		)
	}
}

func fitsCharges[amountType int64 | float64](
	eval *evaluation,
	field string,
	total *amountType,
	all []Allocation,
	amount func(Allocation) amountType,
) {
	var remaining amountType
	if total != nil {
		remaining = *total
	}
	for _, charge := range all {
		need := amount(charge)
		if need == 0 {
			continue
		}
		if total == nil || !validTotal(need) || need > remaining {
			minimum(eval, field, &need, limited(total, &remaining))
			return
		}
		remaining -= need
	}
}

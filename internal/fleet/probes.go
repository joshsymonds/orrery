package fleet

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Counterchecks uses isolated, invented observations, never controller data.
type Counterchecks struct{}

// RunProbe requires both a positive witness and the specific negative finding.
func (Counterchecks) RunProbe(checker Checker, probe Probe) ProbeResult {
	control := checker.Check(probe.Control)
	negative := checker.Check(probe.Counterexample)
	matched := slices.ContainsFunc(negative.Findings, func(d Diagnostic) bool {
		return d.Field == probe.Expected.Field && d.Code == probe.Expected.Code
	})
	return ProbeResult{Label: probe.Label, Expected: probe.Expected, Observed: negative.Findings,
		Passed: control.Satisfied && !negative.Satisfied && matched}
}

const (
	otherName  = "other"
	unsafePath = "../outside"
)

type examples struct {
	profile Profile
	cases   []Probe
}

// Probes preserves the declaration on both sides of every comparison.
func (Counterchecks) Probes(profile Profile) ([]Probe, error) {
	if err := validateProfile(profile); err != nil {
		return nil, err
	}
	// Device identities must be enumerated; don't allocate unbounded slices or
	// run the quadratic identity check on an untrusted int64.
	const maxSyntheticDevices = 1024
	if profile.Minimum.Wire().GetGpuCount() > maxSyntheticDevices {
		return nil, errors.New("GPU count too large for offline identity counterchecks")
	}
	builder := examples{profile: profile}
	for i, route := range profile.Routes {
		control := witness(profile, route)
		bad := witness(profile, route)
		bad.Inventory.Routes = nil
		builder.record(fmt.Sprintf("unreachable route[%d]", i), "unreachable", "routes.name", control, bad)
	}
	builder.capabilities()
	builder.leases()
	builder.outputs()
	builder.inputs()
	builder.minima()
	return builder.cases, nil
}

func witness(profile Profile, route Route) Candidate {
	pc := &fleetv1.FleetMachine{MachineId: "pc", Incarnation: "one"}
	now := time.Unix(1, 0)
	fresh := Freshness{ObservedAt: now, ValidUntil: now.Add(time.Second), Authenticated: true}
	caps := profile.Capabilities
	sample := Observation{Host: "pc", Machine: pc, Freshness: fresh, Platform: caps.Platform, Tools: caps.Tools,
		Toolchains: []Toolchain{profile.Toolchain}, Resources: profile.Exclusive.Resources,
		Hardware: Dimensions{CPUCores: new(math.MaxFloat64), RAMBytes: new(int64(math.MaxInt64))}}
	kind := HeapDedicated
	if caps.Heap == HeapShared {
		kind = HeapShared
	}
	sample.Heaps = []Heap{{ID: "memory", Kind: kind, TotalBytes: new(int64(math.MaxInt64))}}
	count := max(int64(1), profile.Minimum.Wire().GetGpuCount())
	sample.Hardware.GPUCount = &count
	ids := make([]string, 0, count)
	for i := range count {
		id := strconv.FormatInt(i, 10)
		ids = append(ids, id)
		sample.Devices = append(
			sample.Devices,
			Device{
				ID:        id,
				Freshness: fresh,
				GPU:       caps.GPU,
				ICD:       caps.ICD,
				Fork:      caps.Fork,
				HeapIDs:   []string{"memory"},
			},
		)
	}
	inv := Inventory{
		Known: Catalog{
			Platforms: []string{caps.Platform},
			Tools:     caps.Tools,
			Entries:   []string{profile.Toolchain.Entry},
			GPUs:      []string{caps.GPU},
			ICDs:      []string{caps.ICD},
			Forks:     []string{caps.Fork},
		},
		OutputCap: profile.Outputs,
		Hosts: []Authority{
			{Name: sample.Host, Machine: pc, OriginPC: true, Worker: true, DeviceIDs: ids, Resources: sample.Resources},
		},
		Classes: []Class{{Name: route.Class, Hosts: []string{sample.Host}, Reach: []string{sample.Host}}},
		Routes: []Reach{
			{Route: route, Origin: pc, Destination: pc},
		},
		Facts: Facts{AsOf: now, Origin: sample, Machines: []Observation{sample}},
	}
	return Candidate{Profile: profile, Route: route, Origin: pc, Destination: pc, DeviceIDs: ids, Inventory: inv,
		Inputs: slices.Concat(profile.Inputs.Portable, profile.Inputs.SiteBound)}
}

func (builder *examples) record(label, code, field string, control, bad Candidate) {
	builder.cases = append(
		builder.cases,
		Probe{Label: label, Expected: Diagnostic{Code: code, Field: field}, Control: control, Counterexample: bad},
	)
}

func (builder *examples) add(label, code, field string, change func(*Candidate, *Observation)) {
	profile := builder.profile
	bad := witness(profile, profile.Routes[0])
	change(&bad, &bad.Inventory.Facts.Machines[0])
	builder.record(label, code, field, witness(profile, profile.Routes[0]), bad)
}

func (builder *examples) capabilities() {
	caps := builder.profile.Capabilities
	if builder.profile.Toolchain.LockSHA256 != "" {
		builder.add(
			"toolchain digest",
			"toolchain",
			"toolchain",
			func(_ *Candidate, sample *Observation) { sample.Toolchains[0].LockSHA256 = "" },
		)
	}
	builder.add(
		"platform mismatch",
		"platform",
		"capabilities.platform",
		func(_ *Candidate, s *Observation) { s.Platform = "" },
	)
	for i := range caps.Tools {
		builder.add(
			fmt.Sprintf("missing tool[%d]", i),
			"tool",
			"capabilities.tools",
			func(_ *Candidate, s *Observation) { s.Tools = slices.Delete(slices.Clone(s.Tools), i, i+1) },
		)
	}
	for _, key := range []string{"entry", "lock", "cache"} {
		builder.add("toolchain "+key, "toolchain", "toolchain", func(_ *Candidate, s *Observation) {
			chain := &s.Toolchains[0]
			switch key {
			case "entry":
				chain.Entry = ""
			case "lock":
				chain.Lock = ""
			case "cache":
				chain.Cache = ""
			}
		})
	}
	if caps.GPU != "" {
		builder.add(
			"missing GPU",
			"gpu",
			"capabilities.gpu",
			func(_ *Candidate, s *Observation) { s.Devices[0].GPU = "" },
		)
	}
	if caps.ICD != "" {
		builder.add(
			"missing ICD",
			"icd",
			"capabilities.icd",
			func(_ *Candidate, s *Observation) { s.Devices[0].ICD = "" },
		)
	}
	if caps.Fork != "" {
		builder.add(
			"missing fork",
			"fork",
			"capabilities.fork",
			func(_ *Candidate, s *Observation) { s.Devices[0].Fork = "" },
		)
	}
	if caps.Heap != "" {
		builder.add("missing heap", "heap", "capabilities.heap", func(_ *Candidate, s *Observation) { s.Heaps = nil })
	}
}

func (builder *examples) leases() {
	conflict := func(label, field string, lease *fleetv1.FleetLease) {
		builder.add(label, "busy", field, func(candidate *Candidate, _ *Observation) {
			lease.Machine = candidate.Destination
			candidate.Inventory.Facts.Leases = []*fleetv1.FleetRecord{{Body: &fleetv1.FleetRecord_Lease{Lease: lease}}}
		})
	}
	scope := builder.profile.Exclusive
	if scope.Host {
		conflict("conflicting host lease", "exclusive.host", &fleetv1.FleetLease{})
	}
	if scope.Device {
		conflict("conflicting device lease", "exclusive.device", &fleetv1.FleetLease{DeviceIds: []string{"0"}})
	}
	for i, name := range scope.Resources {
		conflict(
			fmt.Sprintf("conflicting resource lease[%d]", i),
			"exclusive.resources",
			&fleetv1.FleetLease{Resources: []string{name}},
		)
	}
}

func (builder *examples) inputs() {
	relocate := func(candidate *Candidate, _ *Observation) {
		other := &fleetv1.FleetMachine{MachineId: otherName, Incarnation: "one"}
		candidate.Origin = other
		candidate.Inventory.Hosts = append(
			candidate.Inventory.Hosts,
			Authority{Name: otherName, Machine: other, OriginPC: true},
		)
		candidate.Inventory.Facts.Origin = Observation{
			Host:      otherName,
			Machine:   other,
			Freshness: candidate.Inventory.Facts.Origin.Freshness,
		}
		candidate.Inventory.Classes[0].Reach = []string{otherName}
		candidate.Inventory.Routes[0].Origin = other
	}
	if builder.profile.Locality == LocalityOrigin {
		builder.add("forbidden relocation", "locality", "locality", func(candidate *Candidate, sample *Observation) {
			relocate(candidate, sample)
			candidate.Inputs = candidate.Profile.Inputs.Portable
		})
	}
	if len(builder.profile.Inputs.SiteBound) > 0 {
		builder.add("site mismatch", "site", "inputs.site_bound", func(candidate *Candidate, sample *Observation) {
			relocate(candidate, sample)
			candidate.Inputs = candidate.Profile.Inputs.SiteBound
		})
	}
	builder.add(
		"unsafe input",
		"input",
		"inputs",
		func(candidate *Candidate, _ *Observation) { candidate.Inputs = []string{unsafePath} },
	)
}

func (builder *examples) outputs() {
	policy := builder.profile.Outputs
	for i := range policy.Paths {
		builder.add(
			fmt.Sprintf("private output path[%d]", i),
			"path",
			"outputs.paths",
			func(candidate *Candidate, _ *Observation) {
				candidate.Inventory.OutputCap.Paths = slices.Delete(slices.Clone(policy.Paths), i, i+1)
			},
		)
	}
	path := unsafePath
	if len(policy.Paths) > 0 {
		path = policy.Paths[0]
	}
	artifact := Artifact{Path: path, Regular: true, Delivery: DeliveryLocal}
	builder.add("unsafe output", "artifact", "outputs.paths", func(candidate *Candidate, _ *Observation) {
		candidate.Outputs = []Artifact{{Path: unsafePath, Regular: true, Delivery: DeliveryLocal}}
	})
	builder.add(
		"nonregular output",
		"artifact",
		"outputs.paths",
		func(candidate *Candidate, _ *Observation) {
			candidate.Outputs = []Artifact{{Path: path, Delivery: DeliveryLocal}}
		},
	)
	builder.add("combined output size", "size", "outputs.max_bytes", func(candidate *Candidate, _ *Observation) {
		candidate.Outputs = []Artifact{artifact, artifact}
		candidate.Outputs[0].Bytes = policy.MaxBytes
		candidate.Outputs[1].Bytes = 1
	})
	builder.add(
		"output delivery "+string(policy.Return),
		"return",
		"outputs.return",
		func(candidate *Candidate, _ *Observation) {
			candidate.Outputs = []Artifact{artifact}
			candidate.Outputs[0].Delivery = outside(policy.Return)
		},
	)
	builder.add(
		"dump delivery "+string(policy.Dump),
		"dump",
		"outputs.dump",
		func(candidate *Candidate, _ *Observation) {
			candidate.Outputs = []Artifact{artifact}
			candidate.Outputs[0].Dump = true
			candidate.Outputs[0].Delivery = outside(policy.Dump)
		},
	)
}

func outside(bound Delivery) Delivery {
	switch bound {
	case DeliveryDeny:
		return DeliveryLocal
	case DeliveryLocal:
		return DeliveryReturn
	default:
		return "public"
	}
}

func (builder *examples) minima() {
	minimum := builder.profile.Minimum.Wire()
	if minimum.GetCpuCores() > 0 {
		builder.add(
			"CPU total",
			"insufficient",
			"minimum.cpu_cores",
			func(_ *Candidate, s *Observation) { s.Limits.CPUCores = new(0.0) },
		)
	}
	if minimum.GetRamBytes() > 0 {
		builder.add(
			"RAM total",
			"insufficient",
			"minimum.ram_bytes",
			func(_ *Candidate, s *Observation) { s.Limits.RAMBytes = new(int64(0)) },
		)
	}
	if minimum.GetGpuCount() > 0 {
		builder.add(
			"GPU count",
			"insufficient",
			"minimum.gpu_count",
			func(candidate *Candidate, _ *Observation) { candidate.DeviceIDs = candidate.DeviceIDs[1:] },
		)
	}
	if minimum.GetVramBytes() > 0 {
		builder.add(
			"VRAM per device",
			"insufficient",
			"minimum.vram_bytes",
			func(_ *Candidate, s *Observation) { s.Limits.VRAMBytes = new(int64(0)) },
		)
	}
}

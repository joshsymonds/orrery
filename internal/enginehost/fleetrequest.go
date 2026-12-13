package enginehost

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetInputs is controller provenance for one occurrence. Supply fresh inputs
// to rebuild its Binding for revalidation. Neither a project runner name nor a
// stored launch wrapper is authority for the fleet runner or its policy.
type FleetInputs struct {
	Submitted                    *fleetv1.FleetDimensions
	Provenance                   *fleetv1.FleetProvenance
	Prior                        []*fleetv1.FleetFeedback
	Selection                    fleet.Selection
	RequestID                    string
	Origin                       *fleetv1.FleetMachine
	Runner, Capabilities, Policy *fleetv1.FleetComponent
}

func (in FleetInputs) key(kind fleetv1.FleetWorkKind, id string) *fleetv1.FleetWorkKey {
	return &fleetv1.FleetWorkKey{Repository: in.Selection.Repository, Kind: kind, WorkId: id}
}

func (in FleetInputs) binding(kind fleetv1.FleetWorkKind, id string, arrived time.Time, argv []string) fleet.Binding {
	return fleet.Binding{Submitted: in.Submitted, Provenance: in.Provenance, Prior: in.Prior,
		Selection: in.Selection, RequestID: in.RequestID, Arrived: arrived,
		Keys: []*fleetv1.FleetWorkKey{in.key(kind, id)}, Argv: argv, Origin: in.Origin,
		Runner: in.Runner, Capabilities: in.Capabilities, Policy: in.Policy}
}

// Gate takes a gate run ID, not the reusable definition name. Keep its existing
// resource floors; an unrepresentable GPU fraction must never be rounded.
func (in FleetInputs) Gate(id string, arrived time.Time, gate store.EpicGate) (fleet.Binding, error) {
	defined, err := checkEpicGates([]*v1.EpicGate{epicGateMessage(gate)})
	if err != nil || gate.Agent != "" {
		return fleet.Binding{}, errors.New("invalid fleet argv gate")
	}
	start := defined[0].Starting
	if start.GPU >= math.MaxInt64 || math.Trunc(start.GPU) != start.GPU {
		return fleet.Binding{}, errors.New("gate requires an unrepresentable GPU count")
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, id, arrived, gate.Argv)
	if start.Cores != 0 {
		binding.Minimum.CPUCores = &start.Cores
	}
	if start.MemBytes != 0 {
		binding.Minimum.RAMBytes = &start.MemBytes
	}
	if start.GPU != 0 {
		count := int64(start.GPU)
		binding.Minimum.GPUCount = &count
	}
	if start.VRAMBytes != 0 {
		binding.Minimum.VRAMBytes = &start.VRAMBytes
	}
	return binding, nil
}

// Evidence binds a direct capture from the evidence run's stored specification.
func (in FleetInputs) Evidence(run store.EvidenceRun) (fleet.Binding, error) {
	if run.Revision != in.Selection.CodeCommit || run.Capture != "" || len(run.Spec.Capture) == 0 {
		return fleet.Binding{}, errors.New("missing direct capture or mismatched evidence revision")
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, run.ID, run.Created, run.Spec.Capture)
	binding.Files = run.Spec.Artifacts
	return binding, nil
}

// Capture binds the persisted occurrence and the briefs the actual invocation answers.
func (in FleetInputs) Capture(row store.Capture, args CaptureArgs) (fleet.Binding, error) {
	sameInput := row.Repository == in.Selection.Repository && row.Commit == in.Selection.CodeCommit
	if !sameInput || args.Commit != row.Commit || !slices.Equal(row.Argv, args.Argv) ||
		!slices.Equal(row.Briefs, args.Briefs) || !slices.Equal(row.Files, args.Files) {
		return fleet.Binding{}, errors.New("capture occurrence and invocation disagree")
	}
	if args.Estimate != nil {
		if in.Submitted != nil && !proto.Equal(args.Estimate, in.Submitted) {
			return fleet.Binding{}, errors.New("capture estimates disagree")
		}
		in.Submitted = args.Estimate
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, row.ID, row.Created, row.Argv)
	binding.Files = row.Files
	for _, id := range row.Briefs {
		binding.Keys = append(binding.Keys, in.key(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, id))
	}
	return binding, nil
}

// Reproduction records a new occurrence, never a replay under the original key.
func (in FleetInputs) Reproduction(check store.NodeCheck, original store.EvidenceRun) (fleet.Binding, error) {
	if check.Revision != in.Selection.CodeCommit || check.Epic != original.Epic {
		return fleet.Binding{}, errors.New("mismatched reproduction revision or epic")
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION, check.ID, check.Created, check.Argv)
	binding.Reproduces = in.key(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, original.ID)
	return binding, nil
}

// Command uses the actual queued argv, never Run's environment prefix.
func (in FleetInputs) Command(row store.CommandRun) (fleet.Binding, error) {
	if row.ID <= 0 || row.Repository != in.Selection.Repository {
		return fleet.Binding{}, errors.New("invalid command occurrence or repository")
	}
	id := strconv.FormatInt(row.ID, 10)
	return in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, id, row.Created, row.Argv), nil
}

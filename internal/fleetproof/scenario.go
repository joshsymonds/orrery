package fleetproof

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Program maps exercise roles to installed workload IDs. There are no project,
// host, command or transport choices here. Repeat measures Compatible again.
type Program struct {
	Oracle, SourceGate, Strict, Suite, Relocation        string
	Check, CheckChanged, Command                         string
	Compatible, Exclusive, Progress, Stall, Loss, Repeat string
}

// ErrConflict prevents a second writer, including after ambiguous completion.
var ErrConflict = errors.New("exercise key already claimed or changed")

// ErrScenario indicates invalid or unpinned private inputs.
var ErrScenario = errors.New("invalid fleet exercise scenario or changed pins")

// ValidExercise accepts references only, never extension fields or paths.
func ValidExercise(req *v1.ExerciseFleetRequest) bool {
	ref := req.GetScenario()
	return ref.GetVersion() == Version && opaque(ref.ScenarioId) && opaque(req.ExerciseId) &&
		len(ref.ProtoReflect().GetUnknown()) == 0 && len(req.ProtoReflect().GetUnknown()) == 0
}

func opaque(id string) bool {
	return regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`).MatchString(id)
}

// InvocationDigest hashes a length-delimited argv using the v1 request wire
// encoding with no other fields set. No shell joining or path normalization.
func InvocationDigest(argv []string) (string, error) {
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(&fv.FleetRequest{Argv: argv})
	if err != nil {
		return "", ErrScenario
	}
	return fingerprint(data), nil
}

func fingerprint(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func digestOK(value string) bool {
	data, err := hex.DecodeString(value)
	return err == nil && len(data) == sha256.Size && hex.EncodeToString(data) == value
}

type job struct {
	Occurrence
	binding   fleet.Binding
	request   *fv.FleetRequest
	profile   *v1.ProofProfile
	history   *v1.ProofHistory
	uncertain bool
}

func (d *Runner) prepare(ctx context.Context, req *v1.ExerciseFleetRequest, scenario Scenario) (*exerciseRun, error) {
	current, err := d.Deployment.Current(ctx, req.Scenario)
	if err != nil || !proto.Equal(req.Scenario, scenario.Ref) || !proto.Equal(current, scenario.Tuple) ||
		!pinnedDeployment(current) {
		return nil, ErrScenario
	}
	run := &exerciseRun{
		Runner: d,
		jobs:   make(map[string]*job),
		seen:   make(map[string]*v1.ProofObservation),
		evidence: &v1.FleetExercise{
			Version:    Version,
			ExerciseId: req.ExerciseId,
			ReceiptId:  req.ExerciseId,
			Scenario:   proto.CloneOf(req.Scenario),
			Exercised:  proto.CloneOf(current),
			Provenance: d.Provenance,
		},
	}
	requests := make(map[string]bool)
	for _, profile := range current.Profiles {
		id := profile.GetWorkloadId()
		binding := scenario.Bindings[id]
		if !opaque(id) || run.jobs[id] != nil || requests[binding.RequestID] || !opaque(binding.RequestID) {
			return nil, ErrScenario
		}
		work := &job{Occurrence: Occurrence{ExerciseID: req.ExerciseId, WorkloadID: id, RequestID: binding.RequestID},
			binding: binding, profile: profile}
		if bindErr := work.bind(ctx, d.Binder); bindErr != nil {
			return nil, bindErr
		}
		requests[binding.RequestID] = true
		run.jobs[id] = work
		run.order = append(run.order, work)
	}
	if len(run.jobs) != len(scenario.Bindings) || !run.matchesProgram() || !run.uniqueKeys() {
		return nil, ErrScenario
	}
	return run, nil
}

func (work *job) bind(ctx context.Context, binder fleet.Binder) error {
	request, err := binder.Bind(ctx, work.binding)
	if err != nil || request.GetRequestId() != work.RequestID || !proto.Equal(request.Pins, work.profile.Pins) ||
		!slices.Equal(request.Argv, work.binding.Argv) || len(request.Keys) == 0 || !work.declared(request.Pins) {
		return ErrScenario
	}
	digest, err := InvocationDigest(request.Argv)
	if err != nil || digest != work.profile.InvocationSha256 || !digestOK(work.profile.WorktreeSha256) ||
		!digestOK(work.profile.InputSha256) || (work.profile.GetSiteBound() && !request.OriginOnly) {
		return ErrScenario
	}
	work.request = proto.CloneOf(request)
	return nil
}

func (work *job) declared(pins *fv.FleetPins) bool {
	selection := work.binding.Selection
	return pins.GetDeclarationVersion() == fleet.Version && pins.Declaration != nil &&
		(pins.Source == fv.FleetSource_FLEET_SOURCE_PROJECT || pins.Source == fv.FleetSource_FLEET_SOURCE_INSTALLED) &&
		pins.Source == selection.RequiredSource && pins.Profile != "" && pins.Profile == selection.RequiredProfile &&
		pins.CodeRevision.GetCommit() == selection.CodeCommit && digestOK(pins.LockSha256)
}

func (run *exerciseRun) matchesProgram() bool {
	program := run.Program
	groups := [][]string{{program.Oracle, program.SourceGate}, {program.Strict, program.Suite, program.Relocation},
		{program.Check, program.CheckChanged}, {program.Command}}
	seen := make(map[string]bool)
	projects, slots, repositories := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	for _, group := range groups {
		first := run.jobs[group[0]]
		if first == nil || !groupMatches(group, run.jobs, seen, first) {
			return false
		}
		projects[first.profile.ProjectId] = true
		slots[first.profile.Slot] = true
		repositories[first.binding.Selection.Repository] = true
	}
	if len(projects) != len(groups) || len(slots) != len(groups) || len(repositories) != len(groups) {
		return false
	}
	for _, id := range []string{program.Compatible, program.Exclusive, program.Progress, program.Stall, program.Loss, program.Repeat} {
		work := run.jobs[id]
		if work == nil || seen[id] || !slices.ContainsFunc(groups, func(group []string) bool {
			return sameProject(work, run.jobs[group[0]])
		}) {
			return false
		}
		seen[id] = true
	}
	return len(seen) == len(run.jobs) && run.roleRequirements()
}

func groupMatches(group []string, jobs map[string]*job, seen map[string]bool, first *job) bool {
	if !opaque(first.profile.ProjectId) || !opaque(first.profile.Slot) || first.binding.Selection.Repository == "" {
		return false
	}
	for _, id := range group {
		if seen[id] || !sameProject(jobs[id], first) {
			return false
		}
		seen[id] = true
	}
	return true
}

func sameProject(left, right *job) bool {
	return left != nil && left.profile.ProjectId == right.profile.ProjectId &&
		left.profile.Slot == right.profile.Slot &&
		left.binding.Selection.Repository == right.binding.Selection.Repository &&
		proto.Equal(left.request.Pins.Declaration, right.request.Pins.Declaration)
}

func (run *exerciseRun) roleRequirements() bool {
	program := run.Program
	for _, id := range []string{program.SourceGate, program.Suite, program.Check, program.CheckChanged} {
		if run.jobs[id].request.Keys[0].GetKind() != fv.FleetWorkKind_FLEET_WORK_KIND_GATE {
			return false
		}
	}
	oracle := run.jobs[program.Oracle].profile
	exclusive := run.jobs[program.Exclusive].profile
	stall := run.jobs[program.Stall].profile
	first, repeat := run.jobs[program.Compatible], run.jobs[program.Repeat]
	return run.jobs[program.Command].request.Keys[0].GetKind() == fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND &&
		oracle.DeviceFamily != "" && oracle.Icd != "" && digestOK(oracle.ForkSha256) &&
		(exclusive.GetExclusiveHost() || len(exclusive.ExclusiveResources) > 0) &&
		run.jobs[program.Relocation].profile.GetSiteBound() && stall.GetDisposable() && stall.GetDumpPermitted() &&
		run.jobs[program.Loss].profile.GetDisposable() && !run.jobs[program.Loss].request.OriginOnly &&
		sameMeasurement(first, repeat)
}

func sameMeasurement(first, repeat *job) bool {
	return sameProject(first, repeat) && proto.Equal(first.request.Pins, repeat.request.Pins) &&
		first.profile.InvocationSha256 == repeat.profile.InvocationSha256 && first.profile.InputSha256 == repeat.profile.InputSha256
}

func pinnedDeployment(current *v1.ProofTuple) bool {
	if !digestOK(current.GetScenarioSha256()) || len(current.Releases) == 0 || !pinnedComponent(current.Installation) ||
		!pinnedComponent(current.Deployment) {
		return false
	}
	for _, release := range current.Releases {
		if release.GetChangeId() == "" || release.DeliveredCommit == "" || release.DeployedCommit == "" ||
			!pinnedComponent(release.Release) {
			return false
		}
	}
	return true
}

func pinnedComponent(component *fv.FleetComponent) bool {
	return component.GetVersion() != "" && digestOK(component.Sha256)
}

func (run *exerciseRun) uniqueKeys() bool {
	type identity struct {
		repo, work string
		kind       fv.FleetWorkKind
	}
	seen := make(map[identity]bool)
	for _, job := range run.order {
		for _, key := range job.request.Keys {
			if key.GetWorkId() == "" || key.Repository != job.binding.Selection.Repository {
				return false
			}
			item := identity{key.Repository, key.WorkId, key.Kind}
			if seen[item] {
				return false
			}
			seen[item] = true
		}
	}
	return true
}

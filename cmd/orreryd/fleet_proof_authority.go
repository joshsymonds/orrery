package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofInputs are live, controller-private service reads. None may consult
// request headers, the exercise program or the publication directory.
type ProofInputs struct {
	Session   func(context.Context, enginehost.ProofProcess) (OperatorSession, error)
	Installed func(context.Context) (ProofGeneration, error)
	Safety    func(context.Context, fleetproof.Occurrence, string) (ProofSafety, error)
}

// OperatorSession is a cut of authenticated local sessions and work scopes.
// Detached includes processes whose original parents are no longer visible.
type OperatorSession struct {
	Controller, ID string
	Operator       enginehost.ProofProcess
	Lineage        []enginehost.ProofProcess
	Steps          map[string]enginehost.ProofProcess
	Detached       []enginehost.ProofProcess
	Complete       bool
	Freshness      fleet.Freshness
}

// ProofGeneration comes from deployment custody. The digests are independent
// of the files being opened. Changes and workloads are in installation order.
type ProofGeneration struct {
	Generation                                       uint64
	PlansSHA256, KeySHA256, Commit, DescriptorSHA256 string
	Changes                                          []store.FleetRelease
	Workloads                                        []ProofMeasurement
	Freshness                                        fleet.Freshness
}

// ProofMeasurement binds an independently measured checkout to its ordinary request.
type ProofMeasurement struct {
	ScenarioID, ExerciseID, WorkloadID, Slot, ProjectID string
	WorktreeSHA256, InputSHA256, ApprovalSHA256         string
	Disposable                                          bool
	Request                                             *fv.FleetRequest
}

// ProofSafety joins the live price and permissions for one exact occurrence.
type ProofSafety struct {
	Generation               uint64
	Occurrence               fleetproof.Occurrence
	RequestSHA256            string
	GameFree, LossAuthorized bool
	HourlyUSD                float64
	Freshness                fleet.Freshness
}

type privateProgram struct {
	ScenarioID string            `json:"scenarioId"`
	ExerciseID string            `json:"exerciseId"`
	Program    privateRoles      `json:"program"`
	Requests   map[string]string `json:"requests"`
}

// Keep the on-disk spelling local to the private installation. Conversion
// to fleetproof.Program checks that every role is represented.
type privateRoles struct {
	Oracle       string `json:"oracle"`
	SourceGate   string `json:"sourceGate"`
	Strict       string `json:"strict"`
	Suite        string `json:"suite"`
	Relocation   string `json:"relocation"`
	Check        string `json:"check"`
	CheckChanged string `json:"checkChanged"`
	Command      string `json:"command"`
	Compatible   string `json:"compatible"`
	Exclusive    string `json:"exclusive"`
	Progress     string `json:"progress"`
	Stall        string `json:"stall"`
	Loss         string `json:"loss"`
	Repeat       string `json:"repeat"`
}

type proofAuthority struct {
	state      ControllerState
	inputs     ProofInputs
	reader     releaseReader
	release    func(context.Context) (fleetinstall.RuntimeRelease, error)
	approval   func(context.Context, *fv.FleetRequest) (approvedOccurrence, error)
	generation string
}

func (a *proofAuthority) fresh(f fleet.Freshness) bool {
	now := a.state.Clock.Now()
	return f.Authenticated && !f.ObservedAt.IsZero() && !now.Before(f.ObservedAt) && now.Before(f.ValidUntil)
}

func (session OperatorSession) matches(chain []enginehost.ProofProcess) bool {
	return session.Complete && session.ID != "" && session.Operator == chain[0] && slices.Equal(session.Lineage, chain)
}

func (a *proofAuthority) access(
	ctx context.Context,
	chain []enginehost.ProofProcess,
	grants []store.GrantRow,
) (enginehost.ProofAccess, error) {
	var denied enginehost.ProofAccess
	if len(chain) == 0 || chain[0].Start <= 0 || chain[0].PID <= 0 {
		return denied, fleetproof.ErrUnavailable
	}
	session, err := a.inputs.Session(ctx, chain[0])
	if err != nil || session.Controller != a.state.Controller || !session.matches(chain) ||
		!a.fresh(session.Freshness) {
		return denied, fleetproof.ErrUnavailable
	}
	if !a.outsideWork(ctx, chain, session) {
		return denied, fleetproof.ErrUnavailable
	}
	current, err := a.state.Store.Grants(ctx)
	if err != nil || !reflect.DeepEqual(current, grants) || !a.fresh(session.Freshness) || ctx.Err() != nil {
		return denied, fleetproof.ErrUnavailable
	}
	if !a.sessionUnchanged(ctx, session) {
		return denied, fleetproof.ErrUnavailable
	}
	return enginehost.ProofAccess{Operator: session.Operator, Complete: true}, nil
}

func (a *proofAuthority) sessionUnchanged(ctx context.Context, session OperatorSession) bool {
	after, err := a.inputs.Session(ctx, session.Operator)
	if err != nil || !a.fresh(after.Freshness) || ctx.Err() != nil {
		return false
	}
	after.Freshness = session.Freshness
	return reflect.DeepEqual(session, after)
}

func (a *proofAuthority) outsideWork(
	ctx context.Context,
	chain []enginehost.ProofProcess,
	session OperatorSession,
) bool {
	outside := func(process enginehost.ProofProcess) bool {
		return process.PID > 0 && process.Start > 0 &&
			!slices.ContainsFunc(chain, func(parent enginehost.ProofProcess) bool { return parent.PID == process.PID })
	}
	steps, err := a.state.Store.OpenSteps(ctx)
	if err != nil {
		return false
	}
	for _, step := range steps {
		if (step.Host == "" || step.Host == a.state.Controller) && !outside(session.Steps[step.ID]) {
			return false
		}
	}
	for _, process := range session.Steps {
		if !outside(process) {
			return false
		}
	}
	for _, process := range session.Detached {
		if !outside(process) {
			return false
		}
	}
	return a.outsideHolders(outside)
}

func (a *proofAuthority) outsideHolders(outside func(enginehost.ProofProcess) bool) bool {
	root := filepath.Join(a.state.StateDir, "holders")
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			return false
		}
		ids, err := holder.ReadPids(filepath.Join(root, entry.Name()))
		if err != nil {
			return false
		}
		parent, err := strconv.ParseInt(ids.HolderStart, 10, 64)
		if err != nil || !outside(enginehost.ProofProcess{PID: ids.Holder, Start: parent}) {
			return false
		}
		child, err := strconv.ParseInt(ids.ChildStart, 10, 64)
		if err != nil || !outside(enginehost.ProofProcess{PID: ids.Child, Start: child}) {
			return false
		}
	}
	return true
}

func proofHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Fingerprint the complete installation values using the same JSON encoding
// as fleetinstall policy components. Only the digest leaves this boundary.
func proofFingerprint(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fleetproof.ErrUnavailable
	}
	return proofHash(data), nil
}

func (generation ProofGeneration) complete() bool {
	return generation.Generation != 0 && len(generation.Changes) > 0 && len(generation.Workloads) > 0 &&
		len(generation.Commit) == 40 &&
		len(generation.DescriptorSHA256) == 64
}

// Require canonical bytes so duplicate keys, extensions and trailing data
// cannot make two readers interpret the approved program differently.
func (a *proofAuthority) load(ctx context.Context) (ProofGeneration, []privateProgram, [32]byte, error) {
	var key [32]byte
	var plans []privateProgram
	generation, err := a.inputs.Installed(ctx)
	if err != nil || !a.fresh(generation.Freshness) || !generation.complete() || ctx.Err() != nil {
		return generation, nil, key, fleetproof.ErrUnavailable
	}
	generation.Freshness = fleet.Freshness{}
	fingerprint, err := proofFingerprint(generation)
	if err != nil || (a.generation != "" && a.generation != fingerprint) {
		return generation, nil, key, fleetproof.ErrUnavailable
	}
	root := filepath.Join(a.state.StateDir, "fleet-authority")
	plans, err = readPrograms(root, generation.PlansSHA256)
	if err != nil {
		return generation, nil, key, err
	}
	secret, err := immutableProofFile(root, "proof-alias.key", generation.KeySHA256)
	if err != nil || len(secret) != len(key) {
		return generation, nil, key, fleetproof.ErrUnavailable
	}
	copy(key[:], secret)
	if key == [32]byte{} {
		return generation, nil, key, fleetproof.ErrUnavailable
	}
	if a.generation == "" {
		a.generation = fingerprint
	}
	return generation, plans, key, nil
}

func readPrograms(root, digest string) ([]privateProgram, error) {
	var plans []privateProgram
	data, err := immutableProofFile(root, "proof-plans.json", digest)
	if err != nil || json.Unmarshal(data, &plans) != nil || len(plans) == 0 {
		return nil, fleetproof.ErrUnavailable
	}
	canonical, err := json.Marshal(plans)
	if err != nil || !bytes.Equal(canonical, data) {
		return nil, fleetproof.ErrUnavailable
	}
	return plans, nil
}

func immutableProofFile(root, name, digest string) ([]byte, error) {
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	dir, err := os.OpenFile(filepath.Clean(root), flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, fleetproof.ErrUnavailable
	}
	defer dir.Close()
	if !privateMode(dir, os.ModeDir|0700) {
		return nil, fleetproof.ErrUnavailable
	}
	fd, err := unix.Openat(int(dir.Fd()), name, flags, 0)
	if err != nil {
		return nil, fleetproof.ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if !privateMode(file, 0400) {
		return nil, fleetproof.ErrUnavailable
	}
	data, err := io.ReadAll(file)
	if err != nil || proofHash(data) != digest || !privateMode(file, 0400) {
		return nil, fleetproof.ErrUnavailable
	}
	return data, nil
}

func privateMode(file *os.File, mode os.FileMode) bool {
	info, err := file.Stat()
	if err != nil || info.Mode() != mode {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}

func (in ProofInputs) available(state ControllerState) bool {
	return in.Session != nil && in.Installed != nil && in.Safety != nil && state.Store != nil &&
		state.Controller != "" &&
		!fleetinstall.Missing(state.Clock)
}

func (in ProofInputs) bind(
	ctx context.Context,
	state ControllerState,
	services InstalledServices,
	ports *ProofServicePorts,
) error {
	if !in.available(state) || services.Work.Store != state.Store || services.Work.Origin == nil ||
		services.Records.Approval == nil ||
		services.Runtime.Release == nil || services.Runtime.Deployment == nil || services.Records.Agreements == nil ||
		services.Records.Catalog == nil {
		return fleetproof.ErrUnavailable
	}
	services.Work.Deployment = services.deployment
	authority := &proofAuthority{
		state:    state,
		inputs:   in,
		release:  services.Runtime.Release,
		reader:   releaseReader{ReleasePolicy: services.Work, runtime: services.verify},
		approval: services.Records.Approval,
	}
	return authority.install(ctx, ports)
}

func (a *proofAuthority) install(ctx context.Context, ports *ProofServicePorts) error {
	generation, programs, key, err := a.load(ctx)
	if err != nil {
		return err
	}
	tuples := map[string]*v1.ProofTuple{}
	seen := map[string]bool{}
	ids := map[string]bool{}
	plans := make([]enginehost.ProofPlan, 0, len(programs))
	for _, program := range programs {
		ref := &v1.FleetScenarioRef{Version: fleetproof.Version, ScenarioId: program.ScenarioID}
		if !fleetproof.ValidExercise(&v1.ExerciseFleetRequest{Scenario: ref, ExerciseId: program.ExerciseID}) ||
			seen[program.ExerciseID] || len(program.Requests) == 0 {
			return fleetproof.ErrUnavailable
		}
		seen[program.ExerciseID] = true
		scenario, err := a.scenario(ctx, generation, ref, program.ExerciseID)
		if err != nil || len(scenario.Bindings) != len(program.Requests) {
			return fleetproof.ErrUnavailable
		}
		if prior := tuples[program.ScenarioID]; prior != nil && !proto.Equal(prior, scenario.Tuple) {
			return fleetproof.ErrUnavailable
		}
		tuples[program.ScenarioID] = scenario.Tuple
		if !program.reserve(ids, scenario.Bindings) {
			return fleetproof.ErrUnavailable
		}
		plans = append(
			plans,
			enginehost.ProofPlan{
				ExerciseID: program.ExerciseID,
				Program:    fleetproof.Program(program.Program),
				Scenario:   scenario,
			},
		)
	}
	if len(ids) != len(generation.Workloads) {
		return fleetproof.ErrUnavailable
	}
	if _, _, _, err = a.load(ctx); err != nil {
		return err
	}
	ports.Plans, ports.AliasKey, ports.Access, ports.Deployment, ports.Approve = snapshotPlans(
		plans,
	), key, a.access, a, a.approve
	return nil
}

func (program privateProgram) reserve(ids map[string]bool, bindings map[string]fleet.Binding) bool {
	for name, binding := range bindings {
		if ids[binding.RequestID] || program.Requests[name] != binding.RequestID {
			return false
		}
		ids[binding.RequestID] = true
	}
	return true
}

func (a *proofAuthority) Current(ctx context.Context, ref *v1.FleetScenarioRef) (*v1.ProofTuple, error) {
	generation, programs, _, err := a.load(ctx)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(
		programs,
		func(program privateProgram) bool { return program.ScenarioID == ref.GetScenarioId() },
	)
	if index < 0 {
		return nil, fleetproof.ErrUnavailable
	}
	scenario, err := a.scenario(ctx, generation, ref, programs[index].ExerciseID)
	if err != nil {
		return nil, err
	}
	if _, _, _, err = a.load(ctx); err != nil {
		return nil, err
	}
	return scenario.Tuple, nil
}

func (a *proofAuthority) scenario(
	ctx context.Context,
	generation ProofGeneration,
	ref *v1.FleetScenarioRef,
	exercise string,
) (fleetproof.Scenario, error) {
	var empty fleetproof.Scenario
	if ref.GetVersion() != fleetproof.Version || ref.ScenarioId == "" || len(ref.ProtoReflect().GetUnknown()) != 0 {
		return empty, fleetproof.ErrUnavailable
	}
	tuple, err := a.deployment(ctx, generation)
	if err != nil {
		return empty, err
	}
	bindings := map[string]fleet.Binding{}
	for _, measurement := range generation.Workloads {
		if measurement.ScenarioID != ref.ScenarioId || measurement.ExerciseID != exercise {
			continue
		}
		if !measurement.complete() || bindings[measurement.WorkloadID].RequestID != "" {
			return empty, fleetproof.ErrUnavailable
		}
		work, err := a.resolve(ctx, measurement, measurement.Request)
		if err != nil {
			return empty, err
		}
		profile, err := measuredProfile(measurement, work)
		if err != nil {
			return empty, err
		}
		tuple.Profiles = append(tuple.Profiles, profile)
		bindings[measurement.WorkloadID] = work.Binding
	}
	if len(bindings) == 0 {
		return empty, fleetproof.ErrUnavailable
	}
	return fleetproof.Scenario{Ref: proto.CloneOf(ref), Tuple: tuple, Bindings: bindings}, nil
}

func (a *proofAuthority) deployment(ctx context.Context, generation ProofGeneration) (*v1.ProofTuple, error) {
	release, err := a.release(ctx)
	if err != nil || release.Commit != generation.Commit || release.DescriptorSHA256 != generation.DescriptorSHA256 {
		return nil, fleetproof.ErrUnavailable
	}
	runtime, err := a.reader.runtime(ctx, generation.Commit)
	if err != nil || runtime.Commit != generation.Commit || runtime.Pins.Helper == nil || runtime.Pins.Runner == nil {
		return nil, fleetproof.ErrUnavailable
	}
	pins, err := proofFingerprint(runtime.Pins)
	if err != nil {
		return nil, fleetproof.ErrUnavailable
	}
	tuple := &v1.ProofTuple{
		Installation: &fv.FleetComponent{Version: generation.Commit, Sha256: pins},
		Deployment: &fv.FleetComponent{
			Version: strconv.FormatUint(generation.Generation, 10),
			Sha256:  generation.DescriptorSHA256,
		},
		ScenarioSha256: generation.PlansSHA256,
	}
	changes := map[string]bool{}
	for _, pin := range generation.Changes {
		if changes[pin.Change] || a.state.Store.VerifyFleetRelease(ctx, pin) != nil {
			return nil, fleetproof.ErrUnavailable
		}
		changes[pin.Change] = true
		digest, err := proofFingerprint(pin)
		if err != nil {
			return nil, fleetproof.ErrUnavailable
		}
		tuple.Releases = append(
			tuple.Releases,
			&v1.ProofRelease{ChangeId: pin.Change, DeliveredCommit: pin.Commit, DeployedCommit: generation.Commit,
				Release: &fv.FleetComponent{Version: pin.Commit, Sha256: digest}},
		)
	}
	return tuple, nil
}

func (measurement ProofMeasurement) complete() bool {
	return measurement.WorkloadID != "" && measurement.ProjectID != "" && measurement.Slot != "" &&
		len(measurement.WorktreeSHA256) == 64 &&
		len(measurement.InputSHA256) == 64
}

func dumpAllowed(mode fleet.Delivery) bool {
	return mode == fleet.DeliveryLocal || mode == fleet.DeliveryReturn
}

func measuredProfile(measurement ProofMeasurement, work fleetinstall.Work) (*v1.ProofProfile, error) {
	digest, err := fleetproof.InvocationDigest(work.Request.Argv)
	if err != nil {
		return nil, fleetproof.ErrUnavailable
	}
	profileSpec := work.Profile
	caps := profileSpec.Capabilities
	profile := &v1.ProofProfile{
		WorkloadId:         measurement.WorkloadID,
		Slot:               measurement.Slot,
		ProjectId:          measurement.ProjectID,
		Pins:               proto.CloneOf(work.Request.Pins),
		InvocationSha256:   digest,
		WorktreeSha256:     measurement.WorktreeSHA256,
		InputSha256:        measurement.InputSHA256,
		Platform:           caps.Platform,
		Tools:              slices.Clone(caps.Tools),
		CacheScope:         string(profileSpec.Toolchain.Cache),
		DeviceFamily:       caps.GPU,
		Icd:                caps.ICD,
		ExclusiveResources: slices.Clone(profileSpec.Exclusive.Resources),
		ExclusiveHost:      proto.Bool(profileSpec.Exclusive.Host),
		SiteBound:          proto.Bool(len(profileSpec.Inputs.SiteBound) > 0),
		Disposable:         proto.Bool(measurement.Disposable),
		DumpPermitted: proto.Bool(
			dumpAllowed(profileSpec.Outputs.Dump) && dumpAllowed(work.Rule.Limits.Outputs.Dump) &&
				dumpAllowed(work.Scope.Outputs.Dump),
		),
	}
	if work.Request.Minimum != nil && work.Request.Minimum.VramBytes != nil {
		profile.RequiredHeapBytes = proto.Int64(work.Request.Minimum.GetVramBytes())
	}
	if caps.Fork != "" {
		profile.ForkSha256 = proofHash([]byte(caps.Fork))
	}
	return profile, nil
}

// Resolve from the protected ordinary occurrence even before history exists.
// The driver may stamp arrival. Every other field remains pinned.
func (a *proofAuthority) resolve(
	ctx context.Context,
	measurement ProofMeasurement,
	req *fv.FleetRequest,
) (fleetinstall.Work, error) {
	var empty fleetinstall.Work
	if req.GetRequestId() == "" || measurement.Request == nil || req.Pins == nil || len(req.Keys) == 0 ||
		!req.Arrived.IsValid() {
		return empty, fleetproof.ErrUnavailable
	}
	expected := proto.CloneOf(measurement.Request)
	expected.Arrived = req.Arrived
	if !proto.Equal(expected, req) {
		return empty, fleetproof.ErrUnavailable
	}
	approved, err := a.approval(ctx, proto.CloneOf(measurement.Request))
	if err != nil {
		return empty, fleetproof.ErrUnavailable
	}
	digest, err := proofFingerprint(approved.Occurrence)
	if err != nil || digest != measurement.ApprovalSHA256 {
		return empty, fleetproof.ErrUnavailable
	}
	origin, err := a.reader.read(ctx, approved.Checkout.Host, req.Keys[0].GetRepository())
	if err != nil {
		return empty, fleetproof.ErrUnavailable
	}
	job := occurrenceJob(req, approved.Occurrence, origin)
	work, err := origin.deployment.Resolve(ctx, origin.Authority, job, origin.git, req)
	if err != nil || work.Rule.Profile == "" {
		return empty, fleetproof.ErrUnavailable
	}
	return work, nil
}

func (a *proofAuthority) approve(
	ctx context.Context,
	key fleetproof.Occurrence,
	req *fv.FleetRequest,
) (enginehost.ProofApproval, error) {
	var denied enginehost.ProofApproval
	generation, programs, _, err := a.load(ctx)
	if err != nil || key.RequestID == "" || key.RequestID != req.GetRequestId() {
		return denied, fleetproof.ErrUnavailable
	}
	measurement, ok := generation.measurement(programs, key)
	if !ok {
		return denied, fleetproof.ErrUnavailable
	}
	if _, err = a.resolve(ctx, measurement, req); err != nil {
		return denied, err
	}
	if _, err = a.deployment(ctx, generation); err != nil {
		return denied, err
	}
	digest, err := fleetinstall.RequestSHA256(req)
	if err != nil {
		return denied, fleetproof.ErrUnavailable
	}
	safety, err := a.inputs.Safety(ctx, key, digest)
	if err != nil || !safety.valid(generation.Generation, key, digest) {
		return denied, fleetproof.ErrUnavailable
	}
	if _, _, _, err = a.load(ctx); err != nil || !a.fresh(safety.Freshness) {
		return denied, fleetproof.ErrUnavailable
	}
	return enginehost.ProofApproval{
		Freshness:      safety.Freshness,
		GameFree:       true,
		LossAuthorized: true,
		PolicyApproved: true,
		HourlyUSD:      &safety.HourlyUSD,
	}, nil
}

func (safety ProofSafety) valid(generation uint64, key fleetproof.Occurrence, digest string) bool {
	return safety.Generation == generation && safety.Occurrence == key && safety.RequestSHA256 == digest &&
		safety.GameFree &&
		safety.LossAuthorized &&
		safety.HourlyUSD > 0 &&
		!math.IsInf(safety.HourlyUSD, 0)
}

func (generation ProofGeneration) measurement(
	programs []privateProgram,
	key fleetproof.Occurrence,
) (ProofMeasurement, bool) {
	var scenario string
	for _, program := range programs {
		if program.ExerciseID == key.ExerciseID && program.Requests[key.WorkloadID] == key.RequestID {
			scenario = program.ScenarioID
		}
	}
	if scenario == "" {
		return ProofMeasurement{}, false
	}
	index := slices.IndexFunc(
		generation.Workloads,
		func(measurement ProofMeasurement) bool {
			return measurement.ScenarioID == scenario && measurement.ExerciseID == key.ExerciseID &&
				measurement.WorkloadID == key.WorkloadID
		},
	)
	if index < 0 {
		return ProofMeasurement{}, false
	}
	return generation.Workloads[index], true
}

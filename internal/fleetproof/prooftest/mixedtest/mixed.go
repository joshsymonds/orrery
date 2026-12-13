// Package mixedtest builds invented controller state for driver tests only.
package mixedtest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Mixed is private installation state shared by driver and RPC tests. No
// scenario binding contains observations or can answer admission questions.
type Mixed struct {
	Scenario fleetproof.Scenario
	Program  fleetproof.Program
	Request  *v1.ExerciseFleetRequest
	Requests map[string]*fv.FleetRequest
	Sealed   *v1.FleetExercise
}

// NewMixed expands the four project seed with distinct exercise occurrences.
func NewMixed(tb testing.TB) *Mixed {
	tb.Helper()
	seed := prooftest.FourSlots(tb)
	mix := &Mixed{
		Program: fleetproof.Program{
			Oracle:       seed.Exercised.Profiles[0].WorkloadId,
			SourceGate:   "source",
			Strict:       seed.Exercised.Profiles[1].WorkloadId,
			Suite:        "suite",
			Relocation:   "probe",
			Check:        "check",
			CheckChanged: "changed",
			Command:      seed.Exercised.Profiles[3].WorkloadId,
			Compatible:   "cpu",
			Exclusive:    "exclusive",
			Progress:     "progress",
			Stall:        "stall",
			Loss:         "loss",
			Repeat:       "again",
		},
		Request: &v1.ExerciseFleetRequest{ExerciseId: seed.ExerciseId, Scenario: seed.Scenario},
		Scenario: fleetproof.Scenario{
			Ref:      seed.Scenario,
			Tuple:    seed.Exercised,
			Bindings: make(map[string]fleet.Binding),
		},
		Requests: make(map[string]*fv.FleetRequest),
	}
	program := mix.Program
	groups := [][]string{
		{program.Oracle, program.SourceGate, program.Exclusive},
		{program.Strict, program.Suite, program.Relocation},
		{
			program.Check,
			program.CheckChanged,
			program.Compatible,
			program.Progress,
			program.Stall,
			program.Loss,
			program.Repeat,
		},
		{program.Command},
	}
	profiles := seed.Exercised.Profiles
	seed.Exercised.Profiles = nil
	for i, group := range groups {
		for _, id := range group {
			mix.add(tb, profiles[i].Slot, id)
		}
	}
	return mix
}

func (mix *Mixed) add(tb testing.TB, slot, id string) {
	tb.Helper()
	command := id
	if id == mix.Program.Repeat {
		command = mix.Program.Compatible
	}
	profile := prooftest.Declaration(slot, command)
	profile.WorkloadId = id
	profile.SiteBound = proto.Bool(id == mix.Program.Relocation)
	profile.Disposable = proto.Bool(id == mix.Program.Loss || id == mix.Program.Stall)
	profile.DumpPermitted = proto.Bool(id == mix.Program.Stall)
	if id == mix.Program.Exclusive {
		profile.ExclusiveResources = []string{prooftest.DeviceID}
	}
	kind := fv.FleetWorkKind_FLEET_WORK_KIND_GATE
	if id == mix.Program.Command {
		kind = fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	}
	pins := profile.Pins
	repo := "/private/" + slot
	binding := fleet.Binding{
		RequestID: "req-" + id,
		Argv:      []string{"existing-tool", command},
		Arrived:   prooftest.At(1).AsTime(),
		Selection: fleet.Selection{
			Repository:      repo,
			RequiredProfile: command,
			CodeCommit:      pins.CodeRevision.Commit,
			RequiredSource:  pins.Source,
		},
		Keys: []*fv.FleetWorkKey{{Repository: repo, Kind: kind, WorkId: "work-" + id}},
		Origin: &fv.FleetMachine{
			MachineId:   "origin",
			Incarnation: "one",
		},
		Policy:       pins.Policy,
		Runner:       pins.Runner,
		Capabilities: pins.Capabilities,
	}
	var err error
	profile.InvocationSha256, err = fleetproof.InvocationDigest(binding.Argv)
	if err != nil {
		tb.Fatal(err)
	}
	mix.Scenario.Tuple.Profiles = append(mix.Scenario.Tuple.Profiles, profile)
	mix.Scenario.Bindings[id] = binding
	mix.Requests[binding.RequestID] = &fv.FleetRequest{
		RequestId:  binding.RequestID,
		Keys:       binding.Keys,
		Arrived:    prooftest.At(1),
		Argv:       binding.Argv,
		Origin:     binding.Origin,
		OriginOnly: profile.GetSiteBound(),
		Pins:       pins,
		Minimum:    &fv.FleetDimensions{},
	}
}

// Runner provides an isolated intent directory and invented time and pins.
func (mix *Mixed) Runner(tb testing.TB) fleetproof.Runner {
	tb.Helper()
	dir := filepath.Join(tb.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		tb.Fatal(err)
	}
	state, err := os.OpenRoot(dir)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if closeErr := state.Close(); closeErr != nil {
			tb.Error(closeErr)
		}
	})
	return fleetproof.Runner{
		Operator:   mix,
		Deployment: mix,
		Binder:     mix,
		Sealer:     mix,
		State:      state,
		Program:    mix.Program,
		QueueID:    "common",
		Provenance: prooftest.Synthetic,
		Now:        func() time.Time { return prooftest.At(prooftest.DeviceAt).AsTime() },
		Next:       func(context.Context, string) (bool, error) { return false, nil },
		Redact: func(exercise *v1.FleetExercise) (*v1.FleetExercise, error) {
			for _, history := range exercise.Histories {
				for _, key := range history.Keys {
					key.Repository = prooftest.Digest(key.Repository)
				}
			}
			return exercise, nil
		},
	}
}

// Resolve supplies only installed references and bindings.
func (mix *Mixed) Resolve(context.Context, *v1.ExerciseFleetRequest) (fleetproof.Scenario, error) {
	return mix.Scenario, nil
}

// Current returns a fresh copy of invented installation facts.
func (mix *Mixed) Current(context.Context, *v1.FleetScenarioRef) (*v1.ProofTuple, error) {
	return proto.CloneOf(mix.Scenario.Tuple), nil
}

// Bind is a deterministic stand-in for local object resolution.
func (mix *Mixed) Bind(ctx context.Context, binding fleet.Binding) (*fv.FleetRequest, error) {
	if binding.Selection.CommonDir != "" {
		request, err := (fleet.LocalBinder{}).Bind(ctx, binding)
		if err != nil {
			return nil, fleetproof.ErrScenario
		}
		return request, nil
	}
	return proto.CloneOf(mix.Requests[binding.RequestID]), nil
}

// Revalidate compares the original occurrence including the literal invocation.
func (mix *Mixed) Revalidate(ctx context.Context, binding fleet.Binding, request *fv.FleetRequest) error {
	current, err := mix.Bind(ctx, binding)
	if err != nil || !proto.Equal(current, request) {
		return fleetproof.ErrScenario
	}
	return nil
}

// Seal records what was actually offered for publication.
func (mix *Mixed) Seal(_ context.Context, exercise *v1.FleetExercise) (fleetproof.Receipt, error) {
	mix.Sealed = proto.CloneOf(exercise)
	return fleetproof.Receipt{
		Ref: &v1.FleetReceiptRef{
			Version:   1,
			ReceiptId: exercise.ReceiptId,
			Sha256:    prooftest.Digest(exercise.ReceiptId),
		},
	}, nil
}

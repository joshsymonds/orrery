package enginehost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/mixedtest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type proofSessionKey struct{}

type proofBackend struct {
	mix                                         *mixedtest.Mixed
	lookups, submissions, probes, reads, losses atomic.Int32
	change                                      func(*ProofReadiness)
}

func (backend *proofBackend) Advertise() *fv.FleetFeatures {
	return &fv.FleetFeatures{ReaderVersions: []uint32{fleet.Version}, ExecutorVersions: []uint32{fleet.Version}}
}

func (*proofBackend) Negotiate(_ fleet.Peer, version uint32) fleet.Negotiation {
	return fleet.Negotiation{Readable: true, Executable: true, Version: version}
}

func (backend *proofBackend) Inspect(_ context.Context, work ProofWork) (ProofReadiness, error) {
	fresh := fleet.Freshness{Authenticated: true, ObservedAt: time.Unix(2, 0), ValidUntil: time.Unix(20, 0)}
	machine := work.Request.Origin
	chain := fleet.Toolchain{
		Entry:      "tool-a",
		Lock:       "lock-key",
		LockSHA256: work.Request.Pins.LockSha256,
		Cache:      fleet.CacheAttempt,
	}
	route := fleet.Route{Class: "studio", Name: "build"}
	local := fleet.Observation{
		Host:       "desk",
		Machine:    machine,
		Freshness:  fresh,
		Platform:   "linux",
		Tools:      []string{"tool-a"},
		Toolchains: []fleet.Toolchain{chain},
	}
	profile := fleet.Profile{
		Argv:      work.Binding.Argv,
		Routes:    []fleet.Route{route},
		Locality:  fleet.LocalityPortable,
		Toolchain: chain,
		Outputs: fleet.Outputs{
			Return: fleet.DeliveryDeny,
			Dump:   fleet.DeliveryDeny,
		},
		Capabilities: fleet.Capabilities{Platform: "linux", Tools: []string{"tool-a"}},
	}
	inventory := fleet.Inventory{
		Policy:    work.Request.Pins.Policy,
		OutputCap: profile.Outputs,
		Known:     fleet.Catalog{Platforms: []string{"linux"}, Tools: []string{"tool-a"}, Entries: []string{"tool-a"}},
		Hosts:     []fleet.Authority{{Name: "desk", OriginPC: true, Worker: true, Machine: machine}},
		Classes:   []fleet.Class{{Name: "studio", Hosts: []string{"desk"}, Reach: []string{"desk"}}},
		Routes: []fleet.Reach{
			{Origin: machine, Destination: machine, Route: route},
		},
		Facts: fleet.Facts{Origin: local, Machines: []fleet.Observation{local}},
	}
	most := 1
	facts := ProofReadiness{
		QueueID: "common",
		Peer:    fleet.Peer{Transport: protocol.FleetProtocolVersion, Features: backend.Advertise(), Freshness: fresh},
		Candidates: []fleet.Candidate{
			{Inventory: inventory, Profile: profile, Origin: machine, Destination: machine, Route: route},
		},
		GameFree:         true,
		PolicyApproved:   true,
		LossAuthorized:   true,
		BudgetAuthorized: true,
		HourlyUSD:        proto.Float64(0.25),
		Class: fleet.Class{
			Name:      "spot",
			Launcher:  "private",
			SpotOnly:  true,
			Most:      &most,
			BudgetUSD: proto.Float64(2),
		},
		Provider: fleet.Provider{
			Class:           "spot",
			Launcher:        "private",
			Freshness:       fresh,
			BudgetRemaining: proto.Float64(1),
		},
	}
	backend.declared(work, &facts.Candidates[0])
	if backend.change != nil && work.Occurrence.WorkloadID == backend.mix.Program.Command {
		backend.change(&facts)
	}
	return facts, nil
}

func (backend *proofBackend) Enqueue(ctx context.Context, work ProofWork) error {
	if caller, ok := ctx.Value(proofSessionKey{}).(ProofCaller); !ok || !caller.OutsideWork || !caller.LocalOperator {
		return errors.New("not operator")
	}
	backend.submissions.Add(1)
	if work.RelocationProbe && work.Occurrence.WorkloadID == backend.mix.Program.Relocation {
		backend.probes.Add(1)
	}
	return nil
}

func (backend *proofBackend) ReadFleetHistory(_ context.Context, id string) (fleet.History, error) {
	return fleet.History{Request: backend.mix.Requests[id]}, nil
}

func (backend *proofBackend) InterruptIf(
	context.Context,
	fleetproof.Intervention,
	func(ProofOwnership) error,
) (*v1.ProofObservation, error) {
	backend.losses.Add(1)
	return nil, errors.New("no loss candidate")
}

func (*proofBackend) LookupIntervention(context.Context, fleetproof.Intervention) (*v1.ProofObservation, error) {
	return nil, errors.New("no operation")
}

func (backend *proofBackend) read(_ context.Context, id string) ([]*v1.ProofObservation, error) {
	if id != backend.mix.Request.ExerciseId {
		return nil, errors.New("wrong scope")
	}
	backend.reads.Add(1)
	return []*v1.ProofObservation{}, nil
}

func (backend *proofBackend) policy(ctx context.Context, id string) ([]*v1.ProofObservation, error) {
	if _, err := backend.read(ctx, id); err != nil {
		return nil, err
	}
	return []*v1.ProofObservation{
		{
			ObservationId: "refusal",
			RequestId:     "req-probe",
			Source:        v1.ProofSource_PROOF_SOURCE_POLICY,
			Provenance:    v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC,
			Observed:      &timestamppb.Timestamp{Seconds: 8},
			Fact: &v1.ProofObservation_Denial{
				Denial: &v1.ProofDenial{
					Denied:         proto.Bool(true),
					SyntheticInput: proto.Bool(true),
					Fallback:       proto.Bool(false),
				},
			},
		},
	}, nil
}

func (backend *proofBackend) service(t *testing.T) ProofControl {
	t.Helper()
	runner := backend.mix.Runner(t)
	controller := &ProofController{Program: backend.mix.Program, Now: runner.Now, QueueID: runner.QueueID,
		Queue: backend, Journal: backend, Loss: backend, Negotiator: backend,
		Caller: func(ctx context.Context) (ProofCaller, error) {
			caller, _ := ctx.Value(proofSessionKey{}).(ProofCaller)
			return caller, nil
		},
		Installed: func(_ context.Context, ref *v1.FleetScenarioRef, id string) (fleetproof.Scenario, error) {
			backend.lookups.Add(1)
			if !proto.Equal(ref, backend.mix.Scenario.Ref) || id != backend.mix.Request.ExerciseId {
				return fleetproof.Scenario{}, errors.New("private lookup failed")
			}
			return backend.mix.Scenario, nil
		}, Sources: ProofSources{Destination: backend.read, Tests: backend.read, Provider: backend.read, Billing: backend.read,
			Collector: backend.read, Origin: backend.read, Policy: backend.policy}}
	return ProofControl{Controller: controller, Runner: runner}
}

func TestFleetR12_AuthorizedControl(t *testing.T) {
	trusted := ProofCaller{LocalOperator: true, OutsideWork: true}
	for _, tc := range []struct {
		name   string
		caller ProofCaller
		want   connect.Code
		change func(*ProofReadiness)
	}{
		{"untrusted", ProofCaller{OutsideWork: true}, connect.CodePermissionDenied, nil},
		{"held", ProofCaller{LocalOperator: true}, connect.CodePermissionDenied, nil},
		{"inactive", trusted, connect.CodeFailedPrecondition, nil},
		{"changed pin", trusted, connect.CodeFailedPrecondition, nil},
		{"unknown fields", trusted, connect.CodeFailedPrecondition, nil},
		{"stale", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Peer.Freshness.ValidUntil = time.Unix(8, 0) }},
		{"unsupported", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Peer.Features.ExecutorVersions = nil }},
		{"incompatible", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Peer.Transport++ }},
		{"tools", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Candidates[0].Inventory.Facts.Machines[0].Tools = nil }},
		{"reach", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Candidates[0].Inventory.Routes = nil }},
		{"locality", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Candidates[0].Profile.Locality = "" }},
		{"price", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.HourlyUSD = nil }},
		{"budget", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.Provider.BudgetRemaining = proto.Float64(0) }},
		{"safety", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.LossAuthorized = false }},
		{"payload", trusted, connect.CodeFailedPrecondition, func(f *ProofReadiness) { f.GameFree = false }},
		{"one queue", trusted, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &proofBackend{mix: mixedtest.NewMixed(t), change: tc.change}
			service := backend.service(t)
			req := proto.CloneOf(backend.mix.Request)
			switch tc.name {
			case "inactive":
				service.Controller.Negotiator = fleet.ReadOnly{}
			case "changed pin":
				original := backend.mix.Requests["req-command"]
				backend.mix.Requests["req-command"] = proto.CloneOf(original)
				backend.mix.Requests["req-command"].Pins.LockSha256 = "changed"
			case "unknown fields":
				req.Scenario.ProtoReflect().SetUnknown([]byte{0x18, 1})
			}
			handler := NewHandler(ServeConfig{FleetProofControl: service})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proofSessionKey{}, tc.caller)))
			}))
			t.Cleanup(server.Close)
			client := enginev1connect.NewFleetProofControlClient(server.Client(), server.URL)
			call := connect.NewRequest(req)
			call.Header().Set("X-Operator", "forged")
			response, err := client.ExerciseFleet(t.Context(), call)
			if tc.want != 0 {
				if connect.CodeOf(err) != tc.want || backend.submissions.Load() != 0 || backend.losses.Load() != 0 ||
					backend.reads.Load() != 0 ||
					backend.mix.Sealed != nil {
					t.Fatalf("unauthorized effects or wrong refusal: %v", err)
				}
				if tc.want == connect.CodePermissionDenied && backend.lookups.Load() != 0 {
					t.Fatal("private lookup before authority")
				}
				t.Logf("%s: %v, zero work", tc.name, err)
				return
			}
			if err != nil || response.Msg.GetReceipt() == nil || len(backend.mix.Sealed.Observations) != 1 ||
				!backend.mix.Sealed.Observations[0].GetDenial().
					GetDenied() ||
				backend.reads.Load() != 14 || backend.probes.Load() != 1 {
				t.Fatalf("service or evidence: %v", err)
			}
			if _, err = client.ExerciseFleet(
				t.Context(),
				connect.NewRequest(req),
			); connect.CodeOf(err) != connect.CodeAlreadyExists || int(backend.submissions.Load()) != len(backend.mix.Requests)-1 ||
				backend.losses.Load() != 0 {
				t.Fatalf("duplicate work: %v", err)
			}
			t.Log(
				"operator outside work: req-probe denied by policy, independent observations read, exercise-amber duplicate refused",
			)
		})
	}
}

func (backend *proofBackend) declared(work ProofWork, candidate *fleet.Candidate) {
	profile, inventory := &candidate.Profile, &candidate.Inventory
	switch work.Occurrence.WorkloadID {
	case backend.mix.Program.Relocation:
		profile.Locality = fleet.LocalityOrigin
		profile.Inputs.SiteBound = []string{"synthetic"}
	case backend.mix.Program.Stall:
		profile.Outputs.Return, profile.Outputs.Dump = fleet.DeliveryLocal, fleet.DeliveryLocal
		inventory.OutputCap = profile.Outputs
	case backend.mix.Program.Oracle, backend.mix.Program.Exclusive:
		local := &inventory.Facts.Machines[0]
		profile.Capabilities.GPU, profile.Capabilities.ICD, profile.Capabilities.Fork = "amd", "vulkan", "verified"
		inventory.Known.GPUs, inventory.Known.ICDs, inventory.Known.Forks = []string{
			"amd",
		}, []string{
			"vulkan",
		}, []string{
			"verified",
		}
		profile.Exclusive.Device = true
		local.Hardware.GPUCount = proto.Int64(1)
		candidate.DeviceIDs = []string{"device-a"}
		inventory.Hosts[0].DeviceIDs = candidate.DeviceIDs
		local.Devices = []fleet.Device{
			{ID: "device-a", Freshness: local.Freshness, GPU: "amd", ICD: "vulkan", Fork: "verified"},
		}
	}
}

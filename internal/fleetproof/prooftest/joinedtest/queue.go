package joinedtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/mixedtest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Rig models external controller capabilities only. The daemon, Connect
// transport, journal, admission adapter, driver, publisher and reads are real.
type Rig struct {
	*mixedtest.Mixed
	enginehost.PoolCommands
	Store                                              *store.Store
	Home, Dir, Socket                                  string
	Held, NoProvider                                   atomic.Bool
	LoseReply, DelayLookup                             bool
	Lookups                                            atomic.Int32
	interruptVisible                                   bool
	Submitted, Probes, Losses, Destinations, Providers atomic.Int32
	events                                             *v1.FleetExercise
	now                                                int64
	phases                                             []int64
}

var _ enginehost.FleetExecution = (*Rig)(nil)

// New creates a fresh private installation with no users, hosts or credentials.
func New(t *testing.T) *Rig {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "orrery", "orrery.db")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	storetest.Seed(t, path)
	database, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := database.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	rig := &Rig{
		Mixed:  mixedtest.NewMixed(t),
		Home:   home,
		Store:  database,
		Dir:    filepath.Join(filepath.Dir(path), "fleet-proof"),
		Socket: filepath.Join(home, "daemon.sock"),
		phases: []int64{cpuAt - 1, reliefAt, resubmitAt, recoveryAt - 1, lastAt},
	}
	if err = os.Mkdir(rig.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rig.roles()
	rig.plan()
	rig.Deploy(t, rig.Scenario.Tuple)
	return rig
}

func (rig *Rig) roles() {
	program := &rig.Program
	for field, name := range map[*string]string{&program.SourceGate: "oracle-check", &program.Suite: "strict-suite", &program.Relocation: "relocation"} {
		for _, profile := range rig.Scenario.Tuple.Profiles {
			if profile.WorkloadId == *field {
				profile.WorkloadId = name
			}
		}
		rig.Scenario.Bindings[name] = rig.Scenario.Bindings[*field]
		delete(rig.Scenario.Bindings, *field)
		*field = name
	}
}

func (rig *Rig) plan() {
	rig.events = &v1.FleetExercise{Provenance: v1.ProofProvenance_PROOF_PROVENANCE_LIVE}
	var board []string
	for _, profile := range rig.Scenario.Tuple.Profiles {
		if profile.WorkloadId != rig.Program.Repeat {
			board = append(board, rig.Scenario.Bindings[profile.WorkloadId].RequestID)
		}
	}
	for _, profile := range rig.Scenario.Tuple.Profiles {
		history := &v1.ProofHistory{RequestId: rig.Scenario.Bindings[profile.WorkloadId].RequestID}
		rig.events.Histories = append(rig.events.Histories, history)
		job := example{
			FleetExercise: rig.events,
			history:       history,
			profile:       profile,
			label:         "-" + profile.WorkloadId,
			at:            cpuAt,
			machine:       &fv.FleetMachine{MachineId: "shared", Incarnation: "first"},
		}
		job.script(board)
	}
}

// Damage changes an independent report before the controller seals it.
func (rig *Rig) Damage(requirement string) {
	switch requirement {
	case "R10":
		factByID(rig.events, "device-oracle").GetDevice().ForkVerified = proto.Bool(false)
	case "R11":
		factByID(rig.events, "tests-strict").GetWorkload().Strict = proto.Bool(false)
		factByID(rig.events, "tests-strict-suite").GetWorkload().Skipped = proto.Uint64(1)
	default:
		factByID(rig.events, "cleanup-command").GetCleanup().WorktreeRemoved = proto.Bool(false)
	}
}

// Deploy atomically updates only the independent protected installation fact.
func (rig *Rig) Deploy(t *testing.T, tuple *v1.ProofTuple) {
	t.Helper()
	projected, err := (fleetproof.ReceiptWriter{AliasKey: [32]byte{1}}).RedactTuple(tuple)
	if err != nil {
		t.Fatal(err)
	}
	data, err := proto.Marshal(projected)
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(rig.Dir, "new")
	if err = os.WriteFile(stage, data, 0o400); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(stage, filepath.Join(rig.Dir, "deployed-quartet.pb")); err != nil {
		t.Fatal(err)
	}
}

// Getenv confines both CLI and daemon to the temporary socket and state.
func (rig *Rig) Getenv(name string) string {
	switch name {
	case "XDG_STATE_HOME":
		return rig.Home
	case protocol.EnvSocket:
		return rig.Socket
	}
	return ""
}

// Serve runs the actual session handler until test cleanup.
func (rig *Rig) Serve(t *testing.T, cfg enginehost.ServeConfig) {
	t.Helper()
	listener, err := enginehost.Listen(protocol.SessionSocketPath(rig.Socket))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, listener, cfg) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-done; serveErr != nil {
			t.Error(serveErr)
		}
	})
}

// ProofAuthority permits only the kernel identity of this test process.
func (rig *Rig) ProofAuthority(_ context.Context, pid int) (enginehost.ProofCaller, error) {
	return enginehost.ProofCaller{LocalOperator: pid == os.Getpid(), OutsideWork: !rig.Held.Load()}, nil
}

// OpenProof exposes the independent streams and the private binding set.
func (rig *Rig) OpenProof(_ context.Context, ref *v1.FleetScenarioRef, id string) (enginehost.ProofSession, error) {
	if !proto.Equal(ref, rig.Request.Scenario) || id != rig.Request.ExerciseId {
		return enginehost.ProofSession{}, errors.New("unknown scenario")
	}
	sources := enginehost.ProofSources{
		Destination: rig.read(destination),
		Tests:       rig.read(v1.ProofSource_PROOF_SOURCE_TEST_REPORT),
		Origin:      rig.read(origin),
		Collector:   rig.read(collector),
		Provider:    rig.read(provider),
		Billing:     rig.read(billing),
		Policy:      rig.read(policy),
	}
	if rig.NoProvider.Load() {
		sources.Provider = nil
	}
	return enginehost.ProofSession{
		Scenario:   rig.Scenario,
		Program:    rig.Program,
		QueueID:    "common",
		AliasKey:   [32]byte{1},
		Deployment: rig.Mixed,
		Sources:    sources,
		Loss:       rig,
		Next:       rig.advance,
	}, nil
}

func (rig *Rig) read(source v1.ProofSource) enginehost.ProofRead {
	return func(_ context.Context, id string) ([]*observation, error) {
		if id != rig.Request.ExerciseId {
			return nil, errors.New("wrong exercise")
		}
		var result []*observation
		for _, event := range rig.events.Observations {
			if event.Source != source || event.Observed.Seconds > rig.now {
				continue
			}
			// Policy is a distinct source: deliver authorization before the action.
			if event.GetProvider().GetAction() == launchAction && event.Observed.Seconds == rig.now {
				continue
			}
			result = append(result, event)
			if source == provider {
				rig.Providers.Add(1)
				rig.interruptVisible = rig.interruptVisible || event.GetProvider().GetAction() == interruptAction
			}
			if source == destination {
				rig.Destinations.Add(1)
			}
		}
		return result, nil
	}
}

func (rig *Rig) advance(ctx context.Context, _ string) (bool, error) {
	if len(rig.phases) == 0 {
		return false, nil
	}
	rig.now, rig.phases = rig.phases[0], rig.phases[1:]
	for _, history := range rig.events.Histories {
		if history.Records[0].Recorded.Seconds >= rig.now {
			continue
		}
		current, err := rig.Store.ReadFleetHistory(ctx, history.RequestId)
		if err != nil {
			return false, fmt.Errorf("fixture history: %w", err)
		}
		count := len(current.Records)
		end := count
		for end < len(history.Records) && history.Records[end].Recorded.Seconds <= rig.now {
			end++
		}
		if end == count {
			continue
		}
		batch := fleet.Append{
			RequestID:        history.RequestId,
			ExpectedSequence: int64(count),
			Records:          history.Records[count:end],
		}
		if err = rig.Store.AppendFleetRecords(ctx, batch); err != nil {
			return false, fmt.Errorf("fixture append: %w", err)
		}
	}
	return true, nil
}

// Enqueue uses the normal durable request binding, with no grant wait.
func (rig *Rig) Enqueue(ctx context.Context, work enginehost.ProofWork) error {
	rig.Submitted.Add(1)
	if work.RelocationProbe {
		rig.Probes.Add(1)
	}
	if work.Occurrence.WorkloadID == rig.Program.Repeat {
		work.Request.Estimate = correction()
	}
	if err := rig.Store.SaveFleetRequest(ctx, work.Request); err != nil {
		return fmt.Errorf("fixture request: %w", err)
	}
	return nil
}

// InterruptIf supplies current isolated ownership before recording any effect.
func (rig *Rig) InterruptIf(
	_ context.Context,
	target fleetproof.Intervention,
	guard func(enginehost.ProofOwnership) error,
) (*observation, error) {
	fact := factByID(rig.events, "operator-loss")
	fresh := fleet.Freshness{
		Authenticated: true,
		ObservedAt:    prooftest.At(cpuAt).AsTime(),
		ValidUntil:    prooftest.At(cpuEnd).AsTime(),
	}
	current := enginehost.ProofOwnership{
		Owner:           target,
		Authorized:      true,
		Disposable:      true,
		Isolated:        true,
		CollectionClear: true,
		Freshness:       fresh,
		Provider: fleet.Provider{
			Freshness: fresh,
			Instances: []fleet.Instance{
				{ID: fact.InstanceId, Machine: fact.Machine, Spot: true, HourlyUSD: proto.Float64(1)},
			},
		},
	}
	if err := guard(current); err != nil {
		return nil, err
	}
	rig.Losses.Add(1)
	fact.GetIntervention().InterventionId = target.InterventionID
	if rig.LoseReply {
		return nil, errors.New("interrupt reply lost")
	}
	return fact, nil
}

// LookupIntervention never creates an effect.
func (rig *Rig) LookupIntervention(_ context.Context, target fleetproof.Intervention) (*observation, error) {
	fact := factByID(rig.events, "operator-loss")
	reads := rig.Lookups.Add(1)
	if rig.DelayLookup && (reads == 1 || !rig.interruptVisible) {
		return nil, errors.New("operator report pending")
	}
	if fact.GetIntervention().InterventionId != target.InterventionID {
		return nil, errors.New("unconfirmed")
	}
	return fact, nil
}

// Advertise reports the active invented peer.
func (rig *Rig) Advertise() *fv.FleetFeatures {
	return &fv.FleetFeatures{ReaderVersions: []uint32{fleet.Version}, ExecutorVersions: []uint32{fleet.Version}}
}

// Negotiate enables the fixture fleet version.
func (*Rig) Negotiate(_ fleet.Peer, version uint32) fleet.Negotiation {
	return fleet.Negotiation{Readable: true, Executable: true, Version: version}
}

// Inspect returns eligible policy, inventory and guard facts.
func (rig *Rig) Inspect(_ context.Context, work enginehost.ProofWork) (enginehost.ProofReadiness, error) {
	fresh := fleet.Freshness{
		Authenticated: true,
		ObservedAt:    prooftest.At(-1).AsTime(),
		ValidUntil:    prooftest.At(lastAt + 1).AsTime(),
	}
	machine := work.Request.Origin
	chain := fleet.Toolchain{
		Entry:      toolName,
		Lock:       "lock-key",
		LockSHA256: work.Request.Pins.LockSha256,
		Cache:      fleet.CacheAttempt,
	}
	route := fleet.Route{Class: "studio", Name: "build"}
	local := fleet.Observation{
		Host:       deskName,
		Machine:    machine,
		Freshness:  fresh,
		Platform:   platform,
		Tools:      []string{toolName},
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
		Capabilities: fleet.Capabilities{Platform: platform, Tools: []string{toolName}},
	}
	inventory := fleet.Inventory{
		Policy:    work.Request.Pins.Policy,
		OutputCap: profile.Outputs,
		Known:     fleet.Catalog{Platforms: []string{platform}, Tools: []string{toolName}, Entries: []string{toolName}},
		Hosts:     []fleet.Authority{{Name: deskName, OriginPC: true, Worker: true, Machine: machine}},
		Classes:   []fleet.Class{{Name: "studio", Hosts: []string{deskName}, Reach: []string{deskName}}},
		Routes: []fleet.Reach{
			{Origin: machine, Destination: machine, Route: route},
		},
		Facts: fleet.Facts{Origin: local, Machines: []fleet.Observation{local}},
	}
	most := 1
	facts := enginehost.ProofReadiness{
		QueueID: "common",
		Peer:    fleet.Peer{Transport: protocol.FleetProtocolVersion, Features: rig.Advertise(), Freshness: fresh},
		Candidates: []fleet.Candidate{
			{Inventory: inventory, Profile: profile, Origin: machine, Destination: machine, Route: route},
		},
		GameFree:         true,
		PolicyApproved:   true,
		LossAuthorized:   true,
		BudgetAuthorized: true,
		HourlyUSD:        proto.Float64(fraction),
		Class: fleet.Class{
			Name:      spotName,
			Launcher:  "private",
			SpotOnly:  true,
			Most:      &most,
			BudgetUSD: proto.Float64(1),
		},
		Provider: fleet.Provider{
			Class:           spotName,
			Launcher:        "private",
			Freshness:       fresh,
			BudgetRemaining: proto.Float64(1),
		},
	}
	rig.declared(work, &facts.Candidates[0])
	return facts, nil
}

func (rig *Rig) declared(work enginehost.ProofWork, candidate *fleet.Candidate) {
	profile, inventory := &candidate.Profile, &candidate.Inventory
	switch work.Occurrence.WorkloadID {
	case rig.Program.Relocation:
		profile.Locality = fleet.LocalityOrigin
		profile.Inputs.SiteBound = []string{"synthetic"}
	case rig.Program.Stall:
		profile.Outputs.Return, profile.Outputs.Dump = fleet.DeliveryLocal, fleet.DeliveryLocal
		inventory.OutputCap = profile.Outputs
	case rig.Program.Oracle, rig.Program.Exclusive:
		local := &inventory.Facts.Machines[0]
		profile.Capabilities.GPU, profile.Capabilities.ICD, profile.Capabilities.Fork = family, icd, forkName
		inventory.Known.GPUs, inventory.Known.ICDs, inventory.Known.Forks = []string{
			family,
		}, []string{
			icd,
		}, []string{
			forkName,
		}
		profile.Exclusive.Device = true
		local.Hardware.GPUCount = proto.Int64(1)
		candidate.DeviceIDs = []string{"device-a"}
		inventory.Hosts[0].DeviceIDs = candidate.DeviceIDs
		local.Devices = []fleet.Device{
			{ID: "device-a", Freshness: local.Freshness, GPU: family, ICD: icd, Fork: forkName},
		}
	}
}

// Commands uses the daemon's standard command controller with a fake fleet.
func (rig *Rig) Commands() *enginehost.CommandRuns {
	return enginehost.NewCommandRuns(
		enginehost.CommandRunsConfig{
			Store: rig.Store,
			Pools: rig,
			Now:   func() time.Time { return prooftest.At(rig.now).AsTime() },
		},
	)
}

const (
	collectionLag = 2
	spotName      = "spot"
	family        = "amd"
	icd           = "vulkan"
	toolName      = "tool-a"
	deskName      = "desk"
	platform      = "linux"
	forkName      = "verified"
)

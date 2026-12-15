package enginehost

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

var (
	errProofDenied   = errors.New("exercise requires authenticated local operator outside held work")
	errProofProtocol = errors.New("fleet execution inactive, stale or incompatible")
	errProofSafety   = errors.New("missing safety, single spot, price or budget authority")
	errProofRoute    = errors.New("missing eligible route, locality, capability or locked tools")
)

// ProofCaller comes from authenticated session and current grant accounting.
// Unknown occupancy must not be represented as OutsideWork.
type ProofCaller struct{ LocalOperator, OutsideWork bool }

// ProofController adapts controller dependencies, not scenario-provided facts.
// Queue must be the ordinary admission queue; Journal its durable store.
type ProofController struct {
	Caller     func(context.Context) (ProofCaller, error)
	Installed  func(context.Context, *v1.FleetScenarioRef, string) (fleetproof.Scenario, error)
	Now        func() time.Time
	Program    fleetproof.Program
	QueueID    string
	Queue      ProofQueue
	Negotiator fleet.Negotiator
	Journal    interface {
		ReadFleetHistory(context.Context, string) (fleet.History, error)
	}
	Sources ProofSources
	Order   ProofOrder
	Loss    ProofLossOperator
}

// ProofQueue only accepts existing occurrences. Enqueue revalidates and
// publishes to Warden without waiting for admission. RelocationProbe requests
// a policy decision on a synthetic input only; it must never dispatch.
type ProofQueue interface {
	Inspect(context.Context, ProofWork) (ProofReadiness, error)
	Enqueue(context.Context, ProofWork) error
}

// ProofWork has no destination, grant or private launcher.
type ProofWork struct {
	Occurrence      fleetproof.Occurrence
	Binding         fleet.Binding
	Request         *fv.FleetRequest
	RelocationProbe bool
}

// ProofReadiness is read from current controller policy, provider guard,
// authenticated probes and resolved declarations, not a scenario document.
// Candidates establish feasibility only. None is passed to Enqueue.
type ProofReadiness struct {
	QueueID                                                    string
	Peer                                                       fleet.Peer
	Candidates                                                 []fleet.Candidate
	GameFree, PolicyApproved, LossAuthorized, BudgetAuthorized bool
	Class                                                      fleet.Class
	Provider                                                   fleet.Provider
	HourlyUSD                                                  *float64
}

func (c *ProofController) authorized(ctx context.Context) bool {
	if c.Caller == nil || ctx.Err() != nil {
		return false
	}
	caller, err := c.Caller(ctx)
	return err == nil && caller.LocalOperator && caller.OutsideWork
}

// Resolve checks operator authority before any private lookup.
func (c *ProofController) Resolve(ctx context.Context, req *v1.ExerciseFleetRequest) (fleetproof.Scenario, error) {
	if !c.authorized(ctx) {
		return fleetproof.Scenario{}, errProofDenied
	}
	if !fleetproof.ValidExercise(req) {
		return fleetproof.Scenario{}, fleetproof.ErrScenario
	}
	if c.Installed == nil || c.Queue == nil || c.Journal == nil || c.Loss == nil || c.Negotiator == nil ||
		!c.Sources.ready() {
		return fleetproof.Scenario{}, fleetproof.ErrUnavailable
	}
	resolved, err := c.Installed(ctx, proto.CloneOf(req.Scenario), req.ExerciseId)
	if err != nil {
		return fleetproof.Scenario{}, fleetproof.ErrScenario
	}
	return resolved, nil
}

func (c *ProofController) work(key fleetproof.Occurrence, binding fleet.Binding, request *fv.FleetRequest) ProofWork {
	return ProofWork{
		Occurrence:      key,
		Binding:         binding,
		Request:         request,
		RelocationProbe: key.WorkloadID == c.Program.Relocation,
	}
}

// Preflight verifies support independently of permission and volatile load.
func (c *ProofController) Preflight(
	ctx context.Context,
	key fleetproof.Occurrence,
	binding fleet.Binding,
	request *fv.FleetRequest,
) error {
	if !c.authorized(ctx) {
		return errProofDenied
	}
	work := c.work(key, binding, request)
	facts, err := c.Queue.Inspect(ctx, work)
	if err != nil || facts.QueueID != c.QueueID || work.Request.GetRequestId() != key.RequestID {
		return fleetproof.ErrUnavailable
	}
	if !c.active(facts.Peer, request.GetPins().GetDeclarationVersion()) {
		return errProofProtocol
	}
	if !facts.safe(c.Now()) || (work.RelocationProbe && !request.OriginOnly) {
		return errProofSafety
	}
	for _, candidate := range facts.Candidates {
		if c.permittedProfile(work, candidate.Profile) && eligibleProofRoute(candidate, request, c.Now()) {
			return nil
		}
	}
	return errProofRoute
}

func (c *ProofController) active(peer fleet.Peer, version uint32) bool {
	peer.AsOf = c.Now()
	reader := (fleet.ReadOnly{}).Negotiate(peer, version)
	status := c.Negotiator.Negotiate(peer, version)
	return reader.Readable && status.Readable && status.Executable && status.Version == version &&
		slices.Contains(peer.Features.GetExecutorVersions(), version)
}

func eligibleProofRoute(candidate fleet.Candidate, request *fv.FleetRequest, now time.Time) bool {
	if !proto.Equal(candidate.Origin, request.Origin) ||
		!proto.Equal(candidate.Inventory.Policy, request.Pins.Policy) ||
		!slices.Equal(candidate.Profile.Argv, request.Argv) ||
		candidate.Profile.Toolchain.Entry != request.Pins.ToolEntry ||
		request.OriginOnly && !proto.Equal(candidate.Origin, candidate.Destination) {
		return false
	}
	if candidate.Profile.Toolchain.LockSHA256 != "" &&
		candidate.Profile.Toolchain.LockSHA256 != request.Pins.LockSha256 {
		return false
	}
	candidate.Inventory.Facts.AsOf = now
	candidate.Profile.Toolchain.LockSHA256 = request.Pins.LockSha256
	floor := request.Minimum
	if floor != nil {
		candidate.Profile.Minimum = fleet.Dimensions{
			CPUCores:  floor.CpuCores,
			RAMBytes:  floor.RamBytes,
			GPUCount:  floor.GpuCount,
			VRAMBytes: floor.VramBytes,
		}
	}
	return (fleet.Constraints{}).Check(candidate).Satisfied
}

func (facts ProofReadiness) safe(now time.Time) bool {
	class, provider := facts.Class, facts.Provider
	if !facts.GameFree || !facts.PolicyApproved || !facts.LossAuthorized || !facts.BudgetAuthorized ||
		!singleSpotClass(class) ||
		provider.Class != class.Name || provider.Launcher != class.Launcher || !certainList(provider, now) {
		return false
	}
	return knownPositive(facts.HourlyUSD) && knownPositive(class.BudgetUSD) &&
		knownPositive(provider.BudgetRemaining) &&
		*provider.BudgetRemaining <= *class.BudgetUSD
}

func knownPositive(price *float64) bool { return price != nil && *price > 0 && !math.IsInf(*price, 0) }

func certainList(provider fleet.Provider, now time.Time) bool {
	if provider.ListFailed || provider.Uncertain || !currentProofFact(provider.Freshness, now) {
		return false
	}
	if len(provider.Instances) == 0 {
		return true
	}
	instance := provider.Instances[0]
	return len(provider.Instances) == 1 && instance.Spot && !instance.Pending && !instance.Uncertain &&
		instance.ID != "" && instance.Machine.GetIncarnation() != "" && instance.Machine.GetMachineId() != "" && knownPositive(instance.HourlyUSD)
}

func currentProofFact(fresh fleet.Freshness, now time.Time) bool {
	return fresh.Authenticated && !fresh.ObservedAt.IsZero() && !now.Before(fresh.ObservedAt) &&
		now.Before(fresh.ValidUntil)
}

// Submit rechecks the caller before crossing the normal work boundary.
func (c *ProofController) Submit(
	ctx context.Context,
	key fleetproof.Occurrence,
	binding fleet.Binding,
	request *fv.FleetRequest,
) error {
	if !c.authorized(ctx) {
		return errProofDenied
	}
	if c.Queue.Enqueue(ctx, c.work(key, binding, request)) != nil {
		return fleetproof.ErrUnpublished
	}
	return nil
}

// Reconcile consults the journal rather than resending an enqueue.
func (c *ProofController) Reconcile(ctx context.Context, key fleetproof.Occurrence) (*fv.FleetRequest, error) {
	history, err := c.ReadFleetHistory(ctx, key.RequestID)
	if err != nil || history.Request.GetRequestId() != key.RequestID {
		return nil, fleetproof.ErrUnpublished
	}
	return history.Request, nil
}

// ReadFleetHistory preserves the controller's append order and original request.
func (c *ProofController) ReadFleetHistory(ctx context.Context, id string) (fleet.History, error) {
	if !c.authorized(ctx) {
		return fleet.History{}, errProofDenied
	}
	history, err := c.Journal.ReadFleetHistory(ctx, id)
	if err != nil {
		return fleet.History{}, fleetproof.ErrUnpublished
	}
	return history, nil
}

// ProofOrder verifies and restores cross-source journal order in place.
type ProofOrder func([]*v1.ProofObservation) error

// ProofRead reads the source's durable observations scoped to an exercise,
// including negative and superseded reports. It must not initiate work.
type ProofRead func(context.Context, string) ([]*v1.ProofObservation, error)

// ProofSources are independent of Warden and of the installed scenario.
type ProofSources struct {
	Destination, Tests, Provider, Billing, Collector, Origin, Policy ProofRead
}

type proofSource struct {
	source v1.ProofSource
	read   ProofRead
}

func (sources ProofSources) readers() []proofSource {
	return []proofSource{
		{v1.ProofSource_PROOF_SOURCE_DESTINATION, sources.Destination},
		{v1.ProofSource_PROOF_SOURCE_TEST_REPORT, sources.Tests},
		{v1.ProofSource_PROOF_SOURCE_PROVIDER, sources.Provider},
		{v1.ProofSource_PROOF_SOURCE_BILLING, sources.Billing},
		{v1.ProofSource_PROOF_SOURCE_COLLECTOR, sources.Collector},
		{v1.ProofSource_PROOF_SOURCE_ORIGIN, sources.Origin},
		{v1.ProofSource_PROOF_SOURCE_POLICY, sources.Policy},
	}
}

func (sources ProofSources) ready() bool {
	return !slices.ContainsFunc(sources.readers(), func(source proofSource) bool { return source.read == nil })
}

// Observe preserves partial reads without relabelling facts from another source.
func (c *ProofController) Observe(ctx context.Context, id string) ([]*v1.ProofObservation, error) {
	if !c.authorized(ctx) {
		return nil, errProofDenied
	}
	var streams [][]*v1.ProofObservation
	var failure error
	for _, source := range c.Sources.readers() {
		facts, err := source.read(ctx, id)
		if err != nil {
			failure = fleetproof.ErrUnpublished
		}
		var stream []*v1.ProofObservation
		for _, fact := range facts {
			if fact.GetSource() != source.source {
				failure = fleetproof.ErrUnpublished
				continue
			}
			stream = append(stream, fact)
		}
		streams = append(streams, stream)
	}
	observations := mergeProofStreams(streams)
	if c.Order != nil && c.Order(observations) != nil {
		return nil, fleetproof.ErrUnpublished
	}
	return observations, failure
}

func mergeProofStreams(streams [][]*v1.ProofObservation) []*v1.ProofObservation {
	var observations []*v1.ProofObservation
	// Merge acquisition times across sources on recovery. Preserve each
	// source's order, including any contradictory ordering within a stream.
	for {
		first := -1
		for i, stream := range streams {
			if len(stream) > 0 &&
				(first < 0 || stream[0].Observed.AsTime().Before(streams[first][0].Observed.AsTime())) {
				first = i
			}
		}
		if first < 0 {
			break
		}
		observations = append(observations, streams[first][0])
		streams[first] = streams[first][1:]
	}
	return observations
}

// ProofLossOperator is existing operator authority, not a launcher. InterruptIf
// must hold the same ownership/occupancy fence from the fresh read through the
// check and effect, rejecting changed versions and duplicate intervention IDs.
// Never implement this as a list followed by an unfenced terminate.
type ProofLossOperator interface {
	InterruptIf(context.Context, fleetproof.Intervention, func(ProofOwnership) error) (*v1.ProofObservation, error)
	LookupIntervention(context.Context, fleetproof.Intervention) (*v1.ProofObservation, error)
}

// ProofOwnership is read inside the operator transaction. Positive isolation
// and collection clearance are required; zero-valued unknowns cannot pass.
type ProofOwnership struct {
	Owner                                             fleetproof.Intervention
	Freshness                                         fleet.Freshness
	Provider                                          fleet.Provider
	Authorized, Disposable, Isolated, CollectionClear bool
}

// Interrupt supplies the mandatory final guard to the operator transaction.
func (c *ProofController) Interrupt(ctx context.Context, target fleetproof.Intervention) (*v1.ProofObservation, error) {
	if !c.authorized(ctx) || target.WorkloadID != c.Program.Loss || !completeTarget(target) {
		return nil, errProofDenied
	}
	expected := target
	expected.Machine = proto.CloneOf(target.Machine)
	fact, err := c.Loss.InterruptIf(ctx, target, func(current ProofOwnership) error {
		if !c.authorized(ctx) || !current.matches(expected, c.Now()) {
			return errProofSafety
		}
		return nil
	})
	if err != nil {
		return fact, fleetproof.ErrUnpublished
	}
	return fact, nil
}

func completeTarget(target fleetproof.Intervention) bool {
	return target.RequestID != "" && target.ExerciseID != "" && target.InstanceID != "" && target.FenceID != "" &&
		target.LeaseID != "" && target.GrantID != "" && target.HolderID != "" && target.AttemptID != "" && target.InterventionID != ""
}

func (current ProofOwnership) matches(target fleetproof.Intervention, now time.Time) bool {
	if !current.Authorized || !current.Disposable || !current.Isolated || !current.CollectionClear ||
		!currentProofFact(
			current.Freshness,
			now,
		) || !certainList(current.Provider, now) || len(current.Provider.Instances) != 1 {
		return false
	}
	instance := current.Provider.Instances[0]
	owner := current.Owner
	if instance.ID != target.InstanceID || !proto.Equal(instance.Machine, target.Machine) ||
		!proto.Equal(owner.Machine, target.Machine) {
		return false
	}
	owner.Machine, target.Machine = nil, nil
	return owner == target
}

// LookupIntervention is read-only even when the prior response was lost.
func (c *ProofController) LookupIntervention(
	ctx context.Context,
	target fleetproof.Intervention,
) (*v1.ProofObservation, error) {
	if !c.authorized(ctx) {
		return nil, errProofDenied
	}
	fact, err := c.Loss.LookupIntervention(ctx, target)
	if err != nil {
		return fact, fleetproof.ErrUnpublished
	}
	return fact, nil
}

func singleSpotClass(class fleet.Class) bool {
	return class.SpotOnly && class.Most != nil && *class.Most == 1 && class.Name != "" && class.Launcher != ""
}

// The policy probe cannot turn into a runnable portable command. Device and
// dump prerequisites come from the declaration inspected by the queue.
func (c *ProofController) permittedProfile(work ProofWork, profile fleet.Profile) bool {
	if (profile.Locality == fleet.LocalityOrigin) != work.Request.OriginOnly {
		return false
	}
	switch work.Occurrence.WorkloadID {
	case c.Program.Relocation:
		return len(profile.Inputs.SiteBound) != 0 && work.RelocationProbe
	case c.Program.Stall:
		return profile.Outputs.Dump == fleet.DeliveryLocal || profile.Outputs.Dump == fleet.DeliveryReturn
	case c.Program.Oracle:
		device := profile.Capabilities
		return device.GPU != "" && device.ICD != "" && device.Fork != "" && profile.Exclusive.Device
	case c.Program.Exclusive:
		return profile.Exclusive.Host || profile.Exclusive.Device || len(profile.Exclusive.Resources) > 0
	default:
		return true
	}
}

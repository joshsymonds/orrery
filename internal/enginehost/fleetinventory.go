package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetInventory serves the board, pre-start hook, destination sampler and
// transport from one installation. No request or successful probe is cached.
type FleetInventory struct {
	fleet.Active
	Source  fleetinventory.Production
	Journal interface {
		RestoreFleet(context.Context) (store.FleetRestore, error)
	}
}

var _ FleetSite = FleetInventory{}

// NewFleetInventory constructs the daemon factory without contacting any
// peer. The same service environment selects both topology and store.
func NewFleetInventory(
	in FleetInstallation,
	provider FleetProvider,
	lookup fleetinventory.Lookup,
	heartbeat func(context.Context, string) (fleet.Peer, error),
) (FleetInventory, error) {
	if in.Getenv == nil || in.Store == nil || in.Clock == nil || in.Controller == "" {
		return FleetInventory{}, errors.New("private service context unavailable")
	}
	location, err := store.Path(in.Getenv)
	if err != nil || !filepath.IsAbs(location) || filepath.Dir(location) != in.StateDir {
		return FleetInventory{}, errors.New("private store location unavailable")
	}
	source := fleetinventory.Production{
		Controller: in.Controller,
		Getenv:     in.Getenv,
		Store:      store.NewReader(location),
		Now:        in.Clock.Now,
		Resolve:    lookup,
		Heartbeat:  heartbeat,
	}
	source.Facts = func(ctx context.Context, id string) (fleet.Facts, map[string]float64, error) {
		state, readErr := in.Store.RestoreFleet(ctx)
		if readErr != nil {
			return fleet.Facts{}, nil, errors.New("private reservations unavailable")
		}
		return inventoryHolds(state, id), nil, nil
	}
	if launcher := provider.Launcher; launcher != nil {
		source.Spot = func(ctx context.Context, class hosts.Class) (fleet.Provider, float64, bool) {
			if !reflect.DeepEqual(launcher.Class, class) {
				return fleet.Provider{}, 0, false
			}
			listed, ok := inventoryProvider(ctx, in, launcher)
			if !ok {
				return fleet.Provider{}, 0, false
			}
			return listed, *launcher.Authority.Class.BudgetUSD, true
		}
	}
	return FleetInventory{Source: source, Journal: in.Store}, nil
}

// Inventory returns checked routes and safe reasons for unavailable alternatives.
func (f FleetInventory) Inventory(
	ctx context.Context,
	binding fleet.Binding,
	at time.Time,
) (fleet.InventoryVersion, error) {
	snapshot, err := f.Source.Read(ctx, binding.RequestID)
	if err != nil {
		return fleet.InventoryVersion{}, fmt.Errorf("read private inventory: %w", err)
	}
	req := snapshot.Installation.Request
	if !proto.Equal(req.Origin, binding.Origin) || !slices.Equal(req.Argv, binding.Argv) ||
		!slices.EqualFunc(
			req.Keys,
			binding.Keys,
			func(left, right *fleetv1.FleetWorkKey) bool { return proto.Equal(left, right) },
		) ||
		!proto.Equal(req.Pins.GetPolicy(), binding.Policy) ||
		!proto.Equal(req.Pins.GetCapabilities(), binding.Capabilities) ||
		!proto.Equal(req.Pins.GetRunner(), binding.Runner) {
		return fleet.InventoryVersion{}, errors.New("request binding or installation changed")
	}
	result := snapshot.InventoryVersion
	result.Routes = make(map[string]fleet.Candidate)
	for key, candidate := range snapshot.Routes {
		live, readErr := f.Live(ctx, candidate)
		if readErr != nil {
			result.Findings = append(
				result.Findings,
				fleet.Diagnostic{Code: "unavailable", Field: "destination", Summary: readErr.Error()},
			)
			continue
		}
		facts := live.Inventory.Facts
		worker := facts.Machines[0]
		for _, other := range result.Inventory.Facts.Machines {
			if !proto.Equal(other.Machine, worker.Machine) {
				facts.Machines = append(facts.Machines, other)
			}
		}
		result.Inventory.Facts = facts
		result.Routes[key] = live
	}
	result.Inventory.Facts.AsOf = f.Source.Now()
	if result.Inventory.Facts.AsOf.Before(at) {
		return fleet.InventoryVersion{}, errors.New("private observation clock moved backwards")
	}
	return result, nil
}

// Ready checks current installation support without running a probe command.
func (f FleetInventory) Ready(ctx context.Context, candidate fleet.Candidate) (fleet.Peer, error) {
	_, peer, err := f.Source.Ready(ctx, candidate)
	if err != nil {
		return fleet.Peer{}, fmt.Errorf("check readiness: %w", err)
	}
	return peer, nil
}

func (f FleetInventory) probe(ctx context.Context, candidate fleet.Candidate) (FleetProbe, error) {
	snapshot, err := f.Source.Read(ctx, candidate.RequestID)
	if err != nil {
		return FleetProbe{}, fmt.Errorf("read private installation: %w", err)
	}
	origin, dest, err := snapshot.Authorized(candidate)
	if err != nil {
		return FleetProbe{}, fmt.Errorf("authorize observation: %w", err)
	}
	// FleetProbe calls Current before, between and after the observations.
	current := func(ctx context.Context) (fleet.Inventory, error) {
		fresh, _, readErr := f.Source.Ready(ctx, candidate)
		if readErr != nil {
			return fleet.Inventory{}, observationError{readErr}
		}
		return fresh.Inventory, nil
	}
	return FleetProbe{
		Candidate:   snapshot.Routes[candidate.RouteID],
		Now:         f.Source.Now,
		Current:     current,
		Origin:      origin.Observer(f.Source.Now),
		Destination: dest.Observer(f.Source.Now),
	}, nil
}

// Live rebuilds the candidate and measures the exact selected destination.
func (f FleetInventory) Live(ctx context.Context, candidate fleet.Candidate) (fleet.Candidate, error) {
	probe, err := f.probe(ctx, candidate)
	if err != nil {
		return fleet.Candidate{}, err
	}
	live, err := probe.Live(ctx)
	if err != nil {
		return fleet.Candidate{}, err
	}
	if check := (fleet.Constraints{}).Check(live); !check.Satisfied {
		return fleet.Candidate{}, errors.New(check.Findings[0].Summary)
	}
	return live, nil
}

// ReadSample reads counters on the bound worker, not its forwarding PC.
func (f FleetInventory) ReadSample(
	ctx context.Context,
	candidate fleet.Candidate,
	host fleet.Authority,
) (fleet.RawSample, error) {
	probe, err := f.probe(ctx, candidate)
	if err != nil {
		return fleet.RawSample{}, err
	}
	_, worker, denied := (fleet.Constraints{}).ProbeRoute(probe.Candidate)
	if len(denied) != 0 || !fleetinventory.SameBinding(worker, host) {
		return fleet.RawSample{}, errors.New("wrong or stale sample destination")
	}
	return probe.ReadSample(ctx, host)
}

// placement resolves a selector through the committed ruling and current
// unreleased lease. A request ID alone never authorizes probing for a grant.
func (f FleetInventory) placement(ctx context.Context, id string) (fleet.Use, fleet.History, error) {
	if f.Journal == nil {
		return fleet.Use{}, fleet.History{}, fleet.ErrRulingsUnavailable
	}
	state, err := f.Journal.RestoreFleet(ctx)
	if err != nil {
		return fleet.Use{}, fleet.History{}, errors.New("private grant journal unavailable")
	}
	for _, history := range state.Histories {
		if history.Request.GetRequestId() != id {
			continue
		}
		owner, lease := store.FleetOwner(history)
		if lease == nil {
			break
		}
		if use, ok := admittedUse(state, owner); ok {
			return use, history, nil
		}
	}
	return fleet.Use{}, fleet.History{}, fleet.ErrStaleRuling
}

func (f FleetInventory) access(
	ctx context.Context,
	use fleet.Use,
	req *fleetv1.FleetRequest,
	route fleet.Route,
) (fleettransport.Access, error) {
	snapshot, err := f.Source.Read(ctx, use.Version.RequestID)
	if err != nil {
		return fleettransport.Access{}, fmt.Errorf("private grant unavailable: %w", err)
	}
	candidate, ok := snapshot.Routes[use.Placement.RouteID]
	if !ok || !proto.Equal(req, snapshot.Installation.Request) ||
		route != (fleet.Route{}) && candidate.Route != route ||
		!proto.Equal(candidate.Destination, use.Attempt.Machine) ||
		!slices.Equal(candidate.DeviceIDs, use.Placement.DeviceIDs) {
		return fleettransport.Access{}, fleet.ErrStaleRuling
	}
	_, worker, err := snapshot.Authorized(candidate)
	if err != nil {
		return fleettransport.Access{}, fmt.Errorf("private grant refused: %w", err)
	}
	live, err := f.Live(ctx, candidate)
	if err != nil {
		return fleettransport.Access{}, err
	}
	for _, member := range use.Placement.Members {
		live.Profile.Exclusive.Resources = append(slices.Clone(live.Profile.Exclusive.Resources), member.Name)
	}
	if check := (fleet.Constraints{}).Check(live); !check.Satisfied {
		return fleettransport.Access{}, errors.New(check.Findings[0].Summary)
	}
	current, _, err := f.placement(ctx, use.Version.RequestID)
	if err != nil || !store.SameAttempt(current.Attempt, use.Attempt) {
		return fleettransport.Access{}, fleet.ErrStaleRuling
	}
	return fleettransport.Access{Candidate: live, Policy: worker.Policy, Endpoint: fleettransport.Endpoint{
		Reach: fleet.Reach{
			Route:       candidate.Route,
			Origin:      candidate.Origin,
			Destination: candidate.Destination,
		},
		Worker:      worker.Host,
		Observation: live.Inventory.Facts.Machines[0],
		Helper:      worker.Helper,
		Local:       worker.Local,
		SSHHost:     worker.SSHHost,
	}}, nil
}

// BeforeUse rechecks the durable selection and current destination before start.
func (f FleetInventory) BeforeUse(ctx context.Context, use fleet.Use) error {
	actual, history, err := f.placement(ctx, use.Version.RequestID)
	if err != nil {
		return err
	}
	actualPlace, requestedPlace := actual.Placement, use.Placement
	if !store.SameAttempt(actual.Attempt, use.Attempt) || actual.Snapshot != use.Snapshot ||
		actual.Version != use.Version ||
		actual.DecisionID != use.DecisionID ||
		actualPlace.RouteID != requestedPlace.RouteID ||
		actualPlace.HolderID != requestedPlace.HolderID ||
		!proto.Equal(actualPlace.Destination, requestedPlace.Destination) ||
		!slices.Equal(actualPlace.DeviceIDs, requestedPlace.DeviceIDs) ||
		!slices.Equal(actualPlace.Members, requestedPlace.Members) {
		return fleet.ErrStaleRuling
	}
	_, err = f.access(ctx, actual, history.Request, fleet.Route{})
	return err
}

// Current checks the exact journal records and refreshes access for one transport use.
func (f FleetInventory) Current(
	ctx context.Context,
	grant fleettransport.Grant,
	route fleet.Route,
) (fleettransport.Access, error) {
	use, history, err := f.placement(ctx, grant.Request.GetRequestId())
	if err != nil {
		return fleettransport.Access{}, err
	}
	if route.Name == "" || !proto.Equal(history.Request, grant.Request) ||
		grant.Attempt.GetRecordId() != use.Attempt.AttemptID ||
		grant.Lease.GetRecordId() != use.Attempt.LeaseID || grant.Lease.GetLease().GetRulingId() != grant.Ruling.GetRecordId() || grant.Ruling.GetRuling().GetBoardId() != grant.Board.GetRecordId() {
		return fleettransport.Access{}, fleet.ErrStaleRuling
	}
	for _, record := range []*fleetv1.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		if record == nil ||
			!slices.ContainsFunc(
				history.Records,
				func(item *fleetv1.FleetRecord) bool { return proto.Equal(item, record) },
			) {
			return fleettransport.Access{}, fleet.ErrStaleRuling
		}
	}
	return f.access(ctx, use, history.Request, route)
}

func inventoryHolds(state store.FleetRestore, id string) fleet.Facts {
	var facts fleet.Facts
	var own, project string
	for _, history := range state.Histories {
		owner, lease := store.FleetOwner(history)
		if history.Request.GetRequestId() == id {
			own = owner.GrantID
			project = history.Request.GetProvenance().GetProject()
		} else if lease != nil {
			facts.Leases = append(facts.Leases, lease)
		}
	}
	for _, hold := range state.OperatorHolds {
		facts.PoolHolds = append(
			facts.PoolHolds,
			fleet.PoolHold{Host: hold.Host, Member: hold.Member, OtherProject: true},
		)
	}
	for _, grant := range state.Grants {
		if own != "" && grant.ID == own {
			continue
		}
		for _, member := range grant.Members {
			facts.PoolHolds = append(
				facts.PoolHolds,
				fleet.PoolHold{
					Host:         member.Host,
					Member:       member.Member,
					OtherProject: project != "" && grant.Project != "" && grant.Project != project,
				},
			)
		}
	}
	return facts
}

func inventoryProvider(ctx context.Context, in FleetInstallation, launcher *CapacityLauncher) (fleet.Provider, bool) {
	pin := launcher.Authority
	history, err := in.Store.ReadCapacity(ctx, pin.Slot)
	if err != nil || len(history.Entries) == 0 || pin.Class.BudgetUSD == nil {
		return fleet.Provider{}, false
	}
	head := history.Entries[len(history.Entries)-1].After
	if !head.PlacementOpen || head.Draining || head.EffectUncertain || head.Pending != nil {
		return fleet.Provider{}, false
	}
	obs, why := pin.observe(ctx, launcher, head, in.Clock.Now)
	return obs.Provider, why == "" && obs.Presence == fleet.CapacityPresent &&
		permitted(pin.Class, obs, fleet.CapacityReuse)
}

func admittedUse(state store.FleetRestore, owner fleet.AttemptFence) (fleet.Use, bool) {
	for _, decision := range state.Decisions {
		if _, ok := decision.Allocations[owner.LeaseID]; !ok {
			continue
		}
		for _, action := range decision.Batch.Actions {
			if action.Kind == fleet.Admit && action.Target != nil && action.Target.RequestID == owner.RequestID &&
				action.Placement != nil {
				return fleet.Use{
					Version:    *action.Target,
					Attempt:    owner,
					DecisionID: decision.ID,
					Snapshot:   decision.Batch.Snapshot,
					Placement:  *action.Placement,
				}, true
			}
		}
	}
	return fleet.Use{}, false
}

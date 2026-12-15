package grants

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type selection struct {
	eligible  fleet.EligiblePlacement
	findings  []fleet.Diagnostic
	charge    fleet.Allocation
	exclusive fleet.Exclusive
	host      string
	route     Route
}

func blockedSelection(field, why string) selection {
	return selection{findings: []fleet.Diagnostic{{Code: "blocked", Field: field, Summary: why}}}
}

func withdrawn(stream *waiter) bool {
	if stream == nil {
		return true
	}
	select {
	case <-stream.withdrawn:
		return true
	default:
		return false
	}
}

func (b *Broker) fresh(
	ctx context.Context,
	view rulingView,
	stream *waiter,
	id string,
) (fleet.InventoryVersion, fleet.Diagnostic) {
	var empty fleet.InventoryVersion
	if withdrawn(stream) || stream.req.Fleet.Binding == nil {
		return empty, fleet.Diagnostic{
			Code:    "unavailable",
			Field:   "binding",
			Summary: "live binding and inventory required",
		}
	}
	if stream.req.Fleet.RelocationProbe {
		return empty, fleet.Diagnostic{
			Code:    "locality",
			Field:   "relocation",
			Summary: "Synthetic site-bound relocation request; no dispatch or fallback permitted",
		}
	}
	binding := *stream.req.Fleet.Binding
	binder, err := b.authority(ctx, stream.req)
	request := historyFor(view.state, id).Request
	if err != nil || binder.inventory == nil || request == nil || !slices.Equal(request.Argv, stream.req.Command) ||
		binder.Revalidate(ctx, binding, request) != nil {
		return empty, fleet.Diagnostic{Code: changedCode, Field: "pins", Summary: "request or pins changed"}
	}
	version, err := binder.inventory(ctx, binding, b.now())
	if err != nil || version.Version == "" || version.Inventory.StoreUnavailable {
		return empty, fleet.Diagnostic{Code: "missing", Field: "inventory", Summary: "fresh private inventory required"}
	}
	if !proto.Equal(version.Inventory.Policy, request.Pins.Policy) {
		return empty, fleet.Diagnostic{Code: changedCode, Field: "policy", Summary: "controller policy changed"}
	}
	version.Inventory.Facts.AsOf = b.now()
	return version, fleet.Diagnostic{}
}

func (b *Broker) checkSelection(
	view rulingView,
	stream *waiter,
	inventory fleet.InventoryVersion,
	place fleet.Placement,
	own string,
) selection {
	request := historyFor(view.state, stream.id).Request
	candidate, ok := inventory.Routes[place.RouteID]
	if !ok || place.RouteID == "" || !proto.Equal(candidate.Origin, request.Origin) ||
		!proto.Equal(candidate.Destination, place.Destination) ||
		!slices.Equal(candidate.DeviceIDs, place.DeviceIDs) {
		return blockedSelection("route", "exact destination, origin and devices required")
	}
	local := proto.Equal(request.Origin, place.Destination)
	if local && stream.req.RemoteOnly {
		return blockedSelection("locality", "remote-only request cannot run on its origin")
	}
	if !local && request.OriginOnly {
		return blockedSelection("locality", "origin-only request")
	}
	route, ok := executable(stream.req, candidate.Route, local)
	if !ok {
		return blockedSelection("route", "no unique executable route")
	}
	candidate.Inventory = inventory.Inventory
	for _, member := range place.Members {
		candidate.Profile.Exclusive.Resources = append(slices.Clone(candidate.Profile.Exclusive.Resources), member.Name)
	}
	candidate.Profile.Minimum = dimensions(request.Minimum)
	var sample fleet.Observation
	for _, machine := range inventory.Inventory.Facts.Machines {
		if proto.Equal(machine.Machine, place.Destination) {
			sample = machine
		}
	}
	if !authorizedMembers(candidate, stream.req, place, sample.Host) {
		return blockedSelection("pools", "member outside authorized pool or request")
	}
	active := view.account(&candidate, own, stream.req.Project, sample.Host)
	return b.packSelection(stream, candidate, place, route, sample, active)
}

func (b *Broker) packSelection(
	stream *waiter,
	candidate fleet.Candidate,
	place fleet.Placement,
	route Route,
	sample fleet.Observation,
	active []fleet.Allocation,
) selection {
	var checked fleet.Check
	var charge fleet.Allocation
	if admission := stream.req.Fleet.Client; admission != nil {
		if sample.Host != admission.Lease.Process.Host || candidate.RequestID != stream.id ||
			candidate.RouteID != place.RouteID ||
			route.Runner != "" ||
			route.MachineEnv != "" ||
			!slices.Equal(route.Argv, stream.req.Command) {
			return blockedSelection("client", "exact local command and route required")
		}
		checked, charge = b.rulings.ClientAuthority.Pack(*admission, candidate, active)
		if !checked.Satisfied && len(checked.Findings) == 0 {
			return blockedSelection("client", "local constraints refused placement")
		}
	} else {
		checked, charge = (fleet.Constraints{}).Pack(candidate, active)
	}
	return selection{
		route:     route,
		host:      sample.Host,
		exclusive: candidate.Profile.Exclusive,
		charge:    charge,
		findings:  checked.Findings,
		eligible: fleet.EligiblePlacement{
			Placement: place,
			Route:     candidate.Route,
			Usable:    checked.Usable,
			Free:      checked.Free,
			Devices:   sample.Devices,
			Heaps:     sample.Heaps,
			Freshness: sample.Freshness,
		},
	}
}

func executable(req Request, route fleet.Route, local bool) (Route, bool) {
	// A kindless shell client executes its exact argv on the origin.
	if local && req.Kind == "" && len(req.Routes) == 1 && req.Routes[0].Runner == "" &&
		slices.Equal(req.Routes[0].Argv, req.Command) {
		return req.Routes[0], true
	}
	var selected Route
	for _, item := range req.Routes {
		if item.Runner == route.Name && slices.Contains(item.Classes, route.Class) {
			if selected.Runner != "" {
				return Route{}, false
			}
			selected = item
		}
	}
	return selected, local || selected.Runner != ""
}

func authorizedMembers(candidate fleet.Candidate, req Request, place fleet.Placement, host string) bool {
	if !slices.ContainsFunc(
		selections(req),
		func(members []fleet.Member) bool { return slices.Equal(members, place.Members) },
	) {
		return false
	}
	for _, member := range place.Members {
		if member.Host != host || !slices.ContainsFunc(candidate.Inventory.Pools, func(pool fleet.Pool) bool {
			return pool.Host == host && pool.Name == member.Pool && slices.Contains(pool.Members, member.Name)
		}) {
			return false
		}
	}
	return true
}

func (view rulingView) account(candidate *fleet.Candidate, own, project, host string) []fleet.Allocation {
	facts := &candidate.Inventory.Facts
	facts.Leases = slices.DeleteFunc(
		slices.Clone(facts.Leases),
		func(record *fleetv1.FleetRecord) bool { return own != "" && record.GetRecordId() == own },
	)
	facts.PoolHolds = slices.Clone(facts.PoolHolds)
	for _, hold := range view.state.OperatorHolds {
		facts.PoolHolds = append(
			facts.PoolHolds,
			fleet.PoolHold{Host: hold.Host, Member: hold.Member, OtherProject: true},
		)
	}
	var active []fleet.Allocation
	for _, load := range view.loads {
		if own != "" && load.lease.GetRecordId() == own {
			continue
		}
		for _, member := range load.row.Members {
			facts.PoolHolds = append(
				facts.PoolHolds,
				fleet.PoolHold{Host: member.Host, Member: member.Member, OtherProject: load.row.Project != project},
			)
		}
		if load.lease == nil {
			if load.row.Host == host && candidate.Profile.Exclusive.Host {
				facts.Leases = append(
					facts.Leases,
					&fleetv1.FleetRecord{
						Body: &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{Machine: candidate.Destination}},
					},
				)
			}
			continue
		}
		facts.Leases = append(facts.Leases, load.lease)
		if proto.Equal(load.lease.GetLease().Machine, candidate.Destination) {
			active = append(active, load.charge)
		}
	}
	return active
}

func samePlace(left, right fleet.Placement) bool {
	return left.RouteID == right.RouteID && left.HolderID == right.HolderID &&
		proto.Equal(left.Destination, right.Destination) &&
		slices.Equal(left.Members, right.Members) &&
		slices.Equal(left.DeviceIDs, right.DeviceIDs)
}

func applies(scope fleet.HoldScope, project, id string, place fleet.Placement, exclusive fleet.Exclusive) bool {
	return (scope.Project == "" || scope.Project == project) && (scope.RequestID == "" || scope.RequestID == id) &&
		(scope.Machine == nil || proto.Equal(scope.Machine, place.Destination)) &&
		(scope.DeviceID == "" || slices.Contains(place.DeviceIDs, scope.DeviceID)) &&
		(scope.Member == nil || slices.Contains(place.Members, *scope.Member)) &&
		(scope.Resource == "" || slices.Contains(exclusive.Resources, scope.Resource))
}

func excepted(batch fleet.Batch, version fleet.RequestVersion, hold string) bool {
	return slices.ContainsFunc(batch.Actions, func(action fleet.Action) bool {
		return action.Kind == fleet.Exception && action.Target != nil && *action.Target == version &&
			action.HoldID == hold
	})
}

func (b *Broker) recheck(ctx context.Context, view rulingView, use fleet.Use, batch fleet.Batch) selection {
	id := use.Version.RequestID
	stream := view.streams[id]
	version, failure := b.fresh(ctx, view, stream, id)
	if failure.Code != "" {
		return selection{findings: []fleet.Diagnostic{failure}}
	}
	chosen := b.checkSelection(view, stream, version, use.Placement, use.Attempt.LeaseID)
	if len(chosen.findings) > 0 {
		return chosen
	}
	if use.Placement.HolderID != holderToken(use.Snapshot.ID, id, version.Version) {
		return blockedSelection("inventory", "private facts version changed")
	}
	for _, hold := range view.state.Holds {
		if applies(hold.Scope, stream.req.Project, id, use.Placement, chosen.exclusive) &&
			!excepted(batch, use.Version, hold.ID) {
			return blockedSelection("hold", "Warden hold requires a named exception")
		}
	}
	return chosen
}

// Apply validates outside the lock. The writer compares the immutable board
// again after every probe; a losing proposal publishes no partial effects.
func (b *Broker) Apply(ctx context.Context, batch fleet.Batch) (fleet.Effects, error) {
	view, err := b.rulingView(ctx)
	if err != nil {
		return fleet.Effects{}, err
	}
	if batch.Snapshot.Generation != view.state.Generation {
		return stale("queue or reservation changed")
	}
	page, err := b.FleetPage(ctx, fleet.PageRequest{Snapshot: batch.Snapshot})
	if err != nil {
		return fleet.Effects{}, err
	}
	plan := proposal{
		view:     view,
		page:     page,
		decision: store.FleetDecision{ID: rand.Text(), Batch: batch, Allocations: make(map[string]fleet.Allocation)},
	}
	plan.change = store.FleetCommit{ExpectedGeneration: &view.state.Generation, Decision: &plan.decision}
	if err = plan.controls(b.now()); err != nil {
		return stale(err.Error())
	}
	for _, action := range batch.Actions {
		if action.Kind != fleet.Admit {
			continue
		}
		checked := b.checkAction(ctx, &plan, action)
		if len(checked.findings) > 0 {
			return changed(checked.findings)
		}
		plan.reserve(ctx, b, action, checked)
	}
	plan.decision.Decided = b.now()
	if err = plan.targets(); err != nil {
		return stale(err.Error())
	}
	if stopErr := b.stageStops(ctx, &plan); stopErr != nil {
		return fleet.Effects{}, stopErr
	}
	if err = b.publish(ctx, &plan); err != nil {
		if errors.Is(err, fleet.ErrStaleRuling) || errors.Is(err, store.ErrMemberGranted) {
			return stale("stale, cancelled or conflicting reservation")
		}
		return fleet.Effects{}, err
	}
	b.notify(ctx, plan.change.Reasons)
	var stops []error
	for _, claim := range plan.change.Claims {
		stops = append(stops, b.dispatchShed(ctx, claim, b.rulings.Current))
	}
	return fleet.Effects{DecisionID: plan.decision.ID, Uses: plan.uses}, errors.Join(stops...)
}

func (b *Broker) stageStops(ctx context.Context, plan *proposal) error {
	// Stage ownership alongside holds and reservations, never as a
	// second transaction against an already acknowledged decision.
	for i, action := range plan.decision.Batch.Actions {
		if action.Kind != fleet.Shed {
			continue
		}
		at := slices.IndexFunc(plan.view.state.Holds, func(h fleet.WardenHold) bool { return h.ID == action.HoldID })
		if at < 0 {
			return fmt.Errorf("shed needs an active hold: %w", fleet.ErrStaleRuling)
		}
		id := fmt.Sprintf("relief/%s/%d", plan.decision.ID, i)
		if err := b.stageShed(
			ctx,
			plan.view.state,
			&plan.change,
			plan.view.state.Holds[at],
			action,
			id,
			b.rulings.Current,
		); err != nil {
			return err
		}
	}
	return nil
}

type proposal struct {
	view     rulingView
	page     fleet.BoardPage
	decision store.FleetDecision
	change   store.FleetCommit
	uses     []fleet.Use
	choices  map[string]selection
}

func (plan *proposal) controls(now time.Time) error {
	plan.choices = make(map[string]selection)
	for _, action := range plan.decision.Batch.Actions {
		if err := plan.control(action, now); err != nil {
			return err
		}
	}
	return nil
}

func validateAction(action fleet.Action, now time.Time) error {
	switch {
	case strings.TrimSpace(action.Reason) == "":
		return errors.New("reason required")
	case action.NextLook != nil && !action.NextLook.After(now):
		return errors.New("future look required")
	case action.Kind == fleet.Decline && strings.TrimSpace(action.Remedy) == "":
		return errors.New("decline needs remedy")
	case action.Kind == fleet.Admit && (action.Target == nil || action.Placement == nil):
		return errors.New("exact admission required")
	}
	return nil
}

func (plan *proposal) control(action fleet.Action, now time.Time) error {
	if validationErr := validateAction(action, now); validationErr != nil {
		return validationErr
	}
	switch action.Kind {
	case fleet.Look, fleet.Hold, fleet.Defer:
		if action.NextLook == nil {
			return errors.New("missing next look")
		}
		if err := plan.follow(action, now); err != nil {
			return err
		}
	case fleet.Lift:
		if !plan.hasHold(action.HoldID) {
			return errors.New("unknown hold")
		}
		plan.change.LiftIDs = append(plan.change.LiftIDs, action.HoldID)
		plan.view.state.Holds = slices.DeleteFunc(
			slices.Clone(plan.view.state.Holds),
			func(hold fleet.WardenHold) bool { return hold.ID == action.HoldID },
		)
	case fleet.Exception:
		if !plan.hasHold(action.HoldID) || action.Target == nil ||
			!slices.ContainsFunc(plan.decision.Batch.Actions, func(other fleet.Action) bool {
				return other.Kind == fleet.Admit && other.Target != nil && *other.Target == *action.Target
			}) {
			return errors.New("exception needs a named hold and admission")
		}
	case fleet.Decline, fleet.Admit, fleet.Shed:
		// Validated above; targets are fenced together after probing.
	case fleet.Reconcile:
		plan.change.Reasons = append(plan.change.Reasons, eventAt(now, fleet.Distress, "reconcile", action.Reason))
	default:
		return errors.New("unsupported fleet action")
	}
	return nil
}

func (plan *proposal) hasHold(id string) bool {
	return slices.ContainsFunc(plan.view.state.Holds, func(hold fleet.WardenHold) bool { return hold.ID == id })
}

func (plan *proposal) follow(action fleet.Action, now time.Time) error {
	look := eventAt(now, fleet.Distress, "look", action.Reason)
	look.Due = *action.NextLook
	look.Request = action.Target
	if action.Kind == fleet.Defer {
		look.Lane = fleet.Arrival
	}
	plan.change.Reasons = append(plan.change.Reasons, look)
	if action.Kind != fleet.Hold {
		return nil
	}
	if !validReliefScope(action.Scope) || action.HoldID == "" ||
		plan.hasHold(action.HoldID) {
		return errors.New("invalid hold identity or scope")
	}
	hold := fleet.WardenHold{
		ID:         action.HoldID,
		DecisionID: plan.decision.ID,
		Reason:     action.Reason,
		LookID:     look.ID,
		Scope:      *action.Scope,
	}
	plan.change.Holds = append(plan.change.Holds, hold)
	plan.view.state.Holds = append(plan.view.state.Holds, hold)
	return nil
}

func (b *Broker) checkAction(ctx context.Context, plan *proposal, action fleet.Action) selection {
	version := *action.Target
	for _, item := range plan.page.Waiting {
		if item.Version != version {
			continue
		}
		for _, offered := range item.Eligible {
			if !samePlace(offered.Placement, *action.Placement) {
				continue
			}
			use := fleet.Use{Snapshot: plan.page.Snapshot, Version: version, Placement: *action.Placement}
			checked := b.recheck(ctx, plan.view, use, plan.decision.Batch)
			if len(checked.findings) == 0 && checked.eligible.Route != offered.Route {
				return blockedSelection("route", "executable route changed")
			}
			return checked
		}
	}
	return blockedSelection("placement", "not an eligible selection on this snapshot")
}

func (plan *proposal) reserve(ctx context.Context, broker *Broker, action fleet.Action, checked selection) {
	id := action.Target.RequestID
	stream := plan.view.streams[id]
	req := stream.req
	place := *action.Placement
	owner := fleet.AttemptFence{
		RequestID: id,
		AttemptID: rand.Text(),
		GrantID:   rand.Text(),
		LeaseID:   rand.Text(),
		HolderID:  place.HolderID,
		Machine:   place.Destination,
	}
	use := fleet.Use{
		Snapshot:   plan.page.Snapshot,
		DecisionID: plan.decision.ID,
		Version:    *action.Target,
		Placement:  place,
		Attempt:    owner,
	}
	row := store.GrantRow{
		ID:          owner.GrantID,
		Host:        checked.host,
		Project:     req.Project,
		Holder:      req.Holder,
		ClientPID:   req.ClientPID,
		ClientHost:  broker.hostOr(req.ClientHost),
		ClientStart: broker.clientStartOf(ctx, req),
		Pools:       stream.poolsJSON,
		Command:     req.Command,
		Kind:        string(req.Kind),
		Granted:     broker.now(),
	}
	// A remote shell's start tick comes from its authenticated origin,
	// verified again by the binder before consumption, not our local /proc.
	if req.Kind == "" && req.Fleet.Binding.Checkout.Start > 0 {
		row.ClientStart = req.Fleet.Binding.Checkout.Start
	}
	for _, member := range place.Members {
		row.Members = append(row.Members, store.GrantMember{Host: member.Host, Pool: member.Pool, Member: member.Name})
	}
	plan.change.Reserve = append(plan.change.Reserve, row)
	plan.uses = append(plan.uses, use)
	plan.choices[id] = checked
	plan.decision.Allocations[owner.LeaseID] = checked.charge
	if a := req.Fleet.Client; a != nil {
		if plan.decision.Clients == nil {
			plan.decision.Clients = make(map[string]fleet.ClientLease)
		}
		plan.decision.Clients[owner.LeaseID] = a.Lease
	} else if broker.rulings.joined {
		if plan.decision.Managed == nil {
			plan.decision.Managed = make(map[string]bool)
		}
		plan.decision.Managed[owner.LeaseID] = req.Fleet.Restartable
	}
	plan.view.loads = append(
		plan.view.loads,
		reservationLoad{row: row, charge: checked.charge, lease: leaseRecord(use, checked, "", "", row.Granted)},
	)
}

func leaseRecord(use fleet.Use, checked selection, ruling, prior string, now time.Time) *fleetv1.FleetRecord {
	owner := use.Attempt
	record := recordFor(owner.RequestID, now)
	record.RecordId = owner.LeaseID
	record.SupersedesRecordId = prior
	record.Body = &fleetv1.FleetRecord_Lease{
		Lease: &fleetv1.FleetLease{
			RulingId:      ruling,
			GrantId:       owner.GrantID,
			HolderId:      owner.HolderID,
			Machine:       owner.Machine,
			DeviceIds:     use.Placement.DeviceIDs,
			ExclusiveHost: checked.exclusive.Host,
			Resources:     checked.exclusive.Resources,
		},
	}
	return record
}

func (plan *proposal) targets() error {
	seen := make(map[string]bool)
	for _, action := range plan.decision.Batch.Actions {
		if action.Kind != fleet.Admit && action.Kind != fleet.Decline && action.Kind != fleet.Defer {
			continue
		}
		if action.Target == nil {
			return errors.New("missing request")
		}
		version := *action.Target
		id := version.RequestID
		entry := entryFor(plan.view.state, id)
		if seen[id] || entry.Version != version || entry.State != store.FleetWaiting {
			return fleet.ErrStaleRuling
		}
		seen[id] = true
		target := store.FleetTarget{Version: version, Latency: max(0, plan.decision.Decided.Sub(entry.Arrived))}
		state := store.FleetWaiting
		decision := fleetv1.FleetDecision_FLEET_DECISION_HOLD
		if action.Kind == fleet.Admit {
			state = store.FleetReserved
			decision = fleetv1.FleetDecision_FLEET_DECISION_GRANT
		}
		if action.Kind == fleet.Decline {
			state = store.FleetDeclined
			decision = fleetv1.FleetDecision_FLEET_DECISION_DECLINE
		}
		if entry.Diagnostic == nil {
			target.RulingID = plan.appendRuling(action, decision)
		}
		plan.decision.Targets = append(plan.decision.Targets, target)
		plan.change.Changes = append(
			plan.change.Changes,
			store.FleetChange{Expected: version, State: state, PreviousAttemptID: entry.PreviousAttemptID},
		)
	}
	return nil
}

func (plan *proposal) appendRuling(action fleet.Action, decision fleetv1.FleetDecision) string {
	id := action.Target.RequestID
	now := plan.decision.Decided
	board := recordFor(id, now)
	generation := uint64(max(0, plan.page.Snapshot.Generation))
	board.Body = &fleetv1.FleetRecord_Board{
		Board: &fleetv1.FleetBoard{Generation: generation, RequestIds: []string{id}},
	}
	ruling := recordFor(id, now)
	ruling.Body = &fleetv1.FleetRecord_Ruling{
		Ruling: &fleetv1.FleetRuling{
			BoardId:         board.RecordId,
			BoardGeneration: generation,
			Explanation:     action.Reason,
			Decision:        decision,
		},
	}
	records := []*fleetv1.FleetRecord{board, ruling}
	if action.Kind == fleet.Defer {
		look := recordFor(id, now)
		look.Body = &fleetv1.FleetRecord_NextLook{
			NextLook: &fleetv1.FleetNextLook{
				RulingId:    ruling.RecordId,
				Due:         timestamppb.New(*action.NextLook),
				Explanation: action.Reason,
			},
		}
		hold := recordFor(id, now)
		hold.Body = &fleetv1.FleetRecord_Hold{
			Hold: &fleetv1.FleetHold{RulingId: ruling.RecordId, NextLookId: look.RecordId, Explanation: action.Reason},
		}
		records = append(records, look, hold)
	}
	if action.Kind == fleet.Admit {
		var prior string
		for _, record := range historyFor(plan.view.state, id).Records {
			if record.GetLease() != nil {
				prior = record.RecordId
			}
		}
		index := slices.IndexFunc(plan.uses, func(use fleet.Use) bool { return use.Version.RequestID == id })
		use := plan.uses[index]
		owner := use.Attempt
		attempt := recordFor(id, now)
		attempt.RecordId = owner.AttemptID
		attempt.Body = &fleetv1.FleetRecord_Attempt{
			Attempt: &fleetv1.FleetAttempt{
				GrantId:  owner.GrantID,
				HolderId: owner.HolderID,
				Machine:  owner.Machine,
				LeaseId:  owner.LeaseID,
			},
		}
		records = append(records, leaseRecord(use, plan.choices[id], ruling.RecordId, prior, now), attempt)
	}
	plan.change.Appends = append(
		plan.change.Appends,
		fleet.Append{RequestID: id, ExpectedSequence: action.Target.Sequence, Records: records},
	)
	return ruling.RecordId
}

func (b *Broker) publish(ctx context.Context, plan *proposal) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.readyLocked(); err != nil {
		return err
	}
	for _, target := range plan.decision.Targets {
		stream := plan.view.streams[target.Version.RequestID]
		if stream != nil && (withdrawn(stream) || !slices.Contains(b.waiting, stream)) {
			return fleet.ErrStaleRuling
		}
	}
	for _, claim := range plan.change.Claims {
		if live := b.attached[claim.Attempt.GrantID]; live == nil || live.stopping || withdrawn(live) {
			return fleet.ErrStaleRuling
		}
	}
	if err := b.commit(ctx, plan.change); err != nil {
		return err
	}
	for i, use := range plan.uses {
		id := use.Version.RequestID
		b.deliverLocked(ctx, plan.view.streams[id], use, plan.choices[id], plan.change.Reserve[i])
	}
	for _, action := range plan.decision.Batch.Actions {
		if action.Kind != fleet.Decline {
			continue
		}
		if stream := plan.view.streams[action.Target.RequestID]; stream != nil {
			b.failLocked(ctx, stream, fmt.Errorf("%w: %s; %s", ErrRefused, action.Reason, action.Remedy))
		}
	}
	b.forgetLocked()
	return nil
}

func (b *Broker) deliverLocked(
	ctx context.Context,
	stream *waiter,
	use fleet.Use,
	checked selection,
	row store.GrantRow,
) {
	placed := Candidate{Machine: checked.host, Class: checked.eligible.Route.Class, Runner: checked.route.Runner}
	if stream.req.Fleet.Client != nil {
		placed.Machine = use.Attempt.Machine.GetMachineId()
	}
	grant := &Grant{
		ID:        row.ID,
		Placed:    placed,
		QueuedAt:  stream.queuedAt,
		GrantedAt: row.Granted,
		Fleet:     &Reservation{Use: use, Route: checked.route, Check: b.BeforeStart},
	}
	for _, member := range use.Placement.Members {
		item := Member(member)
		rec := b.pools[item.poolOf()].members[item.Name]
		rec.grant = row.ID
		rec.project = row.Project
		grant.Members = append(grant.Members, item)
	}
	stream.grant = grant
	stream.placed = placed
	stream.grantedAt = row.Granted
	stream.clientStart = row.ClientStart
	stream.clientOwned = stream.req.Fleet.Client != nil
	stream.stop = make(chan struct{})
	stream.requeued = make(chan struct{})
	b.attached[row.ID] = stream
	b.dequeueLocked(ctx, stream)
	close(stream.decided)
}

// BeforeStart consumes the exact committed reservation once. Nothing remote
// runs in the final compare-and-advance critical section.
func (b *Broker) BeforeStart(ctx context.Context, use fleet.Use) error {
	view, err := b.rulingView(ctx)
	if err != nil {
		return err
	}
	owner := ownerOf(view.state, use.Attempt.GrantID)
	exact := useFor(view.state, owner)
	entry := entryFor(view.state, use.Version.RequestID)
	if entry.State != store.FleetReserved || !store.SameAttempt(owner, use.Attempt) || exact.Snapshot != use.Snapshot ||
		exact.Version != use.Version ||
		exact.DecisionID != use.DecisionID ||
		!samePlace(use.Placement, exact.Placement) {
		return fleet.ErrStaleRuling
	}
	index := slices.IndexFunc(
		view.state.Decisions,
		func(item store.FleetDecision) bool { return item.ID == use.DecisionID },
	)
	if index < 0 {
		return fleet.ErrStaleRuling
	}
	decision := view.state.Decisions[index]
	checked := b.recheck(ctx, view, use, decision.Batch)
	if len(checked.findings) > 0 {
		_, err = changed(checked.findings)
		return b.rejectStart(ctx, use.Version, checked.findings[0], err)
	}
	if !sameCharge(checked.charge, decision.Allocations[owner.LeaseID]) {
		return b.rejectStart(ctx, use.Version, fleet.Diagnostic{}, fleet.ErrStaleRuling)
	}
	if err = b.checkUse(ctx, view.streams[owner.RequestID].req.Fleet, decision, use); err != nil {
		return b.rejectStart(ctx, use.Version, fleet.Diagnostic{}, err)
	}
	return b.startChecked(ctx, view, entry, use)
}

// Registration is inert. A lost confirmation after consume leaves a started
// lease for inspection, even when Acquire never delivered the grant.
func (b *Broker) startChecked(ctx context.Context, view rulingView, entry store.FleetQueueEntry, use fleet.Use) error {
	owner := use.Attempt
	client := view.streams[owner.RequestID].req.Fleet.Client
	lifecycle := b.rulings.ClientCustody.Lifecycle
	if client == nil || lifecycle == nil {
		return b.consume(ctx, view, owner, entry)
	}
	grant := ClientGrant{Lease: client.Lease, Use: use}
	if err := lifecycle.Register(ctx, *client, grant); err != nil {
		return b.rejectStart(ctx, use.Version, fleet.Diagnostic{}, err)
	}
	if err := b.consume(ctx, view, owner, entry); err != nil {
		return err
	}
	if err := lifecycle.Confirm(ctx, *client, grant); err != nil {
		return fmt.Errorf("confirm started client: %w", err)
	}
	return nil
}

func (b *Broker) checkUse(
	ctx context.Context,
	occurrence *Occurrence,
	decision store.FleetDecision,
	use fleet.Use,
) error {
	lease, client := decision.Clients[use.Attempt.LeaseID]
	if client || occurrence.Client != nil {
		if occurrence.Client == nil || lease != occurrence.Client.Lease ||
			b.rulings.ClientAuthority.BeforeUse(ctx, *occurrence.Client, *occurrence.Binding, use) != nil {
			return fleet.ErrStaleRuling
		}
	} else if b.rulings.PreStart != nil {
		if err := b.rulings.PreStart(ctx, use); err != nil {
			return fmt.Errorf("pre-start: %w", err)
		}
	}
	return nil
}

func (b *Broker) consume(
	ctx context.Context,
	view rulingView,
	owner fleet.AttemptFence,
	entry store.FleetQueueEntry,
) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	stream := view.streams[owner.RequestID]
	if b.closed || withdrawn(stream) || stream.stopping || b.attached[owner.GrantID] != stream || ctx.Err() != nil {
		return fleet.ErrStaleRuling
	}
	return b.commit(
		ctx,
		store.FleetCommit{
			ExpectedGeneration: &view.state.Generation,
			Changes: []store.FleetChange{
				{Expected: entry.Version, State: store.FleetStarted, PreviousAttemptID: entry.PreviousAttemptID},
			},
		},
	)
}

func sameCharge(left, right fleet.Allocation) bool {
	return left.CPU == right.CPU && left.RAM == right.RAM && left.Devices == right.Devices &&
		maps.Equal(left.Heaps, right.Heaps)
}

package enginehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// All indexes are local to the original, fully paged board. In particular,
// zero selects the first offer. Absence must never select it.
type fleetSelection struct {
	Kind      fleet.ActionKind     `json:"kind"`
	Reason    string               `json:"reason"`
	Target    *int                 `json:"target,omitempty"`
	Placement *int                 `json:"placement,omitempty"`
	Remedy    *string              `json:"remedy,omitempty"`
	Hold      *int                 `json:"hold,omitempty"`
	Scope     *fleetScopeSelection `json:"scope,omitempty"`
	Victim    *int                 `json:"victim,omitempty"`
	NextLook  *time.Time           `json:"nextLook,omitempty"`
}

type fleetScopeSelection struct {
	Fleet    bool    `json:"fleet,omitempty"`
	Project  *string `json:"project,omitempty"`
	Resource *string `json:"resource,omitempty"`
	Refs     []int   `json:"refs,omitempty"`
}

type fleetCapacitySelection struct {
	Choice   FleetChoice `json:"choice"`
	Reason   string      `json:"reason"`
	NextLook int         `json:"nextLook"`
	Class    *int        `json:"class,omitempty"`
	Instance *int        `json:"instance,omitempty"`
	Cause    string      `json:"cause,omitempty"`
	Tell     string      `json:"tell,omitempty"`
	Cleared  bool        `json:"cleared,omitempty"`
}

type fleetProposal struct {
	Status   string           `json:"status"`
	Actions  []fleetSelection `json:"actions,omitempty"`
	Ack      []int            `json:"ack,omitempty"`
	Capacity json.RawMessage  `json:"capacity,omitempty"`
	Detail   *fleetDetail     `json:"detail,omitempty"`
}

func offeredIndex(i, n int) bool { return i >= 0 && i < n }

func (view *fleetView) resolveProposal(value json.RawMessage) (fleetAnswer, error) {
	var proposal fleetProposal
	var answer fleetAnswer
	if err := json.Unmarshal(value, &proposal); err != nil {
		return answer, fmt.Errorf("decode fleet selections: %w", err)
	}
	answer.Status, answer.Snapshot, answer.Detail = proposal.Status, view.Snapshot, proposal.Detail
	if proposal.Detail != nil && (proposal.Actions != nil || proposal.Ack != nil || proposal.Capacity != nil) {
		return answer, errors.New("ask for detail separately from decisions")
	}
	for _, i := range proposal.Ack {
		if !offeredIndex(i, len(view.Reasons)) {
			return answer, fmt.Errorf("unknown reasons index %d", i)
		}
		answer.Ack = append(answer.Ack, view.Reasons[i].ID)
	}
	holds := make([]string, 0, len(view.Holds))
	for _, h := range view.Holds {
		holds = append(holds, h.ID)
	}
	for i, selection := range proposal.Actions {
		action, err := view.resolveAction(selection, holds)
		if err != nil {
			return answer, fmt.Errorf("action %d: %w", i, err)
		}
		if action.Kind == fleet.Hold {
			action.HoldID = fmt.Sprintf("hold/%s/%d", view.Snapshot.ID, i)
			holds = append(holds, action.HoldID)
		}
		answer.Actions = append(answer.Actions, action)
	}
	if proposal.Capacity != nil {
		choice, err := view.resolveCapacity(proposal.Capacity)
		if err != nil {
			return answer, err
		}
		answer.Choice = &choice
	}
	return answer, nil
}

func (view *fleetView) resolveAction(s fleetSelection, holds []string) (fleet.Action, error) {
	a := fleet.Action{Kind: s.Kind, Reason: s.Reason, NextLook: s.NextLook}
	if err := view.resolveTarget(s, &a); err != nil {
		return a, err
	}
	if s.Remedy != nil {
		if s.Kind != fleet.Decline {
			return a, errors.New("only decline takes remedy")
		}
		a.Remedy = *s.Remedy
	}
	if s.Hold != nil {
		if s.Kind == fleet.Hold || !offeredIndex(*s.Hold, len(holds)) {
			return a, errors.New("select an active Warden hold")
		}
		a.HoldID = holds[*s.Hold]
	}
	if s.Scope != nil {
		scope, err := view.resolveScope(*s.Scope)
		if err != nil {
			return a, err
		}
		a.Scope = &scope
	}
	if s.Victim != nil {
		if !offeredIndex(*s.Victim, len(view.Running)) {
			return a, errors.New("select a restartable attempts index")
		}
		a.Victim = &view.Running[*s.Victim].Use.Attempt
	}
	return a, nil
}

func (view *fleetView) resolveTarget(s fleetSelection, a *fleet.Action) error {
	if s.Target == nil {
		if s.Placement != nil {
			return errors.New("placement needs a target")
		}
		return nil
	}
	if !offeredIndex(*s.Target, len(view.Waiting)) {
		return errors.New("unknown waiting index")
	}
	wait := &view.Waiting[*s.Target]
	a.Target = &wait.Version
	if s.Placement == nil {
		return nil
	}
	if !offeredIndex(*s.Placement, len(wait.Eligible)) {
		return errors.New("select an exact eligible placement for this target")
	}
	a.Placement = &wait.Eligible[*s.Placement].Placement
	return nil
}

func (view *fleetView) resolveCapacity(raw json.RawMessage) (FleetWardenReturn, error) {
	var s fleetCapacitySelection
	if err := json.Unmarshal(raw, &s); err != nil {
		return FleetWardenReturn{}, fmt.Errorf("read capacity selection: %w", err)
	}
	ret := FleetWardenReturn{
		Status:   verdictDone,
		Choice:   s.Choice,
		Reason:   s.Reason,
		NextLook: s.NextLook,
		Cause:    s.Cause,
		Tell:     s.Tell,
		Cleared:  s.Cleared,
	}
	if err := fleetFields(raw, ret.Choice); err != nil {
		return ret, err
	}
	if s.Class != nil {
		if !offeredIndex(*s.Class, len(view.capacity.Classes)) {
			return ret, ErrFleetUnknownClass
		}
		ret.Class = view.capacity.Classes[*s.Class].Name
	}
	if s.Instance != nil {
		if !offeredIndex(*s.Instance, len(view.capacity.Instances)) {
			return ret, ErrFleetUnknownInstance
		}
		ret.Instance = view.capacity.Instances[*s.Instance].Name
	}
	return ret, nil
}

// Each selectable scope contributes one restriction. A device always carries
// its machine incarnation. Never silently discard a restriction or widen it.
func (view *fleetView) resolveScope(s fleetScopeSelection) (fleet.HoldScope, error) {
	scope := fleet.HoldScope{Fleet: s.Fleet}
	if s.Project != nil {
		scope.Project = *s.Project
	}
	if s.Resource != nil {
		scope.Resource = *s.Resource
	}
	if (s.Project != nil && strings.TrimSpace(scope.Project) == "") ||
		(s.Resource != nil && strings.TrimSpace(scope.Resource) == "") {
		return scope, errors.New("omit blank scope names")
	}
	for _, i := range s.Refs {
		if !offeredIndex(i, len(view.scopes)) {
			return scope, fmt.Errorf("unknown scopes index %d", i)
		}
		ref := view.scopes[i]
		switch {
		case ref.Machine != nil && scope.Machine == nil:
			scope.Machine, scope.DeviceID = ref.Machine, ref.DeviceID
		case ref.Member != nil && scope.Member == nil:
			scope.Member = ref.Member
		case ref.RequestID != "" && scope.RequestID == "":
			scope.RequestID = ref.RequestID
		default:
			return scope, errors.New("use at most one request, machine or device, and member per scope")
		}
	}
	return scope, nil
}

type fleetScopeIndex struct {
	scopes []fleet.HoldScope
	seen   map[string]bool
}

func (index *fleetScopeIndex) add(scope fleet.HoldScope) {
	key := fleetJSON(scope)
	if !index.seen[key] {
		index.seen[key] = true
		index.scopes = append(index.scopes, scope)
	}
}

func (index *fleetScopeIndex) request(id string) {
	if id != "" {
		index.add(fleet.HoldScope{RequestID: id})
	}
}

func (index *fleetScopeIndex) machine(m *fleetv1.FleetMachine, devices []string) {
	if !fleetIdentity(m) {
		return
	}
	index.add(fleet.HoldScope{Machine: m})
	for _, id := range devices {
		if id != "" {
			index.add(fleet.HoldScope{Machine: m, DeviceID: id})
		}
	}
}

func (index *fleetScopeIndex) members(rows []fleet.Member) {
	for i := range rows {
		index.add(fleet.HoldScope{Member: &rows[i]})
	}
}

// Keep traversal order stable across pagination and re-adoption.
func (view *fleetView) indexScopes() {
	index := fleetScopeIndex{seen: make(map[string]bool)}
	for _, w := range view.Waiting {
		index.request(w.Version.RequestID)
		index.machine(w.Origin, nil)
		for _, route := range w.Eligible {
			place := route.Placement
			index.machine(place.Destination, place.DeviceIDs)
			index.members(place.Members)
			for _, d := range route.Devices {
				index.machine(place.Destination, []string{d.ID})
			}
		}
	}
	for _, r := range view.Running {
		index.request(r.Use.Attempt.RequestID)
		index.machine(r.Use.Attempt.Machine, r.Use.Placement.DeviceIDs)
		index.members(r.Use.Placement.Members)
	}
	for _, l := range view.Leases {
		index.request(l.RequestID)
		index.machine(l.Lease.GetMachine(), l.Lease.GetDeviceIds())
		index.members(l.Members)
	}
	for _, signal := range view.Signals {
		index.machine(signal.Destination, nil)
	}
	for _, h := range view.Holds {
		index.request(h.Scope.RequestID)
		index.machine(h.Scope.Machine, []string{h.Scope.DeviceID})
		if h.Scope.Member != nil {
			index.add(fleet.HoldScope{Member: h.Scope.Member})
		}
	}
	view.scopes = index.scopes
}

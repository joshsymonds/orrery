package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

// The board is immutable. The pin also binds the small set of legacy choices
// offered by the step; never recover those by taking a fresh board instead.
type fleetView struct {
	fleet.BoardPage
	pin          fleetPin
	scopes       []fleet.HoldScope
	storedSchema string
	capacity     fleetCapacity
}

type fleetCapacity struct {
	Classes   []grants.FleetBoardClass `json:"classes"`
	Instances []fleetInstanceName      `json:"instances"`
}

type fleetInstanceName struct {
	Name  string `json:"name"`
	Class string `json:"class"`
}

type fleetPin struct {
	Indexed  bool              `json:"indexed,omitempty"`
	Ref      fleet.SnapshotRef `json:"snapshot"`
	Capacity string            `json:"capacityDigest,omitempty"`
	Choices  []FleetChoice     `json:"choices,omitempty"`
	Shed     bool              `json:"canShed"`
}

type fleetAnswer struct {
	fleet.Batch
	Status string             `json:"status"`
	Choice *FleetWardenReturn `json:"capacity,omitempty"`
	Detail *fleetDetail       `json:"detail,omitempty"`
}

type fleetDetail struct {
	Section string `json:"section"`
	Index   int    `json:"index"`
	Offset  int    `json:"offset"`
}

func (f *FleetWarden) decisionCheck(view *fleetView) func(context.Context, json.RawMessage) []string {
	return func(ctx context.Context, value json.RawMessage) []string {
		answer, err := f.decodeDecision(view, value)
		if err != nil {
			return []string{err.Error()}
		}
		if answer.Detail != nil {
			if answer.Detail.Section == "guidance" {
				return []string{f.guidanceDetail(ctx, view, answer.Detail.Index)}
			}
			return []string{view.detail(*answer.Detail)}
		}
		if err = f.checkBatch(view, answer.Batch); err != nil {
			return []string{err.Error()}
		}
		return nil
	}
}

func (f *FleetWarden) decodeDecision(view *fleetView, value json.RawMessage) (fleetAnswer, error) {
	var answer fleetAnswer
	schema := view.storedSchema
	if view.pin.Indexed {
		if view.pin.Ref != view.Snapshot {
			return answer, fleet.ErrStaleRuling
		}
		schema = view.pin.schema()
	}
	if err := validateReturn(schema, value); err != nil {
		return answer, err
	}
	if view.pin.Indexed {
		var err error
		answer, err = view.resolveProposal(value)
		if err != nil {
			return answer, err
		}
	} else if err := json.Unmarshal(value, &answer); err != nil {
		return answer, fmt.Errorf("decode fleet decision: %w", err)
	}
	if answer.Snapshot != view.Snapshot {
		return answer, fleet.ErrStaleRuling
	}
	if answer.Detail != nil && (len(answer.Actions)+len(answer.Ack) != 0 || answer.Choice != nil) {
		return answer, errors.New("ask for detail separately from decisions")
	}
	if choice := answer.Choice; choice != nil {
		if err := f.checkChoice(view.pin, *choice, answer.Actions); err != nil {
			return answer, err
		}
		// The old protocol's seconds are a requested look, not an in-memory timer.
		due := f.cfg.Now().Add(time.Duration(choice.NextLook) * time.Second)
		answer.Actions = append(answer.Actions, fleet.Action{Kind: fleet.Look, NextLook: &due, Reason: choice.Reason})
	}
	return answer, nil
}

func (f *FleetWarden) checkChoice(pin fleetPin, choice FleetWardenReturn, actions []fleet.Action) error {
	if !slices.Contains(pin.Choices, choice.Choice) || f.cfg.Broker == nil || f.cfg.Owner == nil {
		return errors.New("fleet capacity or notice adapter unavailable")
	}
	if int64(choice.NextLook) > wardenMaxCheckSeconds || (choice.Cleared && choice.Choice == FleetTell) {
		return errors.New("invalid look or conflicting clear and tell")
	}
	board := f.cfg.Broker.FleetBoard()
	current, _ := f.choicePin(board)
	if !slices.Contains(current.Choices, choice.Choice) {
		return errors.New("fleet choice no longer authorized")
	}
	if (choice.Choice == FleetLaunch || choice.Choice == FleetRetire) && current.Capacity != pin.Capacity {
		return fleet.ErrStaleRuling
	}
	return scopedFleetChoice(board, choice, actions)
}

func scopedFleetChoice(board grants.FleetBoard, choice FleetWardenReturn, actions []fleet.Action) error {
	if choice.Choice == FleetRetire && slices.ContainsFunc(actions, func(action fleet.Action) bool {
		return action.Placement != nil && action.Placement.Destination.GetMachineId() == choice.Instance
	}) {
		return errors.New("cannot admit work to the instance being retired")
	}
	if choice.Choice == FleetLaunch && !slices.ContainsFunc(board.Classes, func(class grants.FleetBoardClass) bool {
		return class.Name == choice.Class && fleetLaunchAvailable(class)
	}) {
		return errors.New("class unavailable or at its launch limit")
	}
	return checkFleetChoiceFields(board, choice)
}

func checkFleetChoiceFields(board grants.FleetBoard, choice FleetWardenReturn) error {
	if (choice.Choice != FleetLaunch && choice.Class != "") || (choice.Choice != FleetRetire && choice.Instance != "") {
		return errors.New("class or instance outside choice scope")
	}
	if choice.Choice != FleetTell && choice.Choice != FleetReport && (choice.Cause != "" || choice.Tell != "") {
		return errors.New("notice outside choice scope")
	}
	return CheckFleetWardenReturn(board, choice)
}

// covered tracks what the answer actually addressed, not everything in the prompt.
func (view *fleetView) needsLook(batch fleet.Batch) bool {
	covered := make(map[string]bool)
	for _, action := range batch.Actions {
		if action.Kind == fleet.Look {
			return false
		}
		if action.Target != nil && action.Kind != fleet.Exception {
			covered[action.Target.RequestID] = true
		}
	}
	for _, wait := range view.Waiting {
		if !covered[wait.Version.RequestID] {
			return true
		}
	}
	for _, reason := range view.Reasons {
		if !reason.Due.After(view.AsOf) && !slices.Contains(batch.Ack, reason.ID) {
			return true
		}
	}
	return false
}

type fleetValidation struct {
	view       *fleetView
	now        time.Time
	canShed    bool
	decided    map[string]fleet.RequestVersion
	holds      map[string]*fleet.HoldScope
	touched    map[string]bool
	exceptions map[[2]string]bool
	victims    map[string]bool
}

func (f *FleetWarden) checkBatch(view *fleetView, batch fleet.Batch) error {
	if batch.Snapshot != view.Snapshot || batch.Snapshot.ID == "" {
		return fleet.ErrStaleRuling
	}
	if len(batch.Actions) == 0 {
		return errors.New("no fleet decision")
	}
	check := fleetValidation{
		view:    view,
		now:     f.cfg.Now(),
		canShed: f.cfg.Rulings.CanShed,
		decided: make(
			map[string]fleet.RequestVersion,
		),
		holds:      make(map[string]*fleet.HoldScope),
		touched:    make(map[string]bool),
		exceptions: make(map[[2]string]bool),
		victims:    make(map[string]bool),
	}
	for _, hold := range view.Holds {
		check.holds[hold.ID] = &hold.Scope
	}
	for index, action := range batch.Actions {
		if err := check.action(action); err != nil {
			return fmt.Errorf("action %d (%s): %w", index, action.Kind, err)
		}
	}
	if view.pin.Indexed {
		for key := range check.exceptions {
			if _, ok := check.decided[key[1]]; !ok {
				return errors.New("follow each exception with an admission")
			}
		}
	}
	return check.ack(batch.Ack)
}

func (check *fleetValidation) ack(ids []string) error {
	seen := make(map[string]bool)
	for _, id := range ids {
		index := slices.IndexFunc(check.view.Reasons, func(reason fleet.Reason) bool { return reason.ID == id })
		if id == "" || seen[id] || index < 0 {
			return fmt.Errorf("unknown or repeated reason %q", id)
		}
		seen[id] = true
		reason := check.view.Reasons[index]
		if reason.Due.After(check.view.AsOf) {
			return fmt.Errorf("reason %q was not due on this board", id)
		}
		// A defer or reattachment advances the revision. The wake still
		// names the original cut; address today's waiting revision. A
		// cancellation or release leaves only the event to acknowledge.
		if reason.Request != nil && slices.ContainsFunc(check.view.Waiting, func(wait fleet.WaitingRequest) bool {
			return wait.Version.RequestID == reason.Request.RequestID &&
				check.decided[wait.Version.RequestID] != wait.Version
		}) {
			return fmt.Errorf("reason %q names an unaddressed request", id)
		}
	}
	return nil
}

func (check *fleetValidation) action(action fleet.Action) error {
	if strings.TrimSpace(action.Reason) == "" {
		return ErrFleetEmptyReason
	}
	// Compare the complete field set, including irrelevant fields on a different arm.
	want := fleet.Action{Kind: action.Kind, Reason: action.Reason}
	if action.Kind == fleet.Defer || action.Kind == fleet.Hold || action.Kind == fleet.Look {
		if action.NextLook == nil || !action.NextLook.After(check.now) {
			return ErrFleetNextLook
		}
		want.NextLook = action.NextLook
	}
	var err error
	switch action.Kind {
	case fleet.Admit, fleet.Defer, fleet.Decline, fleet.Exception:
		err = check.request(action, &want)
	case fleet.Hold, fleet.Lift, fleet.Shed:
		err = check.hold(action, &want)
	case fleet.Look:
	default:
		return errors.New("unsupported fleet action")
	}
	if err != nil {
		return err
	}
	if want != action {
		return errors.New("fields outside the scope of this action")
	}
	return nil
}

func (check *fleetValidation) request(action fleet.Action, want *fleet.Action) error {
	if action.Target == nil || action.Target.RequestID == "" || action.Target.Revision < 1 {
		return errors.New("missing request version")
	}
	want.Target = action.Target
	index := slices.IndexFunc(check.view.Waiting, func(wait fleet.WaitingRequest) bool {
		return wait.Version == *action.Target
	})
	if index < 0 {
		return fleet.ErrStaleRuling
	}
	id := action.Target.RequestID
	if _, decided := check.decided[id]; decided {
		return fmt.Errorf("request %q already decided", id)
	}
	if action.Kind == fleet.Exception {
		want.HoldID = action.HoldID
		return check.exception(action.HoldID, check.view.Waiting[index])
	}
	if err := check.exceptionTarget(id, action); err != nil {
		return err
	}
	check.decided[id] = *action.Target
	if action.Kind == fleet.Admit {
		want.Placement = action.Placement
		if !fleetEligible(check.view.Waiting[index], action.Placement) {
			return errors.New("admit requires an exact eligible placement, not a diagnostic or substitute")
		}
	}
	if action.Kind == fleet.Decline {
		want.Remedy = action.Remedy
		if strings.TrimSpace(action.Remedy) == "" {
			return errors.New("decline requires a remedy")
		}
	}
	return nil
}

func (check *fleetValidation) exception(hold string, wait fleet.WaitingRequest) error {
	key := [2]string{hold, wait.Version.RequestID}
	scope := check.holds[hold]
	if scope == nil || check.exceptions[key] {
		return errors.New("exception requires a distinct request and active Warden hold")
	}
	if (scope.Project != "" && scope.Project != wait.Project) ||
		(scope.RequestID != "" && scope.RequestID != wait.Version.RequestID) {
		return errors.New("request outside the hold scope")
	}
	check.exceptions[key], check.touched[hold] = true, true
	return nil
}

func (check *fleetValidation) exceptionTarget(id string, action fleet.Action) error {
	for key := range check.exceptions {
		if key[1] != id {
			continue
		}
		if action.Kind == fleet.Decline || (check.view.pin.Indexed && action.Kind != fleet.Admit) {
			return errors.New("decision conflicts with a hold exception for the same request")
		}
		if action.Placement != nil && !inFleetScope(check.holds[key[0]], *action.Placement) {
			return errors.New("placement outside the hold exception scope")
		}
	}
	return nil
}

func inFleetScope(scope *fleet.HoldScope, placement fleet.Placement) bool {
	return (scope.Machine == nil || proto.Equal(scope.Machine, placement.Destination)) &&
		(scope.DeviceID == "" || slices.Contains(placement.DeviceIDs, scope.DeviceID)) &&
		(scope.Member == nil || slices.Contains(placement.Members, *scope.Member))
}

func fleetEligible(wait fleet.WaitingRequest, placement *fleet.Placement) bool {
	// A new request has a durable revision but no history records yet.
	if wait.Version.Sequence < 0 || placement == nil || !fleetIdentity(placement.Destination) ||
		placement.RouteID == "" || placement.HolderID == "" {
		return false
	}
	return slices.ContainsFunc(wait.Eligible, func(candidate fleet.EligiblePlacement) bool {
		other := candidate.Placement
		return proto.Equal(placement.Destination, other.Destination) && placement.RouteID == other.RouteID &&
			placement.HolderID == other.HolderID && slices.Equal(placement.DeviceIDs, other.DeviceIDs) &&
			slices.Equal(placement.Members, other.Members)
	})
}

func fleetIdentity(machine *fleetv1.FleetMachine) bool {
	return machine.GetMachineId() != "" && machine.GetIncarnation() != ""
}

func validFleetScope(scope *fleet.HoldScope) bool {
	if scope == nil || *scope == (fleet.HoldScope{}) {
		return false
	}
	if scope.Fleet {
		return *scope == (fleet.HoldScope{Fleet: true})
	}
	if (scope.Machine != nil || scope.DeviceID != "") && !fleetIdentity(scope.Machine) {
		return false
	}
	for _, name := range []string{scope.Project, scope.RequestID, scope.Resource, scope.DeviceID} {
		if name != "" && strings.TrimSpace(name) == "" {
			return false
		}
	}
	member := scope.Member
	return member == nil || (member.Host != "" && member.Pool != "" && member.Name != "")
}

func (check *fleetValidation) hold(action fleet.Action, want *fleet.Action) error {
	id := action.HoldID
	want.HoldID = id
	if strings.TrimSpace(id) == "" {
		return errors.New("missing Warden hold ID")
	}
	if action.Kind == fleet.Hold {
		want.Scope = action.Scope
		if _, used := check.holds[id]; used || !validFleetScope(action.Scope) {
			return errors.New("hold needs a new ID and explicit scope")
		}
		check.holds[id], check.touched[id] = action.Scope, true
		return nil
	}
	if check.holds[id] == nil {
		return errors.New("not an active Warden hold")
	}
	if action.Kind == fleet.Lift {
		if check.touched[id] {
			return errors.New("lift conflicts with another action on this hold")
		}
		check.holds[id] = nil
		return nil
	}
	want.Victim = action.Victim
	return check.shed(id, action.Victim)
}

func (check *fleetValidation) shed(id string, victim *fleet.AttemptFence) error {
	use := check.view.restartable(victim)
	if !check.canShed || use == nil || check.victims[victim.AttemptID] {
		return errors.New("shed requires an installed stop adapter and a distinct restartable attempt fence")
	}
	scope := check.holds[id]
	placement := use.Placement
	placement.Destination = victim.Machine
	if (scope.RequestID != "" && scope.RequestID != victim.RequestID) || !inFleetScope(scope, placement) {
		return errors.New("victim outside the hold scope")
	}
	if _, decided := check.decided[victim.RequestID]; decided {
		return errors.New("shed conflicts with another decision for the same request")
	}
	check.decided[victim.RequestID] = use.Version
	check.victims[victim.AttemptID], check.touched[id] = true, true
	return nil
}

func (view *fleetView) restartable(victim *fleet.AttemptFence) *fleet.Use {
	if victim == nil || victim.RequestID == "" || victim.AttemptID == "" || victim.GrantID == "" ||
		victim.LeaseID == "" || victim.HolderID == "" || !fleetIdentity(victim.Machine) {
		return nil
	}
	for i := range view.Running {
		run := &view.Running[i]
		other := run.Use.Attempt
		if !run.Restartable || run.EffectUncertain || !proto.Equal(victim.Machine, other.Machine) {
			continue
		}
		other.Machine = victim.Machine
		if other == *victim {
			return &run.Use
		}
	}
	return nil
}

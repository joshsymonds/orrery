package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/redact"
)

// capacityStep binds the step to the one controller-owned target it saw. The
// model selects an action, never the slot, identity, revision or acknowledgments.
type capacityStep struct {
	ruling  fleet.CapacityRuling
	choices []FleetChoice
	facts   string
}

func (f *FleetWarden) controlsCapacity() bool {
	return f.cfg.Capacity != nil || f.cfg.CapacitySlot != ""
}

func (f *FleetWarden) capacityView(ctx context.Context, work *fleetWork) (CapacityView, error) {
	if f.cfg.Capacity == nil || f.cfg.CapacitySlot == "" {
		return CapacityView{}, fleet.ErrCapacityUnavailable
	}
	if f.managed.restorePending {
		latest, err := f.restoreHead(ctx)
		if err != nil {
			return CapacityView{}, err
		}
		if look := latest.Snapshot.NextLook; look != nil && !look.Due.After(f.cfg.Now()) {
			work.lookID = look.LookID
		} else {
			f.armCapacity(ctx, look)
		}
	}
	reasons := work.wake.Reasons
	if work.lookID != "" {
		reasons = append(reasons, fleetLookReason)
	}
	check := CapacityCheck{Slot: f.cfg.CapacitySlot, LookID: work.lookID, Reason: fmt.Sprint(reasons)}
	view, err := f.cfg.Capacity.View(ctx, check)
	if err != nil || !capacityBoardCurrent(view, check.Slot) {
		// Only Fault is safe to show. A failed read cannot prove vacancy or
		// consume the wake, even when it returned part of a board.
		return CapacityView{}, fmt.Errorf("capacity resample failed: %s: %w", view.Fault, fleet.ErrCapacityUnavailable)
	}
	return view, nil
}

func (f *FleetWarden) startCapacity(ctx context.Context, work *fleetWork) (string, *capacityStep, error) {
	view, err := f.capacityView(ctx, work)
	if err != nil {
		return "", nil, err
	}
	wake := work.wake
	if work.lookID != "" {
		if capacityLookCurrent(view.Snapshot, work.lookID) {
			wake.Reasons = append(wake.Reasons, fleetLookReason)
		} else {
			f.armCapacity(ctx, view.Snapshot.NextLook)
			if len(work.wake.Reasons) == 0 && len(view.Snapshot.Wakes) == 0 && view.Fault == "" {
				return "", nil, nil
			}
		}
	}
	board := f.cfg.Broker.FleetBoard()
	decision := bindCapacity(view, board, work.fault)
	if len(decision.choices) == 0 {
		return "", nil, fmt.Errorf("no executable capacity choice: %s: %w", view.Fault, fleet.ErrCapacityUnavailable)
	}
	in := FleetWardenPromptInput{Board: board, Wake: wake, Last: work.last}
	id, err := f.startStep(ctx, in, decision)
	return id, decision, err
}

func capacityBoardCurrent(view CapacityView, slot fleet.CapacitySlot) bool {
	board, snapshot := view.Board, view.Snapshot
	return board.Slot == slot && snapshot.Slot == slot && board.Revision == snapshot.Revision &&
		board.BoardID != "" && board.BoardID == snapshot.BoardID &&
		board.Generation != 0 && board.Generation == snapshot.BoardGeneration
}

func capacityLookCurrent(snapshot fleet.CapacitySnapshot, id string) bool {
	if look := snapshot.NextLook; look != nil {
		return look.LookID == id
	}
	// View may already have promoted this due into a durable wake.
	return slices.ContainsFunc(snapshot.Wakes, func(w fleet.CapacityWake) bool { return w.LookID == id })
}

func bindCapacity(view CapacityView, board grants.FleetBoard, fault string) *capacityStep {
	snapshot := view.Snapshot
	ruling := fleet.CapacityRuling{Board: view.Board, Target: snapshot.Target}
	ruling.Target.Machine = proto.CloneOf(snapshot.Target.Machine)
	for _, wake := range snapshot.Wakes {
		ruling.WakeIDs = append(ruling.WakeIDs, wake.WakeID)
	}
	for _, wait := range board.First {
		ruling.RequestIDs = append(ruling.RequestIDs, wait.Request)
	}
	for _, use := range slices.Concat(snapshot.Uses, view.Owners.Occupancy.Uses) {
		if use.RequestID != "" && !slices.Contains(ruling.RequestIDs, use.RequestID) {
			ruling.RequestIDs = append(ruling.RequestIDs, use.RequestID)
		}
	}
	step := &capacityStep{ruling: ruling, facts: capacityFacts(view, fault)}
	for _, action := range view.Actions {
		choice := FleetChoice(action)
		if capacityMeaning(action) != "" && !slices.Contains(step.choices, choice) {
			step.choices = append(step.choices, choice)
		}
	}
	// Notices leave capacity alone. Their look is a wait against this same head.
	if slices.Contains(step.choices, FleetWait) {
		step.choices = append(step.choices, FleetTell, FleetReport)
	}
	return step
}

func (s *capacityStep) schema() string {
	return fleetSchemaHead + schemaJSON(s.choices) + `},` + fleetSchemaTail
}

func (s *capacityStep) check(_ context.Context, value json.RawMessage) []string {
	if err := s.validate(value); err != nil {
		return []string{err.Error()}
	}
	return nil
}

func (s *capacityStep) validate(value json.RawMessage) error {
	if err := validateReturn(s.schema(), value); err != nil {
		return fmt.Errorf("choose only from this capacity board: %w", err)
	}
	var ret FleetWardenReturn
	if err := json.Unmarshal(value, &ret); err != nil {
		return fmt.Errorf("read fleet capacity choice: %w", err)
	}
	if int64(ret.NextLook) > wardenMaxCheckSeconds {
		return errors.New("nextLook exceeds the representable delay in seconds")
	}
	if ret.Choice == FleetTell && ret.Cleared {
		return errors.New("tell changes the notice; cleared goes with any other choice")
	}
	if ret.Choice != FleetTell && ret.Choice != FleetReport {
		if ret.Cause != "" || ret.Tell != "" {
			return errors.New("only tell and report take cause and tell")
		}
		// The enum checked availability. Check the common fields without
		// asking the legacy board to authorize a launch or named retirement.
		ret.Choice = FleetWait
	}
	return CheckFleetWardenReturn(grants.FleetBoard{}, ret)
}

type capacityOutcome struct {
	note, refused       string
	current, superseded bool
}

// Apply revalidates the pinned board under controller serialization. Another
// View here would mint a new board, invalidating the judgment we want to check.
func (f *FleetWarden) applyCapacity(
	ctx context.Context,
	step *capacityStep,
	id string,
	ret FleetWardenReturn,
) capacityOutcome {
	ruling := step.ruling
	ruling.RulingID, ruling.Reason = id, redact.Text(ret.Reason)
	ruling.Action = fleet.CapacityAction(ret.Choice)
	if ret.Choice == FleetTell || ret.Choice == FleetReport {
		ruling.Action = fleet.CapacityWait
	}
	look := fleet.CapacityLook{
		LookID: "look-" + id, RulingID: id, Reason: ruling.Reason,
		Due: f.cfg.Now().Add(time.Duration(ret.NextLook) * time.Second).UTC().Truncate(time.Microsecond),
	}
	ruling.NextLook = &look
	view, err := f.cfg.Capacity.Apply(ctx, ruling)
	head := view.Snapshot
	if head.Slot != ruling.Board.Slot || head.Revision <= ruling.Board.Revision {
		return capacityOutcome{refused: "no confirmed capacity commit; pending reconciliation. " + view.Fault}
	}
	f.armCapacity(ctx, head.NextLook)
	for _, wake := range head.Wakes {
		if !slices.Contains(ruling.WakeIDs, wake.WakeID) {
			f.Wake(ctx, grants.FleetWake{Reasons: []grants.FleetWakeReason{"capacity change"}})
			break
		}
	}
	if head.NextLook == nil || head.NextLook.LookID != look.LookID || head.NextLook.RulingID != id {
		return capacityOutcome{superseded: head.NextLook != nil, refused: fmt.Sprintf(
			"board %s superseded at revision %d: %s %s", ruling.Board.BoardID, head.Revision, head.Reason, view.Fault)}
	}
	if err != nil || view.Fault != "" {
		return capacityOutcome{current: true, refused: "capacity refused or unresolved; look recorded. " + view.Fault}
	}
	return capacityOutcome{current: true, note: fmt.Sprintf("ruling %s recorded at revision %d", id, head.Revision)}
}

// capacityWakes belongs to the existing single-step drive, under FleetWarden.mu.
// Only the journal's latest look is authoritative. A callback merely submits its
// identity for reconciliation; even an already queued callback can be superseded.
type capacityWakes struct {
	restoring      bool
	restorePending bool
	stop           chan struct{}
	due            string
	failed         *fleetWork
}

func (f *FleetWarden) armCapacity(ctx context.Context, look *fleet.CapacityLook) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.managed.stop != nil {
		close(f.managed.stop)
		f.managed.stop = nil
	}
	f.managed.due = ""
	if f.closed || look == nil {
		return
	}
	id, delay := look.LookID, look.Due.Sub(f.cfg.Now())
	if delay <= 0 {
		f.managed.due = id
		f.driveLocked(ctx)
		return
	}
	stop := make(chan struct{})
	f.managed.stop = stop
	ch := f.cfg.After(delay)
	go func() {
		select {
		case <-f.done:
		case <-stop:
		case <-ch:
			f.mu.Lock()
			defer f.mu.Unlock()
			if !f.closed && f.managed.stop == stop {
				f.managed.due = id
				f.driveLocked(ctx)
			}
		}
	}()
}

// Retry only delivery, never a choice or provider operation. A broker wake can
// deliver sooner. No durable wake is acknowledged here, including on shutdown.
func (f *FleetWarden) deliveryFailed(ctx context.Context, work fleetWork, fault string) {
	if !f.controlsCapacity() {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	work.fault = fault
	f.managed.failed = &work
	if len(f.pending) != 0 || f.managed.due != "" {
		return
	}
	ch := f.cfg.After(evidenceSubscribeRetry)
	go func() {
		select {
		case <-f.done:
		case <-ch:
			f.mu.Lock()
			defer f.mu.Unlock()
			if !f.closed && f.managed.failed == &work {
				f.pending = append(f.pending, grants.FleetWake{})
				f.driveLocked(ctx)
			}
		}
	}()
}

func (f *FleetWarden) resumeCapacity(ctx context.Context) error {
	if f.cfg.Capacity == nil || f.cfg.CapacitySlot == "" {
		return fleet.ErrCapacityUnavailable
	}
	f.mu.Lock()
	if f.closed || f.running || f.managed.restoring {
		f.mu.Unlock()
		return errors.New("capacity restore needs an idle, open fleet warden")
	}
	f.managed.restoring = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.managed.restoring = false
		if !f.closed && (f.managed.due != "" || len(f.pending) > 0) {
			f.driveLocked(ctx)
		}
	}()
	latest, err := f.restoreHead(ctx)
	wake := grants.FleetWake{Reasons: []grants.FleetWakeReason{"capacity recovery"}}
	if err != nil {
		f.deliveryFailed(ctx, fleetWork{wake: wake}, err.Error())
		return err
	}
	head := latest.Snapshot
	f.armCapacity(ctx, head.NextLook)
	if len(head.Wakes) > 0 || latest.Fault != "" ||
		(head.NextLook == nil && (head.Pending != nil || head.EffectUncertain)) {
		f.Wake(ctx, wake)
	}
	return nil
}

// Resume and the drive exclude each other. A failed restore leaves delivery
// pending and blocks even a new broker wake from bypassing restoration.
func (f *FleetWarden) restoreHead(ctx context.Context) (CapacityView, error) {
	views, err := f.cfg.Capacity.Resume(ctx)
	f.managed.restorePending = err != nil
	if err != nil {
		return CapacityView{}, fmt.Errorf("capacity restoration pending: %w", fleet.ErrCapacityUnavailable)
	}
	var latest CapacityView
	for _, view := range views {
		if view.Snapshot.Slot == f.cfg.CapacitySlot && view.Snapshot.Revision >= latest.Snapshot.Revision {
			latest = view
		}
	}
	return latest, nil
}

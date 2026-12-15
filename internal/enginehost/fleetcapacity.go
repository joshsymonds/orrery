package enginehost

import (
	"context"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

// CapacityAuthority binds a protected slot to existing private inventory. The
// controller supplies it independently of the Warden and project. Missing or
// ambiguous bindings never fall back to a name, local execution or a new class.
type CapacityAuthority struct {
	Slot      fleet.CapacitySlot
	Class     fleet.Class
	Inventory fleet.InventoryReader
}

// CapacityObserver must corroborate the target and any in-flight operation
// against the private provider. A successful names-only list cannot do that.
type CapacityObserver interface {
	ObserveCapacity(context.Context, fleet.CapacitySnapshot) (fleet.CapacityObservation, error)
}

// CapacityProvider is the private launcher boundary. Dispatch must
// recheck spot, observed occupancy, identity and budget before issue.
// Refuse when those checks are unavailable. Recover only reattaches.
// A nil receipt means unresolved. Forget may clean up the exact holder only
// after its redacted receipt commits. No method receives project commands.
type CapacityProvider interface {
	Dispatch(context.Context, fleet.CapacityOperation, fleet.CapacityObservation) (*fleet.CapacityReceipt, error)
	Recover(context.Context, fleet.CapacityOperation) (*fleet.CapacityReceipt, error)
	Forget(context.Context, fleet.CapacityOperation, fleet.CapacityReceipt) error
}

// CapacitySignals supplies controller time, a cancellable notification for a
// chosen due instant and the existing Warden wake path. Delivery is not durable
// acknowledgement; a failed notification must leave the wake pending.
type CapacitySignals struct {
	Now  func() time.Time
	At   func(context.Context, time.Time) <-chan time.Time
	Wake func(context.Context, fleet.CapacitySlot, fleet.CapacityWake) error
	// Publish answers broker listings in journal order after a successful
	// commit. Unlike Wake it runs under serialization and must not reenter.
	Publish func(CapacityView)
}

// CapacityCheck can request a resample after a missed look or a transport
// incident. Neither a hint nor the caller's target establishes provider loss.
type CapacityCheck struct {
	Slot     fleet.CapacitySlot
	LookID   string
	Incident *fleet.CapacityUse
	Reason   string
}

// CapacityView joins the existing demand board at the Warden, not at the
// launcher. Actions contains only executable choices. Fault is safe to show.
type CapacityView struct {
	Board    fleet.CapacityBoard
	Snapshot fleet.CapacitySnapshot
	Owners   fleet.CapacityBarrierState
	Actions  []fleet.CapacityAction
	Receipts []string
	Fault    string
}

// CapacityControl is shared by the Warden, startup and incident paths. View
// resamples and reconciles without issuing commands. Apply revalidates the
// exact board and commits the ruling and look even on a current refusal.
// Resume restores fences, pending work and looks before offering any capacity.
type CapacityControl interface {
	View(context.Context, CapacityCheck) (CapacityView, error)
	Apply(context.Context, fleet.CapacityRuling) (CapacityView, error)
	Resume(context.Context) ([]CapacityView, error)
}

// CapacityController is constructed explicitly by the composition root or a
// test with deterministic substitutes. Use one controller per protected slot;
// the journal CAS, not this local lock, awards the right to dispatch.
type CapacityController struct {
	mu        sync.Mutex
	Authority CapacityAuthority
	Journal   fleet.CapacityJournal
	Barrier   grants.CapacityBarrier
	Observer  CapacityObserver
	Provider  CapacityProvider
	Signals   CapacitySignals
}

var _ CapacityControl = (*CapacityController)(nil)

// View treats an incident as a prompt to investigate, never as proof of loss.
func (control *CapacityController) View(ctx context.Context, check CapacityCheck) (CapacityView, error) {
	return control.run(ctx, check, nil, false)
}

// Apply binds the ruling to the displayed generation and resamples before acting.
func (control *CapacityController) Apply(ctx context.Context, ruling fleet.CapacityRuling) (CapacityView, error) {
	return control.run(ctx, CapacityCheck{Slot: ruling.Board.Slot}, &ruling, false)
}

// Resume starts closed, even for a previously reusable boot. The new observation
// goes to Warden, not directly to placement.
func (control *CapacityController) Resume(ctx context.Context) ([]CapacityView, error) {
	view, err := control.run(ctx, CapacityCheck{Slot: control.Authority.Slot}, nil, true)
	return []CapacityView{view}, err
}

func (control *CapacityController) run(
	ctx context.Context,
	check CapacityCheck,
	ruling *fleet.CapacityRuling,
	restore bool,
) (CapacityView, error) {
	control.mu.Lock()
	view, err := control.transition(ctx, check, ruling, restore)
	if control.Signals.Publish != nil && err == nil {
		control.Signals.Publish(view)
	}
	control.mu.Unlock()
	if err != nil {
		if view.Fault == "" {
			view.Fault = "capacity check failed; placement unavailable"
		}
		return view, fleet.ErrCapacityUnavailable
	}
	// Notifications can re-enter the controller. Only a subsequent ruling
	// consumes a durable wake, including after delivery failure.
	for _, wake := range view.Snapshot.Wakes {
		if control.Signals.Wake != nil && control.Signals.Wake(ctx, check.Slot, wake) != nil {
			view.Fault = "capacity wake delivery pending"
			return view, fleet.ErrCapacityUnavailable
		}
	}
	return view, nil
}

// capacityTurn holds one conditional write. The sampled owners and durable
// occupancy are independent, and neither can vouch for the other.
type capacityTurn struct {
	control  *CapacityController
	history  fleet.CapacityHistory
	head     fleet.CapacitySnapshot
	next     fleet.CapacitySnapshot
	entry    fleet.CapacityEntry
	owners   fleet.CapacityBarrierState
	requests []fleet.Append
	fault    string
	verified bool
}

// dispatch deliberately has no restart counterpart. A crash even immediately
// before Dispatch leaves the same occupied reservation as a lost reply.
func (turn *capacityTurn) dispatch(ctx context.Context) (CapacityView, error) {
	op := *turn.entry.Intent
	receipt, dispatchErr := turn.control.Provider.Dispatch(ctx, op, *turn.next.Observation)
	if receipt != nil {
		fresh, err := turn.control.read(ctx)
		if err != nil || fresh.head.Revision != op.Revision || fresh.record(ctx, op, *receipt) != nil {
			return CapacityView{Fault: "launcher receipt pending"}, fleet.ErrCapacityUnavailable
		}
	}
	view, err := turn.control.transition(ctx, CapacityCheck{Slot: op.Slot}, nil, false)
	if dispatchErr != nil && view.Fault == "" {
		view.Fault = "guard refused or launcher acknowledgement lost; inspect provider evidence"
	}
	return view, err
}

func (turn *capacityTurn) record(ctx context.Context, op fleet.CapacityOperation, receipt fleet.CapacityReceipt) error {
	if receipt.OperationID != op.OperationID || receipt.ReceiptID == "" || !sameCapacity(receipt.Target, op.Target) {
		return fleet.ErrCapacityUnavailable
	}
	if err := turn.barrier(true); err != nil {
		return err
	}
	// Treat even a successful exit as an uncertain effect. Only observations
	// can settle it. Don't copy arbitrary provider diagnostics.
	receipt.Summary = "launcher receipt; provider confirmation required"
	receipt.EffectUncertain = true
	turn.entry.Receipt = &receipt
	return turn.commit(ctx)
}

func (turn *capacityTurn) recover(ctx context.Context) (*capacityTurn, error) {
	op := *turn.head.Pending
	provider := turn.control.Provider
	if provider == nil || op.Class != turn.head.Class || op.Launcher != turn.head.Launcher ||
		op.Slot != turn.head.Slot ||
		!sameCapacity(op.Target, turn.head.Target) {
		return nil, fleet.ErrCapacityUnavailable
	}
	for _, entry := range slices.Backward(turn.history.Entries) {
		if entry.Receipt != nil && entry.Receipt.OperationID == op.OperationID {
			// A successor can only commit after cleanup succeeded.
			if entry.After.Revision == turn.head.Revision && provider.Forget(ctx, op, *entry.Receipt) != nil {
				return nil, fleet.ErrCapacityUnavailable
			}
			return turn, nil
		}
	}
	receipt, err := provider.Recover(ctx, op)
	if err != nil {
		turn.fault = "launcher holder unresolved"
		return turn, nil
	}
	if receipt == nil {
		return turn, nil
	}
	if err = turn.record(ctx, op, *receipt); err != nil || provider.Forget(ctx, op, *turn.entry.Receipt) != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	return turn.control.read(ctx)
}

// accountLoss prepares the result and wake for the same CAS as the fence.
// Never release a grant, synthesize a success or overwrite a result. The store
// checks the usage read and request sequences again inside that transaction.
func (turn *capacityTurn) accountLoss(ctx context.Context) error {
	for index, use := range turn.next.Uses {
		if !sameCapacity(use.Target, turn.head.Target) || use.AttemptID == "" || use.ResultID != "" {
			continue
		}
		reader, ok := turn.control.Journal.(interface {
			ReadFleetHistory(context.Context, string) (fleet.History, error)
		})
		if !ok {
			return fleet.ErrCapacityUnavailable
		}
		history, err := reader.ReadFleetHistory(ctx, use.RequestID)
		if err != nil {
			return fleet.ErrCapacityUnavailable
		}
		id := turn.entry.EntryID + "-" + use.AttemptID
		use.ResultID, use.WakeID = "loss-"+id, "recover-"+id
		// A missing result does not establish that the attempt had no effects.
		use.Collection, use.EffectUncertain = fleet.CollectionPending, true
		turn.next.Uses[index] = use
		turn.entry.Accounts = append(turn.entry.Accounts, use)
		turn.requests = append(turn.requests, lossRecords(use, history, turn.entry.Recorded))
		turn.next.Wakes = append(turn.next.Wakes, fleet.CapacityWake{
			WakeID: use.WakeID, At: turn.entry.Recorded, OperationID: use.Target.LaunchID,
			Reason: "interrupted work requires a fresh ruling",
		})
	}
	return nil
}

func lossRecords(use fleet.CapacityUse, history fleet.History, at time.Time) fleet.Append {
	result := &fleetv1.FleetRecord{RequestId: use.RequestID, RecordId: use.ResultID, Recorded: timestamppb.New(at),
		Body: &fleetv1.FleetRecord_Result{Result: &fleetv1.FleetResult{
			AttemptId: use.AttemptID, LeaseId: use.LeaseID, Machine: use.Target.Machine,
			Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED, EffectUncertain: use.EffectUncertain,
			Explanation: "provider confirmed loss of the attempt's incarnation",
		}}}
	for _, record := range history.Records {
		if record.RecordId == use.AttemptID || record.GetReadings().GetAttemptId() == use.AttemptID ||
			record.GetPulse().GetAttemptId() == use.AttemptID {
			result.Evidence = append(result.Evidence, record.Evidence...)
		}
	}
	wake := &fleetv1.FleetRecord{
		RequestId: use.RequestID,
		RecordId:  use.WakeID,
		Recorded:  timestamppb.New(at),
		Body: &fleetv1.FleetRecord_Wake{
			Wake: &fleetv1.FleetWake{Explanation: "interrupted; return to Warden without replay"},
		},
	}
	return fleet.Append{
		RequestID:        use.RequestID,
		ExpectedSequence: int64(len(history.Records)),
		Records:          []*fleetv1.FleetRecord{result, wake},
	}
}

func (control *CapacityController) read(ctx context.Context) (*capacityTurn, error) {
	pin := control.Authority
	history, err := control.Journal.ReadCapacity(ctx, pin.Slot)
	if err != nil || history.Slot != pin.Slot || !history.Occupancy.Complete {
		return nil, fleet.ErrCapacityUnavailable
	}
	head := fleet.CapacitySnapshot{Slot: pin.Slot, Class: pin.Class.Name, Launcher: pin.Class.Launcher}
	if size := len(history.Entries); size != 0 {
		head = history.Entries[size-1].After
		if head.Slot != pin.Slot || head.Class != pin.Class.Name || head.Launcher != pin.Class.Launcher ||
			head.Revision != int64(size) {
			return nil, fleet.ErrCapacityUnavailable
		}
	}
	id, err := newSessionID()
	if err != nil {
		return nil, err
	}
	next := head
	next.Revision++
	next.BoardGeneration++
	next.BoardID = "board-" + id
	next.Uses = slices.Clone(history.Occupancy.Uses)
	next.Wakes = slices.Clone(head.Wakes)
	return &capacityTurn{control: control, history: history, head: head, next: next,
		entry: fleet.CapacityEntry{EntryID: id, Recorded: control.Signals.Now()}}, nil
}

func capacityBoard(snapshot fleet.CapacitySnapshot) fleet.CapacityBoard {
	return fleet.CapacityBoard{
		Slot:       snapshot.Slot,
		Revision:   snapshot.Revision,
		BoardID:    snapshot.BoardID,
		Generation: snapshot.BoardGeneration,
	}
}

func (turn *capacityTurn) current(check CapacityCheck, ruling *fleet.CapacityRuling) bool {
	look := turn.head.NextLook
	// An incident or a listing may have promoted the due look to a wake
	// before its timer reached the serial drive.
	if check.LookID != "" && (!capacityLookCurrent(turn.head, check.LookID) ||
		(look != nil && turn.entry.Recorded.Before(look.Due))) {
		return false
	}
	if ruling == nil {
		return true
	}
	if ruling.Board.BoardID == "" || ruling.Board != capacityBoard(turn.head) ||
		!sameCapacity(ruling.Target, turn.head.Target) ||
		ruling.RulingID == "" ||
		ruling.Reason == "" {
		return false
	}
	return turn.freshDecision(ruling)
}

func (turn *capacityTurn) freshDecision(ruling *fleet.CapacityRuling) bool {
	look := ruling.NextLook
	if look != nil && (look.LookID == "" || look.RulingID != ruling.RulingID || look.Due.IsZero()) {
		return false
	}
	return !slices.ContainsFunc(turn.history.Entries, func(entry fleet.CapacityEntry) bool {
		prior := entry.Ruling
		return prior != nil && (prior.RulingID == ruling.RulingID ||
			(look != nil && prior.NextLook != nil && prior.NextLook.LookID == look.LookID))
	})
}

func (control *CapacityController) ready(ctx context.Context, restore bool) bool {
	if control.Signals.Now == nil || control.Journal == nil {
		return false
	}
	if restore {
		_, err := control.Journal.ReclaimCapacity(ctx)
		return err == nil
	}
	return true
}

// If a previously open slot loses the journal, use the broker's own identity
// only to close it. This is not a vacancy observation or a durable fence.
func (control *CapacityController) unavailable() (CapacityView, error) {
	pin := control.Authority
	owners, err := control.Barrier.CapacityOwners(pin.Slot)
	if err == nil && owners.Slot == pin.Slot && !owners.Closed {
		owners, err = control.Barrier.CloseCapacity(fleet.CapacitySnapshot{
			Slot: pin.Slot, Class: pin.Class.Name, Launcher: pin.Class.Launcher,
			Target: owners.Target, Revision: owners.Revision,
		})
	}
	if err != nil || owners.Slot != pin.Slot || !owners.Closed {
		return CapacityView{
			Fault: "capacity journal unavailable; placement fence unconfirmed",
		}, fleet.ErrCapacityUnavailable
	}
	return CapacityView{Fault: "capacity journal unavailable; placement closed"}, fleet.ErrCapacityUnavailable
}

func (control *CapacityController) transition(
	ctx context.Context,
	check CapacityCheck,
	ruling *fleet.CapacityRuling,
	restore bool,
) (CapacityView, error) {
	if check.Slot == "" || check.Slot != control.Authority.Slot || control.Barrier == nil {
		return CapacityView{}, fleet.ErrCapacityUnavailable
	}
	if !control.ready(ctx, restore) {
		return control.unavailable()
	}
	turn, err := control.read(ctx)
	if err != nil {
		return control.unavailable()
	}
	if !turn.current(check, ruling) {
		return CapacityView{Fault: "capacity decision superseded"}, fleet.ErrCapacityUnavailable
	}
	if turn.head.Pending != nil && ruling == nil {
		turn, err = turn.recover(ctx)
		if err != nil {
			return CapacityView{Fault: "capacity holder or receipt unresolved"}, err
		}
	}
	if sampleErr := turn.sample(ctx, restore, ruling); sampleErr != nil {
		return CapacityView{}, sampleErr
	}
	if incident := check.Incident; incident != nil {
		// Do not attribute an old or name-only hint to a replacement. Keep
		// the originating launch on the durable wake, never a raw error.
		turn.next.Wakes = append(turn.next.Wakes, fleet.CapacityWake{
			WakeID: "incident-" + turn.entry.EntryID, At: turn.entry.Recorded,
			OperationID: incident.Target.LaunchID, Reason: "capacity incident; review provider evidence",
		})
	}
	if ruling != nil {
		turn.decide(ruling)
	}
	if commitErr := turn.commit(ctx); commitErr != nil {
		return CapacityView{}, commitErr
	}
	return turn.finish(ctx, check, ruling)
}

func (turn *capacityTurn) finish(
	ctx context.Context,
	check CapacityCheck,
	ruling *fleet.CapacityRuling,
) (CapacityView, error) {
	control := turn.control
	if turn.entry.Intent != nil {
		return turn.dispatch(ctx)
	}
	if ruling != nil && turn.head.Pending != nil {
		return control.transition(ctx, check, nil, false)
	}
	if turn.next.PlacementOpen && ruling != nil && ruling.Action == fleet.CapacityReuse {
		if err := control.Barrier.OpenCapacity(turn.next); err != nil {
			return CapacityView{Fault: "placement remains fenced"}, fleet.ErrCapacityUnavailable
		}
		turn.owners.Closed, turn.owners.Revision = false, turn.next.Revision
	}
	return turn.view(), nil
}

func (turn *capacityTurn) barrier(closeSlot bool) error {
	var err error
	if closeSlot {
		turn.owners, err = turn.control.Barrier.CloseCapacity(turn.head)
		turn.next.PlacementOpen = false
	} else {
		turn.owners, err = turn.control.Barrier.CapacityOwners(turn.head.Slot)
	}
	owners := turn.owners
	if !closeSlot && (err != nil || !turn.openOwners(owners)) {
		// The previous open may have committed just before a restart or a
		// broker failure. Never publish the durable bit as a successful open.
		return turn.barrier(true)
	}
	if err != nil || owners.Slot != turn.head.Slot || !owners.Occupancy.Complete ||
		!sameCapacity(owners.Target, turn.head.Target) ||
		(closeSlot && (!owners.Closed || owners.Revision != turn.head.Revision)) {
		return fleet.ErrCapacityUnavailable
	}
	return nil
}

func (turn *capacityTurn) openOwners(owners fleet.CapacityBarrierState) bool {
	return !owners.Closed && owners.Slot == turn.head.Slot && sameCapacity(owners.Target, turn.head.Target) &&
		owners.Occupancy.Complete && len(owners.Occupancy.Unresolved) == 0
}

func (turn *capacityTurn) sample(ctx context.Context, restore bool, ruling *fleet.CapacityRuling) error {
	control := turn.control
	obs, fault := control.Authority.observe(ctx, control.Observer, turn.head, control.Signals.Now)
	// A provider sample can be newer than the start of this turn. The store
	// verifies freshness at recording, not at the start of an RPC.
	turn.entry.Recorded = control.Signals.Now()
	if turn.fault != "" {
		fault = turn.fault
	} else if turn.head.Pending != nil && ruling != nil {
		// Accept the look against its original revision before recording any
		// recovered receipt (which advances the head).
		fault = "checking prior operation"
	}
	turn.verified = fault == ""
	if !turn.verified {
		obs.Slot, obs.Presence = turn.head.Slot, fleet.CapacityUnknown
		if obs.Occupants == nil && turn.head.Observation != nil {
			obs.Occupants = turn.head.Observation.Occupants
		}
	} else if obs.Presence == fleet.CapacityPresent {
		// The adapter checks the private route name against the list. The
		// journal and placement barrier index an authenticated occupant by
		// provider ID instead. Keep the route separately on Target.
		obs.Provider.Instances = slices.Clone(obs.Provider.Instances)
		obs.Provider.Instances[0].ID = obs.Target.ProviderID
	}
	turn.next.Observation, turn.fault = &obs, fault
	if err := turn.barrier(restore || turn.mustClose(ruling)); err != nil {
		return err
	}
	if fault == "" {
		if err := turn.resolve(ctx, obs); err != nil {
			return err
		}
		turn.fault = providerFault(control, obs)
	}
	if look := turn.head.NextLook; look != nil && !turn.entry.Recorded.Before(look.Due) {
		turn.next.NextLook = nil
		turn.next.Wakes = append(turn.next.Wakes, fleet.CapacityWake{WakeID: "due-" + turn.entry.EntryID,
			At: turn.entry.Recorded, LookID: look.LookID, Reason: "capacity look due"})
	}
	return nil
}

func (turn *capacityTurn) mustClose(ruling *fleet.CapacityRuling) bool {
	obs := *turn.next.Observation
	return !turn.head.PlacementOpen || !turn.verified || turn.control.Provider == nil ||
		len(turn.history.Occupancy.Unresolved) != 0 ||
		obs.Presence != fleet.CapacityPresent || !permitted(turn.control.Authority.Class, obs, fleet.CapacityReuse) ||
		(ruling != nil && ruling.Action != fleet.CapacityWait && ruling.Action != fleet.CapacityReconcile)
}

func providerFault(control *CapacityController, obs fleet.CapacityObservation) string {
	switch {
	case obs.SafetyShutdown:
		return "independent provider safety shutdown"
	case obs.Permission != fleet.CapacityAuthorized:
		return "provider permission denied or unavailable"
	case !obs.SerializedGuard || control.Provider == nil:
		return "serialized provider guard unavailable"
	case !control.Authority.Class.WithinBudget(obs.Provider):
		return "private budget unavailable or exhausted"
	}
	return ""
}

func (turn *capacityTurn) resolve(ctx context.Context, obs fleet.CapacityObservation) error {
	pending := turn.head.Pending
	switch {
	case obs.Presence == fleet.CapacityPresent:
		if pending == nil || pending.Action == fleet.CapacityRetire {
			return nil
		}
		turn.next.Target = obs.Target
		turn.wake(pending.OperationID, "owned launch found; awaiting Warden")
	case turn.head.Target.Machine != nil:
		turn.next.Intervention = ""
		turn.next.Fenced = append(slices.Clone(turn.head.Fenced), turn.head.Target)
		if err := turn.accountLoss(ctx); err != nil {
			return err
		}
		turn.wake(obs.CoveredOperation, "confirmed provider absence; generation fenced")
		turn.next.Target = fleet.CapacityIdentity{}
		turn.next.Draining = false
	case pending != nil:
		turn.wake(pending.OperationID, "launch resolved absent")
		turn.next.Target = fleet.CapacityIdentity{}
	}
	turn.next.Pending, turn.next.EffectUncertain = nil, false
	return nil
}

func (turn *capacityTurn) wake(operation, reason string) {
	turn.next.Wakes = append(turn.next.Wakes, fleet.CapacityWake{
		WakeID: "wake-" + turn.entry.EntryID, OperationID: operation, Reason: reason, At: turn.entry.Recorded,
	})
}

// CurrentCapacityIntent rechecks the insertion and both sets of owners after
// entering the guard for Orrery-controlled effects. The latch is still on the revision
// closed to reserve the operation; neither a successor nor a recovered pending
// operation grants permission to issue. The winner alone calls Dispatch.
func CurrentCapacityIntent(ctx context.Context, journal fleet.CapacityJournal, barrier grants.CapacityBarrier,
	op fleet.CapacityOperation,
) bool {
	history, err := journal.ReadCapacity(ctx, op.Slot)
	n := len(history.Entries)
	if err != nil || n < 2 || int64(n) != op.Revision {
		return false
	}
	last, prior := history.Entries[n-1], history.Entries[n-2].After
	if last.Intent == nil || !sameCapacity(last.Intent.Target, op.Target) ||
		(op.Action == fleet.CapacityRetire && !last.After.Draining) {
		return false
	}
	// Compare the remaining fields by value, not protobuf pointer identity.
	op.Target = last.Intent.Target
	if *last.Intent != op {
		return false
	}
	owners, err := barrier.CapacityOwners(op.Slot)
	return err == nil && owners.Closed && owners.Slot == op.Slot && owners.Revision == prior.Revision &&
		sameCapacity(owners.Target, prior.Target) && capacityIdle(prior, history.Occupancy) &&
		capacityIdle(prior, owners.Occupancy)
}

// A surviving, positively identified owner of a fenced boot cannot occupy its
// replacement. A partial identity or unresolved legacy reservation still can.
func capacityIdle(head fleet.CapacitySnapshot, occupancy fleet.CapacityOccupancy) bool {
	if !occupancy.Complete || len(occupancy.Unresolved) != 0 {
		return false
	}
	for _, use := range occupancy.Uses {
		if slices.ContainsFunc(
			head.Fenced,
			func(fence fleet.CapacityIdentity) bool { return sameCapacity(use.Target, fence) },
		) {
			continue
		}
		if !sameCapacity(use.Target, head.Target) || use.Target.Machine == nil || !use.Released ||
			!use.HolderResolved || use.Collection != fleet.CollectionComplete || (use.AttemptID != "" && use.ResultID == "") {
			return false
		}
	}
	return true
}

func (turn *capacityTurn) verifiedSlot() bool {
	return turn.control.Provider != nil && turn.verified &&
		len(turn.history.Occupancy.Unresolved) == 0 && len(turn.owners.Occupancy.Unresolved) == 0 &&
		!slices.ContainsFunc(
			turn.owners.Occupancy.Uses,
			func(use fleet.CapacityUse) bool { return use.EffectUncertain },
		)
}

func (turn *capacityTurn) actions() []fleet.CapacityAction {
	actions := []fleet.CapacityAction{fleet.CapacityWait, fleet.CapacityReconcile}
	next := turn.next
	if next.Intervention != "" || next.Pending != nil || next.EffectUncertain {
		return actions
	}
	if next.Target.Machine != nil && !next.Draining {
		actions = append(actions, fleet.CapacityDrain)
	}
	obs := *next.Observation
	if !turn.verifiedSlot() {
		return actions
	}
	class := turn.control.Authority.Class
	idle := capacityIdle(next, turn.history.Occupancy) && capacityIdle(next, turn.owners.Occupancy)
	if next.Target.Machine != nil {
		if permitted(class, obs, fleet.CapacityReuse) {
			actions = append(actions, fleet.CapacityReuse)
		}
		if idle && permitted(class, obs, fleet.CapacityRetire) {
			actions = append(actions, fleet.CapacityRetire)
		}
		return actions
	}
	action := fleet.CapacityLaunch
	if len(next.Fenced) != 0 {
		action = fleet.CapacityReplace
	}
	if idle && permitted(class, obs, action) {
		actions = append(actions, action)
	}
	return actions
}

// A newly permissive sample is for the next judgment. It must not upgrade
// a decision made on an unresolved board into a spend or a retirement.
func (turn *capacityTurn) offered(action fleet.CapacityAction) bool {
	switch action {
	case fleet.CapacityWait, fleet.CapacityReconcile, fleet.CapacityDrain:
		return true
	case fleet.CapacityLaunch, fleet.CapacityReplace, fleet.CapacityReuse, fleet.CapacityRetire:
		prior := turn.head.Observation
		if turn.head.Pending != nil || prior == nil || !permitted(turn.control.Authority.Class, *prior, action) {
			return false
		}
		return prior.Presence == turn.next.Observation.Presence &&
			(action == fleet.CapacityRetire || sameCost(*prior, *turn.next.Observation))
	}
	return false
}

func (turn *capacityTurn) decide(ruling *fleet.CapacityRuling) {
	turn.entry.Ruling = ruling
	next := &turn.next
	// A ruling advances the revision but records the board actually shown.
	next.BoardID, next.BoardGeneration = ruling.Board.BoardID, ruling.Board.Generation
	next.Action, next.RulingID, next.Reason = ruling.Action, ruling.RulingID, ruling.Reason
	next.NextLook = ruling.NextLook
	next.Wakes = slices.DeleteFunc(next.Wakes, func(wake fleet.CapacityWake) bool {
		return slices.Contains(ruling.WakeIDs, wake.WakeID) &&
			slices.ContainsFunc(
				turn.head.Wakes,
				func(prior fleet.CapacityWake) bool { return prior.WakeID == wake.WakeID },
			)
	})
	if !sameCapacity(next.Target, ruling.Target) || !turn.offered(ruling.Action) ||
		!slices.Contains(turn.actions(), ruling.Action) {
		if turn.fault == "" {
			turn.fault = "capacity action refused: changed ownership, occupancy or permission"
		}
		next.Reason = turn.fault
		return
	}
	switch ruling.Action {
	case fleet.CapacityDrain:
		next.Draining = true
	case fleet.CapacityReuse:
		next.Draining, next.PlacementOpen = false, true
	case fleet.CapacityLaunch, fleet.CapacityReplace, fleet.CapacityRetire:
		turn.reserve()
	case fleet.CapacityReconcile, fleet.CapacityWait:
		// The sample, wakes and Warden's chosen next look are the entire action.
	}
}

func (turn *capacityTurn) reserve() {
	next := &turn.next
	id := "operation-" + turn.entry.EntryID
	if next.Action == fleet.CapacityRetire {
		next.Draining = true
	} else {
		next.Target = fleet.CapacityIdentity{Generation: next.Revision, LaunchID: id}
	}
	next.EffectUncertain = true
	next.Pending = &fleet.CapacityOperation{
		Slot: next.Slot, Class: next.Class, Launcher: next.Launcher, Revision: next.Revision,
		RulingID: next.RulingID, OperationID: id, Action: next.Action, Target: next.Target,
		HolderID: "holder-" + id, SessionID: "capacity-" + id,
	}
	turn.entry.Intent = next.Pending
}

func (turn *capacityTurn) commit(ctx context.Context) error {
	turn.entry.After = turn.next
	commit := fleet.CapacityCommit{ExpectedRevision: turn.head.Revision, Entry: turn.entry,
		Occupancy: turn.history.Occupancy, Requests: turn.requests}
	if turn.owners.Closed {
		commit.Barrier = &turn.owners
	}
	result, err := turn.control.Journal.CommitCapacity(ctx, commit)
	if err != nil || !result.Inserted || capacityBoard(result.Snapshot) != capacityBoard(turn.next) {
		return fleet.ErrCapacityUnavailable
	}
	return nil
}

func (turn *capacityTurn) view() CapacityView {
	view := CapacityView{Board: capacityBoard(turn.next), Snapshot: turn.next, Owners: turn.owners,
		Actions: turn.actions(), Fault: turn.fault}
	for _, entry := range turn.history.Entries {
		if entry.Receipt != nil {
			view.Receipts = append(view.Receipts, entry.Receipt.ReceiptID)
		}
	}
	return view
}

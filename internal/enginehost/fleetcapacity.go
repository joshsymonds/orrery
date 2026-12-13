package enginehost

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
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

// CapacityProvider is the private launcher boundary. Dispatch must atomically
// recheck the existing spot, external occupancy, identity and budget guards
// with the effect. If that is impossible, refuse. Recover only reattaches;
// a nil receipt means unresolved. Forget may clean up the exact holder only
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
// test with deterministic substitutes. These seams are inert until implemented.
type CapacityController struct {
	Authority CapacityAuthority
	Journal   fleet.CapacityJournal
	Barrier   grants.CapacityBarrier
	Observer  CapacityObserver
	Provider  CapacityProvider
	Signals   CapacitySignals
}

var _ CapacityControl = (*CapacityController)(nil)

// View offers no actions without a reconciled view.
func (*CapacityController) View(context.Context, CapacityCheck) (CapacityView, error) {
	return CapacityView{}, fleet.ErrCapacityUnavailable
}

// Apply cannot dispatch or acknowledge a decision yet.
func (*CapacityController) Apply(context.Context, fleet.CapacityRuling) (CapacityView, error) {
	return CapacityView{}, fleet.ErrCapacityUnavailable
}

// Resume never reports successful restoration by default.
func (*CapacityController) Resume(context.Context) ([]CapacityView, error) {
	return nil, fleet.ErrCapacityUnavailable
}

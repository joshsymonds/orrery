package fleet

import (
	"context"
	"time"
)

// ActiveInventory is the private installation side of FreshInventory. A
// candidate is a selector, not authority. Check independent reach, role,
// incarnation, boot, capabilities and policy before probing and again at use.
// Ready returns the authenticated peer for this candidate, not the last
// heartbeat for a name. Advertise only installed, usable owner support.
// Missing facts exclude that route; they never enable a local fallback.
type ActiveInventory interface {
	Negotiator
	Inventory(context.Context, Binding, time.Time) (InventoryVersion, error)
	Ready(context.Context, Candidate) (Peer, error)
	Live(context.Context, Candidate) (Candidate, error)
	ReadSample(context.Context, Candidate, Authority) (RawSample, error)
	BeforeUse(context.Context, Use) error
}

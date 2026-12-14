package grants

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// FleetSettlement proposes one compare-and-commit, never a second result
// after transport publication. Use carries the queue version and full owner;
// Release carries the current Warden ruling, expected head and new lease
// record ID. Readings and Result carry stable receipt-derived record IDs and
// evidence. Compare any existing records byte-for-byte on recovery.
type FleetSettlement struct {
	Use              fleet.Use
	Claim            fleet.AttemptClaim
	Readings, Result *fleetv1.FleetRecord
	Release          fleettransport.Release
	Disposition      fleettransport.Report
}

// FleetCompletion is the sole end writer for managed attempts. Claim before
// stop/shed; stream loss is not an outcome. SettleFleet joins result, readings,
// release, claim finish, queue revision and grant removal in one store commit.
// Carry outstanding cleanup as a durable charge across release and restart.
// ClearResidue needs verified disposal or independent destruction; it cannot
// write a result or release a lease. No remote work under the broker lock.
// SafePredecessor returns only a proven safe, settled predecessor for a new
// waiting revision, never a grant. Recheck it at enqueue against current state.
type FleetCompletion interface {
	ClaimFleetEnd(context.Context, fleet.AttemptClaim) error
	SettleFleet(context.Context, FleetSettlement) error
	ClearResidue(context.Context, fleet.AttemptFence, fleettransport.Report) error
	SafePredecessor(context.Context, fleet.AttemptFence) (fleet.AttemptFence, error)
}

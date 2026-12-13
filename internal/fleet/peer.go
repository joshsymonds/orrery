package fleet

import (
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Peer is an authenticated report, not a claim from a declaration. A nil
// Features is an old reader even if Transport matches the local protocol.
type Peer struct {
	Transport uint32
	Features  *fleetv1.FleetFeatures
	Freshness Freshness
	AsOf      time.Time
}

// Negotiation distinguishes format support from activation. This release
// always returns Executable=false, even for a peer claiming execution.
type Negotiation struct {
	Version    uint32
	Readable   bool
	Executable bool
	Findings   []Diagnostic
}

// Negotiator advertises local features and evaluates one peer for one declaration version.
type Negotiator interface {
	Advertise() *fleetv1.FleetFeatures
	Negotiate(peer Peer, requested uint32) Negotiation
}

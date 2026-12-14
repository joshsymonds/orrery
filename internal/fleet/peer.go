package fleet

import (
	"slices"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Peer is an authenticated report, not a claim from a declaration. A nil
// Features is an old reader even if Transport matches the local protocol.
type Peer struct {
	Transport uint32
	Features  *fleetv1.FleetFeatures
	Freshness Freshness
	AsOf      time.Time
}

// Negotiation distinguishes format support from execution support.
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

// ReadOnly implements Negotiator for the dormant declaration reader.
type ReadOnly struct{}

// Advertise returns an independent message for each heartbeat.
func (ReadOnly) Advertise() *fleetv1.FleetFeatures {
	return &fleetv1.FleetFeatures{ReaderVersions: []uint32{Version}}
}

// Negotiate requires an exact, mutually supported version. Execution is a
// separate local decision, never inferred from either version or peer claims.
func (ReadOnly) Negotiate(peer Peer, requested uint32) Negotiation {
	result := negotiate(peer, requested)
	result.Findings = append(
		result.Findings,
		Diagnostic{
			Code:    "inactive",
			Field:   "executor_versions",
			Summary: "Fleet execution is inactive in this release.",
		},
	)
	return result
}

// Active negotiates the installed execution protocol. The result describes
// format compatibility only; it does not authenticate the installation.
type Active struct{}

// Advertise returns independent lists for a verified active installation.
func (Active) Advertise() *fleetv1.FleetFeatures {
	features := ReadOnly{}.Advertise()
	features.ExecutorVersions = []uint32{Version}
	return features
}

// Negotiate requires matching reader and executor versions without downgrade.
func (Active) Negotiate(peer Peer, requested uint32) Negotiation {
	result := negotiate(peer, requested)
	if result.Readable {
		if slices.Contains(peer.Features.GetExecutorVersions(), requested) {
			result.Executable = true
		} else {
			result.Findings = append(
				result.Findings,
				Diagnostic{
					Code:    "unsupported_executor",
					Field:   "executor_versions",
					Summary: "Peer does not support execution of the requested declaration version.",
				},
			)
		}
	}
	return result
}

func negotiate(peer Peer, requested uint32) Negotiation {
	result := Negotiation{Version: requested}
	add := func(code, field, summary string) {
		result.Findings = append(result.Findings, Diagnostic{Code: code, Field: field, Summary: summary})
	}
	if requested != Version {
		add("unsupported_version", "version", "Local reader does not support the requested declaration version.")
	}
	fresh := peer.Freshness
	switch {
	case peer.Features == nil:
		add("features_absent", "fleet_features", "No declaration features were advertised.")
	case !fresh.Authenticated:
		add("unauthenticated", "peer", "Peer report is not authenticated.")
	case fresh.ObservedAt.IsZero() || peer.AsOf.Before(fresh.ObservedAt) || !peer.AsOf.Before(fresh.ValidUntil):
		add("stale", "peer", "No current heartbeat confirms the advertised features.")
	case peer.Transport != protocol.FleetProtocolVersion:
		add("incompatible_transport", "protocol", "Peer transport version differs from the controller's.")
	case !slices.Contains(peer.Features.GetReaderVersions(), requested):
		add("unsupported_reader", "reader_versions", "Peer does not advertise the requested declaration version.")
	}
	result.Readable = len(result.Findings) == 0
	return result
}

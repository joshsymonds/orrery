package fleet

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestFleetR9_ActivePeer(t *testing.T) {
	now := time.Unix(1780000000, 0)
	active := Active{}
	for _, tc := range []struct {
		name    string
		change  func(*Peer)
		version uint32
		reason  string
	}{
		{"mutual-reader-and-executor", nil, Version, ""},
		{"old-peer", func(p *Peer) { p.Features = nil }, Version, "features_absent"},
		{"read-only", func(p *Peer) { p.Features = ReadOnly{}.Advertise() }, Version, "unsupported_executor"},
		{"incompatible-transport", func(p *Peer) { p.Transport++ }, Version, "incompatible_transport"},
		{"reader-skew", func(p *Peer) { p.Features.ReaderVersions[0]++ }, Version, "unsupported_reader"},
		{"executor-skew", func(p *Peer) { p.Features.ExecutorVersions[0]++ }, Version, "unsupported_executor"},
		{"local-skew", nil, Version + 1, "unsupported_version"},
		{"stale", func(p *Peer) { p.AsOf = p.Freshness.ValidUntil }, Version, "stale"},
		{"future", func(p *Peer) { p.AsOf = now.Add(-time.Second) }, Version, "stale"},
		{"unauthenticated", func(p *Peer) { p.Freshness.Authenticated = false }, Version, "unauthenticated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := Peer{
				Transport: protocol.FleetProtocolVersion,
				Features:  active.Advertise(),
				AsOf:      now,
				Freshness: Freshness{ObservedAt: now, ValidUntil: now.Add(time.Minute), Authenticated: true},
			}
			if tc.change != nil {
				tc.change(&peer)
			}
			got := active.Negotiate(peer, tc.version)
			if got.Executable != (tc.reason == "") ||
				got.Readable != (got.Executable || tc.reason == "unsupported_executor") ||
				tc.reason != "" && (len(got.Findings) == 0 || got.Findings[0].Code != tc.reason) {
				t.Fatalf("negotiation %+v", got)
			}
		})
	}
}

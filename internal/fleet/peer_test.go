package fleet

import (
	"bytes"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// legacyFields models an old reader skipping unknown tags. Compare its raw
// known fields to an independently encoded pre-extension heartbeat.
func legacyFields(t *testing.T, wire []byte) []byte {
	t.Helper()
	var known []byte
	for len(wire) > 0 {
		num, _, n := protowire.ConsumeField(wire)
		if n < 0 {
			t.Fatal(protowire.ParseError(n))
		}
		if num == 1 || (num >= 4 && num <= 7) {
			known = append(known, wire[:n]...)
		}
		wire = wire[n:]
	}
	return known
}

func TestFleetR1_PeerRoundTrip(t *testing.T) {
	var reader Negotiator = ReadOnly{}
	now := time.Unix(1700000000, 0)
	peer := Peer{
		AsOf:      now,
		Freshness: Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Minute)},
	}
	// Old field 6 = build "old", field 7 = transport 6. Unknown field 99 = 1.
	fixture := []byte{0x32, 3, 'o', 'l', 'd', 0x38, 6, 0x98, 6, 1}
	old, unknown := fixture[:7], fixture[7:]
	var hb fleetv1.Heartbeat
	if err := proto.Unmarshal(fixture, &hb); err != nil {
		t.Fatal(err)
	}
	peer.Transport, peer.Features = hb.GetProtocol(), hb.GetFleetFeatures()
	if peer.Transport != 6 || hb.GetBuild() != "old" || peer.Features != nil {
		t.Fatalf("old-to-new heartbeat: %v", &hb)
	}
	checkPeer(t, peer, 1, false, "features_absent")
	t.Log("old-to-new transport=6 old-reader absent features: no declaration support")

	hb.FleetFeatures = reader.Advertise()
	wire, err := proto.Marshal(&hb)
	if err != nil {
		t.Fatal(err)
	}
	if got := legacyFields(t, wire); !bytes.Equal(got, old) {
		t.Fatalf("legacy fields = %x, want %x", got, old)
	}
	var received fleetv1.Heartbeat
	if err := proto.Unmarshal(wire, &received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received.ProtoReflect().GetUnknown(), unknown) || !proto.Equal(&hb, &received) {
		t.Fatalf("lost heartbeat fields: %v", &received)
	}
	t.Log("new-to-old old-reader skips field 8, build and transport=6 unchanged; unknown field preserved")
	peer.Features = received.GetFleetFeatures()
	checkPeer(t, peer, 1, false, "incompatible_transport")
	peer.Transport = protocol.FleetProtocolVersion
	checkPeer(t, peer, 1, true, "inactive")
	t.Log("new-to-new compatible read version=1, inactive execution")
	peer.Features.ReaderVersions = append(peer.Features.ReaderVersions, 2)
	checkPeer(t, peer, 2, false, "unsupported_version")
	t.Log("unsupported version=2 despite peer support: no downgrade, inactive execution")
	peer.Freshness.Authenticated = false
	checkPeer(t, peer, 1, false, "unauthenticated")
}

func checkPeer(t *testing.T, peer Peer, version uint32, readable bool, reason string) {
	t.Helper()
	got := ReadOnly{}.Negotiate(peer, version)
	if got.Version != version || got.Readable != readable || got.Executable || len(got.Findings) == 0 ||
		got.Findings[0].Code != reason || got.Findings[0].Summary == "" {
		t.Fatalf("want version=%d readable=%t inactive reason=%s, got %+v", version, readable, reason, got)
	}
}

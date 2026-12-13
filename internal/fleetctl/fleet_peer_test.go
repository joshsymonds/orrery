package fleetctl_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR1_PeerInactive(t *testing.T) {
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	cfg := fleetctl.Config{Store: st, Now: clock.Now}
	keeper := fleetctl.New(cfg)
	reader := fleet.ReadOnly{}
	check := func(label string, readable bool, reason string) {
		t.Helper()
		peer, err := keeper.FleetPeer(t.Context(), keeperHost)
		if err != nil {
			t.Fatal(err)
		}
		got := reader.Negotiate(peer, 1)
		if got.Version != 1 || got.Readable != readable || got.Executable || len(got.Findings) == 0 ||
			got.Findings[0].Code != reason || got.Findings[len(got.Findings)-1].Code != "inactive" {
			t.Fatalf("%s: negotiation = %+v", label, got)
		}
		t.Logf("%s transport=%d version=%d readable=%t executable=%t: %v", label, peer.Transport, got.Version,
			got.Readable, got.Executable, got.Findings)
	}
	check("no report", false, "features_absent")
	req := heartbeatReport()
	hb := req.GetHeartbeat()
	hb.FleetFeatures = reader.Advertise()
	mustReport(t, keeper, req)
	check("compatible read", true, "inactive")
	clock.now = clock.now.Add(fleetctl.OfflineAfter + time.Second)
	mustReport(t, keeper, paneReportRequest(hostPane("", "%1", "synthetic-a", "working"), nil))
	check("pane cannot renew stale claim", false, "stale")
	hb.FleetFeatures.ExecutorVersions = []uint32{1}
	mustReport(t, keeper, req)
	check("peer executor claim", true, "inactive")
	keeper = fleetctl.New(cfg)
	check("restart needs fresh heartbeat", false, "stale")
	hb.Protocol = fleetctl.ProtocolVersion - 1
	mustReport(t, keeper, req)
	check("transport skew", false, "incompatible_transport")
	hb.Protocol = fleetctl.ProtocolVersion
	hb.FleetFeatures = &fleetv1.FleetFeatures{ReaderVersions: []uint32{2}, ExecutorVersions: []uint32{1}}
	mustReport(t, keeper, req)
	check("unsupported reader, no fallback", false, "unsupported_reader")
	mustReport(t, keeper, heartbeatReport())
	check("old-reader replaces advertisement", false, "features_absent")
}

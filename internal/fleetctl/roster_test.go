package fleetctl_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestUpdateOrreryListsEveryHostsTomlHost checks that Hosts answers each host that Config.Hosts names, heard or not,
// and then each other host with a stored report or an unsettled item, in host order and each once. Host a is named and
// has never reported, host b is named and has sent a heartbeat, and host c is not named and has a queued UpdateOrrery.
func TestUpdateOrreryListsEveryHostsTomlHost(t *testing.T) {
	t.Parallel()
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now, Hosts: []string{"a", "b"}})
	const build = "synthetic-build"
	heartbeat := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Build: build, Protocol: fleetctl.ProtocolVersion},
	}}
	if _, err := keeper.Report(t.Context(), "b", heartbeat); err != nil {
		t.Fatalf("Report of b: %v", err)
	}
	update := queueUpdate(t, keeper, "c", "4444")

	want := []*fleetv1.HostRecord{
		{Name: "a"},
		{Name: "b", Heard: keeperStart, Build: build, Protocol: fleetctl.ProtocolVersion},
		{Name: "c", Updates: []*fleetv1.QueuedUpdate{{Id: update, TargetBuild: "4444"}}},
	}
	hosts, err := keeper.Hosts(t.Context())
	if err != nil {
		t.Fatalf("Hosts: %v", err)
	}
	if len(hosts) != len(want) {
		t.Fatalf("Hosts = %v, want %v", hosts, want)
	}
	for i := range want {
		if !proto.Equal(hosts[i], want[i]) {
			t.Errorf("Hosts[%d] = %v, want %v", i, hosts[i], want[i])
		}
	}
}

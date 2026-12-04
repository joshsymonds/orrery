package fleetctl_test

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// healthReport returns a report of health.
func healthReport(health *fleetv1.Health) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Health{Health: health}}
}

// TestHealthInboxKeeperStoresEachHealth checks that each Health a host reports is stored with its host time and the
// controller's receipt time, and that Keeper.Health returns the newest one with its receipt time.
func TestHealthInboxKeeperStoresEachHealth(t *testing.T) {
	t.Parallel()
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})

	firstHost := clock.now.Add(-7 * time.Second)
	first := &fleetv1.Health{Time: timestamppb.New(firstHost), Build: "synthetic-build-a"}
	mustReport(t, keeper, healthReport(first))

	clock.now = clock.now.Add(time.Minute)
	secondReceived := clock.now
	secondHost := secondReceived.Add(-2 * time.Second)
	second := &fleetv1.Health{Time: timestamppb.New(secondHost), Build: "synthetic-build-b"}
	mustReport(t, keeper, healthReport(second))

	got, received, err := keeper.Health(t.Context(), keeperHost)
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if !proto.Equal(got, second) || !received.Equal(secondReceived) {
		t.Errorf("Health = %v received %v, want the newest %v received %v", got, received, second, secondReceived)
	}

	row, ok, err := st.NewestHostHealth(t.Context(), keeperHost)
	if err != nil || !ok {
		t.Fatalf("NewestHostHealth = ok %t, err %v; want the stored health", ok, err)
	}
	if !row.HostTime.Equal(secondHost) || !row.Received.Equal(secondReceived) {
		t.Errorf("stored host time %v received %v, want %v received %v",
			row.HostTime, row.Received, secondHost, secondReceived)
	}
}

// TestHealthInboxKeeperHealthIsReach checks that a Health renews a host's reach as a heartbeat does: after a silence past
// OfflineAfter the host reads unreachable, and a Health it then reports turns it reachable, closes the channel that Reach
// returned before it, and sets the host's heard time to the Health's receipt time.
func TestHealthInboxKeeperHealthIsReach(t *testing.T) {
	t.Parallel()
	keeper, _, clock, timers := reachKeeper(t)
	mustReport(t, keeper, heartbeatReport())
	reachable, heardChanged := keeper.Reach(keeperHost)
	if !reachable {
		t.Fatalf("Reach after a heartbeat = unreachable, want reachable")
	}

	clock.now = clock.now.Add(fleetctl.OfflineAfter + time.Second)
	timers.fire(t, 0)
	<-heardChanged
	reachable, silent := keeper.Reach(keeperHost)
	if reachable {
		t.Fatalf("Reach after OfflineAfter of silence = reachable, want unreachable")
	}

	clock.now = clock.now.Add(time.Minute)
	received := clock.now
	mustReport(t, keeper, healthReport(&fleetv1.Health{Time: timestamppb.New(received.Add(-time.Second))}))
	if !isClosed(silent) {
		t.Fatalf("a Health after the silence did not close the channel Reach returned before it")
	}
	if reachable, _ := keeper.Reach(keeperHost); !reachable {
		t.Errorf("Reach after a Health = unreachable, want reachable")
	}
	if got := keeper.Heard(keeperHost); !got.Equal(received) {
		t.Errorf("Heard after a Health = %v, want its receipt time %v", got, received)
	}
}

// TestHealthInboxKeeperRefusesHealthWithoutTime checks that a Health with no time is refused, with an error that names
// the host, and that it stores no row.
func TestHealthInboxKeeperRefusesHealthWithoutTime(t *testing.T) {
	t.Parallel()
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now})

	_, err := keeper.Report(t.Context(), keeperHost, healthReport(&fleetv1.Health{Build: "synthetic-build-a"}))
	if err == nil || !strings.Contains(err.Error(), keeperHost) {
		t.Fatalf("Report of a health with no time = %v, want an error naming %s", err, keeperHost)
	}
	if _, ok, err := st.NewestHostHealth(t.Context(), keeperHost); err != nil || ok {
		t.Errorf("stored health after the refusal = ok %t, err %v; want no row and no error", ok, err)
	}
}

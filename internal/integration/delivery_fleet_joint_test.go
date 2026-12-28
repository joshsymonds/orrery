package integration_test

import (
	"strings"
	"testing"
)

// The independent watch sees both fenced systems through their durable
// receipts. Neither an ordinary switch nor a handback can bypass commit.
func TestDeliveryFleetJoint(t *testing.T) {
	t.Parallel()
	t.Run("verified", func(t *testing.T) {
		t.Parallel()
		jointFleet(t, false)
	})
	t.Run("handback", func(t *testing.T) {
		t.Parallel()
		jointFleet(t, true)
	})
}

func jointFleet(t *testing.T, back bool) {
	t.Helper()
	s := newFleetSite(t)
	for _, settings := range s.settings {
		settings["jointGuard"] = []string{"true"}
	}
	s.configure(t)
	node, control := s.ready(t)
	first := s.operation(fleetCanary, "node", node, fleetHealthy)
	second := s.operation(fleetController, "control", control, fleetHealthy)
	second["after"] = []fields{{"host": fleetCanary, "operation": "node"}}
	s.arm(t, second).want(t, "armed", 0)
	s.run(t, fleetCanary, first, "joint-reserve").want(t, "ready", 0)
	s.run(t, fleetController, second, "joint-reserve").want(t, "ready", 0)
	s.run(t, fleetController, nil, "joint-activate", "control").want(t, "refused", fleetStops)
	for _, verb := range []string{"joint-activate", "joint-check"} {
		s.run(t, fleetCanary, nil, verb, "node").want(t, "ready", 0)
		s.run(t, fleetController, nil, verb, "control").want(t, "ready", 0)
	}
	if back {
		s.run(t, fleetController, nil, "joint-handback", "control").want(t, "ready", 0)
		s.run(t, fleetCanary, nil, "joint-handback", "node").want(t, "ready", 0)
		s.run(t, fleetCanary, nil, "status", "node").want(t, "running", fleetWaits)
		s.run(t, fleetController, nil, "status", "control").want(t, "running", fleetWaits)
		s.write(t, "0", fleetCanary, "allow")
		s.run(t, fleetCanary, nil, "joint-return", "node").
			want(t, "refused", fleetStops).
			because(t, "the grant has ended")
		s.run(t, fleetCanary, nil, "status", "node").want(t, "running", fleetWaits)
		for _, host := range []string{fleetCanary, fleetController} {
			s.write(t, "9", host, "allow")
		}
		s.run(t, fleetController, nil, "joint-return", "control").
			want(t, "refused", fleetStops).
			because(t, "predecessor")
		for _, verb := range []string{"joint-check", "joint-return"} {
			s.run(t, fleetCanary, nil, verb, "node").want(t, "ready", 0)
			s.run(t, fleetController, nil, verb, "control").want(t, "ready", 0)
		}
		for _, host := range []string{fleetController, fleetCanary} {
			seen := s.run(t, host, nil, "observe")
			if seen.Now == nil || !seen.Now.Healthy || seen.Now.System != s.path("store", "nixos-"+host+"-1") {
				t.Fatalf("handback on %s: %+v", host, seen.Now)
			}
		}
		s.alerted(t, second).want(t, "notified", fleetStops)
		alerts := s.received(t, "alert")
		if len(alerts) != 1 {
			t.Fatalf("handback alerts: %v", alerts)
		}
		recovery, _ := alerts[0]["recovery"].(string)
		if !strings.Contains(recovery, "joint-status control") || strings.Contains(recovery, "recover control") {
			t.Fatalf("handback advice: %s", recovery)
		}
		return
	}
	for _, verb := range []string{"joint-commit", "joint-check", "joint-finish"} {
		s.run(t, fleetCanary, nil, verb, "node").want(t, "ready", 0)
		s.run(t, fleetController, nil, verb, "control").want(t, "ready", 0)
	}
	s.run(t, fleetController, nil, "joint-handback", "control").want(t, "refused", fleetStops)
	s.settled(t, fleetController, "control").want(t, "healthy", 0)
	s.alerted(t, second).want(t, "disarmed", 0)
}

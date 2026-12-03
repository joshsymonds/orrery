package fleetctl

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestHealthInboxWireHasNoHostState reads the descriptors of the fleet proto and fails unless the wire has retired the
// host_state ask and the heartbeat's load fields. Work keeps holder_alive, which stays a point-in-time ask. Heartbeat
// keeps its panes, folders, roots, build and protocol, and ReportRequest carries the health that replaces its load.
func TestHealthInboxWireHasNoHostState(t *testing.T) {
	file := fleetv1.File_orrery_fleet_v1_fleet_proto
	fields := func(t *testing.T, message protoreflect.Name) protoreflect.FieldDescriptors {
		t.Helper()
		md := file.Messages().ByName(message)
		if md == nil {
			t.Fatalf("the fleet proto has no message %s", message)
		}
		return md.Fields()
	}

	t.Run("work_has_no_host_state", func(t *testing.T) {
		work := fields(t, "Work")
		if work.ByName("host_state") != nil {
			t.Error("Work has a host_state field, want none")
		}
		if work.ByName("holder_alive") == nil {
			t.Error("Work has no holder_alive field, want one")
		}
	})

	t.Run("result_has_no_host_state", func(t *testing.T) {
		if fields(t, "Result").ByName("host_state") != nil {
			t.Error("Result has a host_state field, want none")
		}
	})

	t.Run("no_host_state_message", func(t *testing.T) {
		for _, name := range []protoreflect.Name{"HostState", "HostStateAnswer"} {
			if file.Messages().ByName(name) != nil {
				t.Errorf("the fleet proto has a message %s, want none", name)
			}
		}
	})

	t.Run("heartbeat_has_no_load", func(t *testing.T) {
		heartbeat := fields(t, "Heartbeat")
		for _, name := range []protoreflect.Name{"load_percent", "memory_percent"} {
			if heartbeat.ByName(name) != nil {
				t.Errorf("Heartbeat has a %s field, want none", name)
			}
		}
		for _, name := range []protoreflect.Name{"panes", "folders", "roots", "build", "protocol"} {
			if heartbeat.ByName(name) == nil {
				t.Errorf("Heartbeat has no %s field, want one", name)
			}
		}
	})

	t.Run("report_request_has_health", func(t *testing.T) {
		if fields(t, "ReportRequest").ByName("health") == nil {
			t.Error("ReportRequest has no health field, want one")
		}
	})
}

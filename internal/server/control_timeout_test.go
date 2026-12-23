package server

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// TestControlZeroTimeoutIsTheDefault checks that a Control service given no timeout bounds each forward by
// defaultControlTimeout, ten seconds, and that a timeout it is given is kept. TestControlDeadlineExceeded checks that
// the bound ends a forward that does not return.
func TestControlZeroTimeoutIsTheDefault(t *testing.T) {
	t.Parallel()
	if defaultControlTimeout != 10*time.Second {
		t.Fatalf("defaultControlTimeout = %v, want 10s", defaultControlTimeout)
	}
	if got := newControlServer(nil, 0, "", nil, "", nil, nil).timeout; got != defaultControlTimeout {
		t.Errorf("timeout with none given = %v, want defaultControlTimeout %v", got, defaultControlTimeout)
	}
	if got := newControlServer(nil, time.Second, "", nil, "", nil, nil).timeout; got != time.Second {
		t.Errorf("timeout given 1s = %v, want 1s", got)
	}
}

type startDeadlineFleet struct {
	fleetv1connect.HostsClient
	deadline time.Time
}

func (f *startDeadlineFleet) Call(
	ctx context.Context,
	_ *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	f.deadline, _ = ctx.Deadline()
	return nil, connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
}

func TestStartBoundsRemoteFolderCheck(t *testing.T) {
	t.Parallel()
	fleet := new(startDeadlineFleet)
	c := controlServer{fleet: fleet, hosts: map[string]struct{}{"remote": {}}, timeout: time.Second}
	before := time.Now()
	_, err := c.Start(context.Background(), connect.NewRequest(&orreryv1.StartRequest{Host: "remote", Dir: "/repo"}))
	if fleet.deadline.Before(before.Add(c.timeout)) || fleet.deadline.After(time.Now().Add(c.timeout)) {
		t.Fatalf("folder check deadline %v, want the configured Start deadline", fleet.deadline)
	}
	if connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("Start: %v, want deadline exceeded", err)
	}
}

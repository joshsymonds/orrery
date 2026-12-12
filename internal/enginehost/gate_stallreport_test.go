package enginehost

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// stallLaunchHost is this machine, which records each Launch it is asked for, as a gate's Host sees the launch.
type stallLaunchHost struct {
	*hostexec.Local
	launches []hostexec.Launch
}

// Launch records cfg, then launches the gate as this machine does.
func (h *stallLaunchHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	h.launches = append(h.launches, cfg)
	return h.Local.Launch(ctx, cfg)
}

// stallGrantPools are the pools of the stall report tests: each request is granted as fakeGatePools grants it, with
// expected as the expectation of the grant.
type stallGrantPools struct {
	*fakeGatePools
	expected grants.Expectation
}

// Acquire grants the request as fakeGatePools does, after setting the expectation of the grant to expected.
func (p stallGrantPools) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	return p.fakeGatePools.Acquire(ctx, req, func(event grants.Event) error {
		if event.Grant != nil {
			granted := *event.Grant
			granted.Expected = p.expected
			event.Grant = &granted
		}
		return send(event)
	})
}

// stallReportLaunch runs a gate queued with gateGrantRequest on pools, launched on a stallLaunchHost, and returns the
// Launch that host was asked for. The gate's child exits at once, which is not what the tests judge.
func stallReportLaunch(t *testing.T, pools PoolCommands) hostexec.Launch {
	t.Helper()
	host := &stallLaunchHost{Local: hostexec.NewLocal()}
	if _, err := runGrantedGate(t.Context(), pools, gateGrantRequest(), gateRun{
		Host:  host,
		Argv:  []string{"/bin/sh", "-c", "exit 0"},
		Dir:   t.TempDir(),
		Limit: time.Minute,
	}); err != nil {
		t.Fatalf("runGrantedGate: %v", err)
	}
	if len(host.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(host.launches))
	}
	return host.launches[0]
}

// TestStallReportLaunchGrantPointReachesHost checks that a gate granted with a stall point launches with that point and
// the number of runs it is read from: the grant's expectation gives 1.5 seconds over 7 runs.
func TestStallReportLaunchGrantPointReachesHost(t *testing.T) {
	t.Parallel()
	got := stallReportLaunch(t, stallGrantPools{
		fakeGatePools: &fakeGatePools{},
		expected:      grants.Expectation{StallPointUsec: 1_500_000, StallPointRuns: 7},
	})
	if got.StallPoint != 1500*time.Millisecond || got.StallPointRuns != 7 {
		t.Fatalf("launch stall point = %v over %d runs, want 1.5s over 7 runs", got.StallPoint, got.StallPointRuns)
	}
}

// TestStallReportLaunchNoGrantPointLaunchesZero checks that a gate whose grant has no stall point launches with zero.
func TestStallReportLaunchNoGrantPointLaunchesZero(t *testing.T) {
	t.Parallel()
	got := stallReportLaunch(t, stallGrantPools{fakeGatePools: &fakeGatePools{}})
	if got.StallPoint != 0 || got.StallPointRuns != 0 {
		t.Fatalf("launch stall point = %v over %d runs, want none", got.StallPoint, got.StallPointRuns)
	}
}

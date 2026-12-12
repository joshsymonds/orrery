package fleethost_test

import (
	"context"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gateSpecKeeper is the Keeper of a host that records the GateSpec of each gate launch it is asked to carry out. Every Work is
// carried out on the localKeeper, as the host's node carries it out.
type gateSpecKeeper struct {
	*localKeeper
	specsMu sync.Mutex
	specs   []*fleetv1.GateSpec
}

// Compile-time check that *gateSpecKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*gateSpecKeeper)(nil)

// CallHost records the GateSpec of a gate launch, then carries the Work out on the localKeeper.
func (k *gateSpecKeeper) CallHost(ctx context.Context, name string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if launch := work.GetGateLaunch(); launch != nil {
		k.specsMu.Lock()
		k.specs = append(k.specs, launch.GetGate())
		k.specsMu.Unlock()
	}
	return k.localKeeper.CallHost(ctx, name, work)
}

// launched returns the GateSpec of each gate launch the keeper was asked for, in order.
func (k *gateSpecKeeper) launched() []*fleetv1.GateSpec {
	k.specsMu.Lock()
	defer k.specsMu.Unlock()
	return append([]*fleetv1.GateSpec(nil), k.specs...)
}

// TestStallReportLaunchGateSpecCarriesPoint checks that a gate Exec launches sends its stall point and the number of runs the
// point is read from in the GateSpec of the launch, and that the gate then runs to its end. The point is 1.5 seconds over 7
// runs, which the GateSpec gives in microseconds and as a count.
func TestStallReportLaunchGateSpecCarriesPoint(t *testing.T) {
	t.Parallel()
	stateDir := shortStateDir(t)
	const session = "stall-point"
	fifo := makeFIFO(t)
	keeper := &gateSpecKeeper{localKeeper: &localKeeper{local: hostexec.NewLocal()}}
	exec := newHost(keeper).Exec()
	held, err := exec.Launch(t.Context(), hostexec.Launch{
		StateDir:       stateDir,
		Session:        session,
		Path:           "/bin/sh",
		Args:           []string{"-c", gateScript},
		Env:            []string{"RELEASE=" + fifo},
		Limit:          gateLimit,
		StallPoint:     1500 * time.Millisecond,
		StallPointRuns: 7,
	})
	if err != nil {
		t.Fatalf("Launch %s: %v", session, err)
	}
	dir, err := exec.SessionDir(filepath.Join(stateDir, "holders"), session)
	if err != nil {
		t.Fatalf("SessionDir %s: %v", session, err)
	}
	t.Cleanup(func() {
		if clearErr := exec.Clear(context.WithoutCancel(t.Context()), dir); clearErr != nil {
			t.Errorf("clear %s: %v", dir, clearErr)
		}
	})
	release(t, fifo)
	requireGateEnded(t, held)

	specs := keeper.launched()
	if len(specs) != 1 {
		t.Fatalf("gate launches = %d, want 1", len(specs))
	}
	if got := specs[0]; got.GetStallPointUsec() != 1_500_000 || got.GetStallPointRuns() != 7 {
		t.Fatalf("GateSpec stall point = %d usec over %d runs, want 1500000 usec over 7 runs",
			got.GetStallPointUsec(), got.GetStallPointRuns())
	}
}

// TestStallReportLaunchRefusesRunsOutsideInt32 checks that a gate Exec launches refuses a stall point run count the GateSpec
// cannot carry, before any Work is sent: the launch fails and the keeper is asked for no gate launch.
func TestStallReportLaunchRefusesRunsOutsideInt32(t *testing.T) {
	t.Parallel()
	keeper := &gateSpecKeeper{localKeeper: &localKeeper{local: hostexec.NewLocal()}}
	exec := newHost(keeper).Exec()
	_, err := exec.Launch(t.Context(), hostexec.Launch{
		StateDir:       shortStateDir(t),
		Session:        "stall-runs",
		Path:           "/bin/sh",
		Args:           []string{"-c", gateScript},
		Limit:          gateLimit,
		StallPointRuns: math.MaxInt32 + 1,
	})
	if err == nil {
		t.Fatal("Launch with runs outside int32 succeeded, want a refusal")
	}
	if specs := keeper.launched(); len(specs) != 0 {
		t.Fatalf("gate launches = %d, want none after the refusal", len(specs))
	}
}

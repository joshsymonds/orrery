package enginehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

// physFenceGate is the managed gate the physical fence tests run: the gate of TestFleetR9_ManagedTransport, carrying check
// as its physical proof. started counts the Started effect, which runs before any dispatch.
type physFenceGate struct {
	run     gateRun
	req     grants.Request
	host    *managedHost
	started int
}

func newPhysFenceGate(t *testing.T, x *dispatchFixture, check *physicalCheck) *physFenceGate {
	t.Helper()
	g := &physFenceGate{host: newManagedPort().host}
	dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
	g.run = gateRun{
		Live:     NewLiveRuns(nil),
		Argv:     x.work.Invocation.Launch,
		Dir:      dir,
		Base:     "base",
		Limit:    time.Minute,
		Host:     g.host,
		Gate:     reportGateName,
		StateDir: gateShortStateDir(t),
		Name:     "session",
		Ledger:   gateLedger{now: commandTestTime},
		Run:      store.ProcessRun{Step: "session", Round: 1},
		Started: func(context.Context, string, string) error {
			g.started++
			return nil
		},
	}
	g.run.work.proof = check
	g.req = costLedgerRequest(grants.KindStepGate, x.work.Binding.Argv)
	return g
}

// physFenceIngress is the ruled ingress of the managed transport under a pool that grants the fixture's reservation, with
// transport as its transport. It returns the grant the pool holds.
func physFenceIngress(x *dispatchFixture, transport FleetTransport) (*FleetIngress, grants.Grant) {
	held := grants.Grant{
		ID:     x.work.Reservation.Use.Attempt.GrantID,
		Placed: grants.Candidate{Machine: "worker", Runner: "owner", Class: "pc"},
		Fleet:  &x.work.Reservation,
	}
	pool := &dispatchPool{fakeGatePools: &fakeGatePools{}, grant: held}
	work := x.dispatch.ports.Work
	return &FleetIngress{PoolCommands: pool, Resolve: work.Resolve, Binder: work, Transport: transport}, held
}

// boundPhysicalCheck is the check bind leaves for use: its placement is ruled, and its fence is use's attempt.
func boundPhysicalCheck(use fleet.Use) *physicalCheck {
	attempt := &v1.ProofRecord_Attempt{
		AttemptId:     "row",
		WardenRequest: use.Attempt.RequestID,
		WardenAttempt: use.Attempt.AttemptID,
		WardenWork:    "row",
		Capture:       "row",
		Host:          use.Attempt.Machine.GetMachineId(),
	}
	return &physicalCheck{saved: ProofPlacement{
		Initial:     attempt,
		Current:     attempt,
		Fence:       use.Attempt,
		Holder:      "holder",
		Launch:      "launch",
		Environment: "environment",
	}}
}

// TestPhysicalFenceManagedBinding refuses a physical proof on the managed transport that holds no authenticated binding for
// the attempt it would run under, before any start or dispatch, and on reattach. Ordinary managed work is not refused.
func TestPhysicalFenceManagedBinding(t *testing.T) {
	t.Run("fresh-unbound-proof-refused-before-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		g := newPhysFenceGate(t, x, &physicalCheck{})
		ingress, _ := physFenceIngress(x, x.dispatch)
		_, err := runGrantedGate(t.Context(), ingress, g.req, g.run)
		if !errors.Is(err, errProofUnbound) || g.started != 0 || x.starts != 0 || g.host.calls.Load() != 0 {
			t.Fatalf("unbound fresh proof: err=%v started=%d starts=%d local=%d",
				err, g.started, x.starts, g.host.calls.Load())
		}
	})
	t.Run("reattach-unbound-proof-refused", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		g := newPhysFenceGate(t, x, &physicalCheck{})
		ingress, held := physFenceIngress(x, activeTransport{FleetTransport: x.dispatch, use: use})
		_, err := readoptGrantedGate(t.Context(), ingress, g.req, g.run, held.ID)
		if !errors.Is(err, errProofUnbound) || g.started != 0 || x.starts != 0 || x.reconnects != 0 {
			t.Fatalf("unbound reattach: err=%v started=%d starts=%d reconnects=%d",
				err, g.started, x.starts, x.reconnects)
		}
	})
	t.Run("reattach-bound-to-earlier-attempt-refused", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		check := boundPhysicalCheck(use)
		check.saved.Fence.AttemptID = "attempt-0"
		g := newPhysFenceGate(t, x, check)
		ingress, held := physFenceIngress(x, activeTransport{FleetTransport: x.dispatch, use: use})
		_, err := readoptGrantedGate(t.Context(), ingress, g.req, g.run, held.ID)
		if !errors.Is(err, errProofUnbound) || g.started != 0 || x.starts != 0 || x.reconnects != 0 {
			t.Fatalf("earlier-attempt reattach: err=%v started=%d starts=%d reconnects=%d",
				err, g.started, x.starts, x.reconnects)
		}
	})
	t.Run("reattach-bound-proof-not-refused", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		g := newPhysFenceGate(t, x, boundPhysicalCheck(use))
		ingress, held := physFenceIngress(x, activeTransport{FleetTransport: x.dispatch, use: use})
		_, err := readoptGrantedGate(t.Context(), ingress, g.req, g.run, held.ID)
		if errors.Is(err, errProofUnbound) || g.started != 0 || x.starts != 0 {
			t.Fatalf("bound reattach refused: err=%v started=%d starts=%d", err, g.started, x.starts)
		}
	})
}

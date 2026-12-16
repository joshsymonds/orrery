package enginehost

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// TestReviewedOriginsFromCoordinator checks the executor NewProofCoordinator builds resolves managed origins only from the
// composition's real work authority. Anything else leaves Origins nil, which refuses managed projectExchange checks.
func TestReviewedOriginsFromCoordinator(t *testing.T) {
	trusted := func(_ context.Context, name, _ string) (FleetOrigin, error) {
		return FleetOrigin{Authority: fleet.Authority{Name: name}}, nil
	}
	executorOf := func(t *testing.T, captures *Captures) *ProofPhysical {
		t.Helper()
		executor, ok := NewProofCoordinator(epicTestStore(t), captures, nil, nil, nil).Services.Executor.(*ProofPhysical)
		if !ok {
			t.Fatal("coordinator executor is not a ProofPhysical")
		}
		return executor
	}
	t.Run("ruled-authority-origins", func(t *testing.T) {
		work := &workAuthority{origins: trusted}
		ingress := &FleetIngress{PoolCommands: &fakeGatePools{}, Binder: work}
		executor := executorOf(t, &Captures{captures: evidenceCapture{pools: ingress}})
		if executor.Origins == nil {
			t.Fatal("managed origins were not wired from the ruled work authority")
		}
		got, err := executor.Origins(t.Context(), "studio", "/repo")
		if err != nil || got.Authority.Name != "studio" {
			t.Fatalf("origin = %+v, %v; want the authority's origin for studio", got, err)
		}
	})
	t.Run("binder-that-is-not-the-authority", func(t *testing.T) {
		ingress := &FleetIngress{PoolCommands: &fakeGatePools{}, Binder: fleet.LocalBinder{}}
		if executor := executorOf(t, &Captures{captures: evidenceCapture{pools: ingress}}); executor.Origins != nil {
			t.Fatal("a binder that is not the work authority supplied origins")
		}
	})
	t.Run("unruled-pools-refused", func(t *testing.T) {
		if executor := executorOf(
			t,
			&Captures{captures: evidenceCapture{pools: &fakeGatePools{}}},
		); executor.Origins != nil {
			t.Fatal("unruled pools supplied origins")
		}
	})
	t.Run("no-captures", func(t *testing.T) {
		if executor := executorOf(t, nil); executor.Origins != nil {
			t.Fatal("no captures supplied origins")
		}
	})
	t.Run("ruled-authority-without-origins", func(t *testing.T) {
		ingress := &FleetIngress{PoolCommands: &fakeGatePools{}, Binder: &workAuthority{}}
		executor := executorOf(t, &Captures{captures: evidenceCapture{pools: ingress}})
		if executor.Origins != nil {
			t.Fatal("an authority without origins supplied origins")
		}
	})
}

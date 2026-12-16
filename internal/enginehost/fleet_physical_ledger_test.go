package enginehost

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// ledgerChecks is the durable proof-check store of the production coordinator: proofChecks over a ProofRunStore on a
// local test ledger. Its BindProofCheck is the code a managed checkpoint reaches, not a stand-in.
func ledgerChecks(t *testing.T) *proofChecks {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.db"), storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &proofChecks{ProofRunStore: &store.ProofRunStore{Ledger: st}}
}

// ledgerCheck is checkpointCheck resolved as ProofPhysical.resolve leaves a proof the ledger carries: its run is the
// Warden request of the fence the gate holds, as proofChecks.ProofCheck sets it, and, when consumers is set, its
// execution names the consumer that asked for it.
func ledgerCheck(durable ProofCheckStore, x *dispatchFixture, consumers bool) *physicalCheck {
	check := checkpointCheck(durable)
	check.spec.RunID = x.work.Reservation.Use.Attempt.RequestID
	if consumers {
		check.work.Source.Execution.Consumers = []*v1.ProofRecord_Consumer{{
			ConsumerId:  "consumer",
			Requirement: "R1",
			Phase:       "green",
			Obligation:  "read",
			Expectation: "opens",
		}}
	}
	return check
}

// TestPhysicalLedgerCheckpoint runs the managed gate through the real durable proof ledger. A proof the ledger refuses,
// for missing consumers, a run that is not its Warden request, or no reservation in the ledger, stops the gate before any
// start, and nothing is written to the ledger. The bind itself is the production BindProofCheck.
func TestPhysicalLedgerCheckpoint(t *testing.T) {
	t.Run("unreserved-proof-refused-by-ledger-before-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		durable := ledgerChecks(t)
		g := newPhysFenceGate(t, x, ledgerCheck(durable, x, true))
		ingress, _ := physFenceIngress(x, x.dispatch)
		_, err := runGrantedGate(t.Context(), ingress, g.req, g.run)
		if !errors.Is(err, proof.ErrStale) || !strings.Contains(err.Error(), "bind placement") ||
			g.started != 0 || x.starts != 0 || x.reconnects != 0 {
			t.Fatalf("unreserved proof: err=%v started=%d starts=%d reconnects=%d",
				err, g.started, x.starts, x.reconnects)
		}
		fence := proof.Fence{WorkID: "proof", Generation: checkpointGeneration}
		if data, err := durable.Ledger.ProofPlacement(t.Context(), fence); err != nil || len(data) != 0 {
			t.Fatalf("placement written for an unreserved proof: data=%d err=%v", len(data), err)
		}
	})
	t.Run("missing-consumers-refused-before-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		durable := ledgerChecks(t)
		g := newPhysFenceGate(t, x, ledgerCheck(durable, x, false))
		ingress, _ := physFenceIngress(x, x.dispatch)
		_, err := runGrantedGate(t.Context(), ingress, g.req, g.run)
		if !errors.Is(err, proof.ErrForbidden) || g.started != 0 || x.starts != 0 || x.reconnects != 0 {
			t.Fatalf("missing consumers: err=%v started=%d starts=%d reconnects=%d",
				err, g.started, x.starts, x.reconnects)
		}
	})
	t.Run("run-not-warden-request-refused-before-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		durable := ledgerChecks(t)
		check := ledgerCheck(durable, x, true)
		check.spec.RunID = "run-proof"
		g := newPhysFenceGate(t, x, check)
		ingress, _ := physFenceIngress(x, x.dispatch)
		_, err := runGrantedGate(t.Context(), ingress, g.req, g.run)
		if !errors.Is(err, proof.ErrForbidden) || g.started != 0 || x.starts != 0 || x.reconnects != 0 {
			t.Fatalf("run not the warden request: err=%v started=%d starts=%d reconnects=%d",
				err, g.started, x.starts, x.reconnects)
		}
	})
	t.Run("reserved-proof-bound-before-single-start", func(t *testing.T) {
		st := reservedStore(t)
		run := reservedRunFor(t, st)
		durable := &proofChecks{ProofRunStore: &store.ProofRunStore{Ledger: st}, recipe: reservedRecipe}
		res, err := durable.ReserveOrJoin(t.Context(), run.event, run.set)
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		spec, saved, err := durable.ProofCheck(t.Context(), run.event.Authority, res.Work)
		if err != nil {
			t.Fatalf("proof check: %v", err)
		}
		x := newDispatchFixture(t)
		// The ledger's warden request is the proof's own identity, so the fleet ruling the gate holds must be issued under it.
		// The dispatch fixture is issued under its own request; until it is built from the reserved request, the gate refuses.
		if got := x.work.Reservation.Use.Attempt.RequestID; got != res.Work.WardenRequest {
			t.Fatalf("fleet ruling issued for request %q, want the ledger's warden request %q", got, res.Work.WardenRequest)
		}
		check := &physicalCheck{
			store:   durable,
			spec:    spec,
			saved:   saved,
			work:    res.Work,
			capture: evidenceCapture{row: &store.Capture{ID: "row"}},
			dir:     "/work/proof",
			ready:   make(chan *v1.ProofRecord_Attempt, 1),
			done:    make(chan struct{}),
		}
		g := newPhysFenceGate(t, x, check)
		placed := 0
		started := g.run.Started
		g.run.Started = func(ctx context.Context, grant, holder string) error {
			data, readErr := st.ProofPlacement(ctx, res.Work.Fence)
			if readErr != nil || len(data) == 0 {
				t.Fatalf("start before a durable placement: data=%d err=%v", len(data), readErr)
			}
			placed = len(data)
			return started(ctx, grant, holder)
		}
		ingress, _ := physFenceIngress(x, x.dispatch)
		if _, err = runGrantedGate(t.Context(), ingress, g.req, g.run); err != nil {
			t.Fatalf("reserved proof: %v", err)
		}
		if placed == 0 || x.starts != 1 || g.started != 1 {
			t.Fatalf("launches: placed=%d starts=%d started=%d, want one start after a durable placement",
				placed, x.starts, g.started)
		}
	})
}

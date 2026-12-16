package enginehost

import (
	"context"
	"errors"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkpointGeneration is the generation of the proof the checkpoint tests run. Its placement must carry this generation,
// the proof's, and not any queue revision.
const checkpointGeneration = 3

// checkpointStore is the durable proof-check store a managed checkpoint writes. It binds a placement only for the proof's
// generation and its previous placement, and it records the starts and launches made when each placement was bound.
type checkpointStore struct {
	ProofCheckStore
	x             *dispatchFixture
	g             *physFenceGate
	bound         []ProofPlacement
	startsAtBind  []int
	startedAtBind []int
	saved         ProofPlacement
}

func (s *checkpointStore) BindProofCheck(_ context.Context, key proof.Fence, prev, next ProofPlacement) error {
	if key.Generation != checkpointGeneration || next.Current.GetGeneration() != key.Generation ||
		prev.Fence.AttemptID != s.saved.Fence.AttemptID {
		return proof.ErrStale
	}
	s.saved = next
	s.bound = append(s.bound, next)
	s.startsAtBind = append(s.startsAtBind, s.x.starts)
	s.startedAtBind = append(s.startedAtBind, s.g.started)
	return nil
}

// checkpointCheck is a physical check resolved from its authorized source, as ProofPhysical.resolve leaves it: it has a
// durable store, a capture row, and a ready channel that bind signals. Nothing has been checkpointed yet.
func checkpointCheck(durable ProofCheckStore) *physicalCheck {
	return &physicalCheck{
		store: durable,
		spec:  ProofCheck{RunID: "run-proof"},
		work: proof.RunWork{
			Fence: proof.Fence{WorkID: "proof", Generation: checkpointGeneration},
			Source: proof.MemberSet{
				RequestID: "request",
				Execution: &v1.ProofRecord_Execution{ManifestId: "manifest", Generation: checkpointGeneration},
			},
		},
		capture: evidenceCapture{row: &store.Capture{ID: "row"}},
		dir:     "/work/proof",
		ready:   make(chan *v1.ProofRecord_Attempt, 1),
		done:    make(chan struct{}),
	}
}

// TestPhysicalFenceManagedCheckpoint binds a fully authorized physical proof on the managed transport before its start, so
// the one launch the managed transport makes runs under a checkpoint. A reattach whose attempt moved past that checkpoint is
// refused before any reconnect.
func TestPhysicalFenceManagedCheckpoint(t *testing.T) {
	t.Run("bound-before-start-then-single-launch", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		durable := &checkpointStore{x: x}
		check := checkpointCheck(durable)
		g := newPhysFenceGate(t, x, check)
		durable.g = g
		ingress, _ := physFenceIngress(x, x.dispatch)
		if _, err := runGrantedGate(t.Context(), ingress, g.req, g.run); err != nil {
			t.Fatalf("checkpointed proof: %v", err)
		}
		if len(durable.bound) != 1 || !sameFence(durable.bound[0].Fence, use.Attempt) ||
			durable.bound[0].Current.GetGeneration() != checkpointGeneration {
			t.Fatalf("checkpoint = %+v, want one placement on the held attempt at generation %d",
				durable.bound, checkpointGeneration)
		}
		if durable.startsAtBind[0] != 0 || durable.startedAtBind[0] != 0 {
			t.Fatalf("checkpoint bound after a start: starts=%d started=%d", durable.startsAtBind[0], durable.startedAtBind[0])
		}
		if x.starts != 1 || g.started != 1 {
			t.Fatalf("launches: starts=%d started=%d, want one each", x.starts, g.started)
		}
	})
	t.Run("reattach-after-attempt-moved-refused", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		durable := &checkpointStore{x: x}
		first := newPhysFenceGate(t, x, checkpointCheck(durable))
		durable.g = first
		ingress, _ := physFenceIngress(x, x.dispatch)
		if _, err := runGrantedGate(t.Context(), ingress, first.req, first.run); err != nil {
			t.Fatalf("checkpointed proof: %v", err)
		}
		if len(durable.bound) != 1 {
			t.Fatalf("checkpoints = %d, want 1", len(durable.bound))
		}
		moved := use
		moved.Attempt.AttemptID = "attempt-moved"
		reattach := newPhysFenceGate(t, x, &physicalCheck{saved: durable.saved})
		ingress, held := physFenceIngress(x, activeTransport{FleetTransport: x.dispatch, use: moved})
		_, err := readoptGrantedGate(t.Context(), ingress, reattach.req, reattach.run, held.ID)
		if !errors.Is(err, errProofUnbound) || x.starts != 1 || x.reconnects != 0 || len(durable.bound) != 1 {
			t.Fatalf("moved attempt reattach: err=%v starts=%d reconnects=%d checkpoints=%d",
				err, x.starts, x.reconnects, len(durable.bound))
		}
	})
}

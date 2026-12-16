package enginehost

import (
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// physicalProofRow is the in-memory capture row a reserved physical proof admits under. It is never stored: it has no
// step, and its one brief is the proof's Warden request, so the store cannot confirm it before placement.
const physicalProofRow = "proof-row"

// physicalProofInvocation is the occurrence a physical proof presents to Resolve: a capture with an empty step, the proof's
// request, and its in-memory row. The occurrence is otherwise the fixture's real capture.
func physicalProofInvocation(x *occurrenceFixture, sel *ReviewedSelector) FleetInvocation {
	inv := x.invocation(sel)
	inv.ID = physicalProofRow
	inv.Briefs = []string{"request-proof"}
	inv.proofRequest = "request-proof"
	inv.Arrived = x.run.Created
	return inv
}

// physicalProofExpected is the producer's reservation for the physical proof. Its proof-only facts are literals, and its
// observed facts are the ones the candidate observes for the same occurrence, from the real workspace inputs.
func physicalProofExpected(t *testing.T, x *occurrenceFixture) ReviewedSelector {
	t.Helper()
	source, err := x.authority(t.Context(), t, nil).Resolve(t.Context(), x.invocation(nil))
	if err != nil {
		t.Fatalf("ordinary resolution: %v", err)
	}
	inv := physicalProofInvocation(x, nil)
	observed, err := reviewedObserved(inv, source.Inputs, inv.Arrived)
	if err != nil {
		t.Fatal(err)
	}
	id := observed.Identity
	id.Work, id.Generation = "proof-work", 1
	id.Manifest = signalIdentity("manifest", "physical-proof")
	id.Reviewed = x.reviewed
	return ReviewedSelector{Identity: id, Launch: observed.Launch}
}

// TestReviewedPhysicalAdmission admits a reserved physical proof at Resolve through its independently reopened reservation,
// before any placement or start. An ordinary proof, a substituted occurrence and a proof without complete ports are refused.
func TestReviewedPhysicalAdmission(t *testing.T) {
	t.Run("reopened-reservation-admits-physical-proof", func(t *testing.T) {
		x := newOccurrenceFixture(t)
		expected := physicalProofExpected(t, x)
		producer := &occurrenceProducer{expected: expected, source: x.reviewed}
		sel := expected
		ctx := t.Context()
		authorized, err := x.authority(ctx, t, producer.ports).Resolve(ctx, physicalProofInvocation(x, &sel))
		if err != nil || producer.reopens != 1 || producer.checkpoints != 0 || authorized.reviewed == nil ||
			!authorized.reviewed.authorized() || authorized.reviewed.Identity != expected.Identity {
			t.Fatalf("physical proof: err=%v reopens=%d checkpoints=%d", err, producer.reopens, producer.checkpoints)
		}
	})

	t.Run("ordinary-physical-proof-refused-without-authority", func(t *testing.T) {
		x := newOccurrenceFixture(t)
		expected := physicalProofExpected(t, x)
		producer := &occurrenceProducer{expected: expected, source: x.reviewed}
		_, err := x.authority(t.Context(), t, producer.ports).Resolve(t.Context(), physicalProofInvocation(x, nil))
		if err == nil || producer.reopens != 0 || producer.checkpoints != 0 {
			t.Fatalf("ordinary physical proof: err=%v reopens=%d", err, producer.reopens)
		}
	})

	t.Run("substituted-physical-proof-refused-before-placement", func(t *testing.T) {
		x := newOccurrenceFixture(t)
		expected := physicalProofExpected(t, x)
		producer := &occurrenceProducer{expected: expected, source: x.reviewed}

		tampered := expected
		tampered.Identity.Capture = "another-row"
		_, err := x.authority(t.Context(), t, producer.ports).
			Resolve(t.Context(), physicalProofInvocation(x, &tampered))
		if !errors.Is(err, ErrReviewedSubstitution) || producer.checkpoints != 0 {
			t.Fatalf("tampered capture: err=%v checkpoints=%d", err, producer.checkpoints)
		}

		// A producer that retains a stale selection passes Open, so the candidate's own observation refuses it.
		stale := &occurrenceProducer{expected: expected, source: x.reviewed}
		stale.expected.Identity.Selection = "stale-selection"
		staleSel := stale.expected
		_, err = x.authority(t.Context(), t, stale.ports).Resolve(t.Context(), physicalProofInvocation(x, &staleSel))
		if !errors.Is(err, ErrReviewedSubstitution) || stale.reopens != 1 || stale.checkpoints != 0 {
			t.Fatalf("stale producer: err=%v reopens=%d", err, stale.reopens)
		}
	})

	t.Run("malformed-physical-proof-refused-without-ports", func(t *testing.T) {
		x := newOccurrenceFixture(t)
		expected := physicalProofExpected(t, x)
		producer := &occurrenceProducer{expected: expected, source: x.reviewed}
		withoutConsume := producer.ports()
		withoutConsume.Consume = nil
		sel := expected
		_, err := x.authority(t.Context(), t, func() ReviewedPorts { return withoutConsume }).Resolve(
			t.Context(), physicalProofInvocation(x, &sel))
		if !errors.Is(err, ErrReviewedAuthority) || producer.reopens != 0 {
			t.Fatalf("incomplete ports: err=%v reopens=%d", err, producer.reopens)
		}
	})
}

// TestReviewedPhysicalSelectorCarried checks that a gate's reviewed selector reaches the occurrence it resolves. Without
// it the invocation drops the reservation, and a reviewed proof is judged as an ordinary one.
func TestReviewedPhysicalSelectorCarried(t *testing.T) {
	sel := &ReviewedSelector{Identity: ReviewedIdentity{Work: "proof-work", Generation: 1, Request: "request-proof"}}
	row := &store.Capture{ID: physicalProofRow, Created: time.Unix(1700000000, 0)}
	c := &gateCourse{run: gateRun{reviewed: sel, work: managedWork{capture: row}}}
	if inv := c.invocation("grant-1"); inv.reviewed != sel {
		t.Fatalf("invocation dropped the reviewed selector: got %v", inv.reviewed)
	}
}

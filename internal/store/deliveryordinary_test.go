//go:build orrery_private_delivery

package store

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ordinary"
)

// These tests describe the private ordinary delivery's Director attention. Run them with
// ORRERY_PRIVATE_DELIVERY=ordinary-v1 go test -tags orrery_private_delivery -run Ordinary ./internal/store.
func requireOrdinary(t *testing.T) {
	t.Helper()
	if !ordinary.Enabled() {
		t.Fatal("the private ordinary delivery is not selected: set ORRERY_PRIVATE_DELIVERY=ordinary-v1")
	}
}

const combinedResult = "verify the combined delivered result."

func currentGraph(t *testing.T, s *Store) *v1.DeliveryRecord {
	t.Helper()
	return getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
}

func TestOrdinaryDeliveryHoldsCombinedWakeUntilCollectionIsReady(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	rows := shipDelivery(t, s)
	requireDesignEvents(t, s, nil)

	proofRun(t, s, "joined", graphSecondID, "R7", rows[1].Base, runItem())
	requireDesignEvents(t, s, nil)

	if err := s.FulfillmentReady(ctx, currentGraph(t, s), steerTellAt()); err != nil {
		t.Fatal(err)
	}
	ready := requireDirectorWake(t, s, "writer", combinedResult)
	if err := s.FulfillmentReady(ctx, currentGraph(t, s), steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if again := requireDirectorWake(t, s, "writer", combinedResult); again.ID != ready.ID {
		t.Fatalf("a repeated ready pass replaced the wake: %v then %v", ready.ID, again.ID)
	}

	proofRun(t, s, "provided", graphFirstID, "R7", rows[0].Base, runItem())
	if refreshed := requireDirectorWake(t, s, "writer", combinedResult); refreshed.ID != ready.ID {
		t.Fatalf("a proof refresh replaced the undelivered wake: %v then %v", ready.ID, refreshed.ID)
	}
	if err := s.MarkCallerEvent(ctx, ready.ID, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	proofRun(t, s, "interface", graphFirstID, "R3", rows[0].Base, runItem())
	requireDesignEvents(t, s, nil)
	if tells, err := s.UndeliveredTells(ctx); err != nil || len(tells) != 0 {
		t.Fatalf("collection leaked a steerer tell: %v %v", tells, err)
	}
}

func TestOrdinaryDeliveryCollectionGapWakesAndItsResolutionWakesAgain(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	shipDelivery(t, s)
	requireDesignEvents(t, s, nil)

	held := currentGraph(t, s)
	if err := s.FulfillmentGap(ctx, held, "verifier unavailable", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	gap := requireDirectorWake(t, s, "writer", "Collection gap: verifier unavailable")
	if err := s.FulfillmentReady(ctx, held, steerTellAt()); err != nil {
		t.Fatal(err)
	}
	resolved := requireDirectorWake(t, s, "writer", combinedResult)
	if resolved.ID == gap.ID || strings.Contains(resolved.Line.Words, "Collection gap") {
		t.Fatalf("a settled collection kept the gap: %+v", resolved)
	}
}

// A question the Director has not read needs a wake it has not had. Each assessment wake starts a new event, even with
// the words the Director already holds, and names the event the Director's outbox lists. A ready pass with the same
// words adds none, and a moved combination is not woken.
func TestOrdinaryDeliveryAssessmentsWakeAfreshEachTime(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	shipDelivery(t, s)
	requireDesignEvents(t, s, nil)

	held := currentGraph(t, s)
	first, err := s.FulfillmentAssessments(ctx, held, steerTellAt())
	if err != nil {
		t.Fatal(err)
	}
	wake := requireDirectorWake(t, s, "writer", combinedResult)
	if first == "" || wake.ID != first || !strings.Contains(wake.Line.Words, "context=assessment") {
		t.Fatalf("first assessment wake %q, outbox %+v", first, wake)
	}
	// The Director read its questions in the turn that wake started.
	if err = s.MarkCallerEvent(ctx, first, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	requireDesignEvents(t, s, nil)

	second, err := s.FulfillmentAssessments(ctx, held, steerTellAt())
	if err != nil {
		t.Fatal(err)
	}
	again := requireDirectorWake(t, s, "writer", combinedResult)
	if second == "" || second == first || again.ID != second || again.Line.Words != wake.Line.Words {
		t.Fatalf("second assessment wake %q after %q, outbox %+v", second, first, again)
	}

	if err = s.FulfillmentReady(ctx, held, steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if ready := requireDirectorWake(t, s, "writer", combinedResult); ready.ID != second {
		t.Fatalf("a ready pass with the same words replaced the wake: %v then %v", second, ready.ID)
	}

	moved := proto.CloneOf(held)
	moved.Version++
	if event, err := s.FulfillmentAssessments(ctx, moved, steerTellAt()); err != nil || event != "" {
		t.Fatalf("moved combination woke %q: %v", event, err)
	}
	if kept := requireDirectorWake(t, s, "writer", combinedResult); kept.ID != second {
		t.Fatalf("a moved combination replaced the wake: %v then %v", second, kept.ID)
	}
}

func TestOrdinaryDeliveryWithoutCollectionWakesOnceAndTellsOnlyTheOwnerOfFulfillment(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	rows := shipDelivery(t, s)
	wake := requireDirectorWake(t, s, "writer", combinedResult)
	for _, run := range []struct{ id, change, item, base string }{
		{"joined", graphSecondID, "R7", rows[1].Base},
		{"provided", graphFirstID, "R7", rows[0].Base},
		{"interface", graphFirstID, "R3", rows[0].Base},
	} {
		proofRun(t, s, run.id, run.change, run.item, run.base, runItem())
		if got := requireDirectorWake(t, s, "writer", combinedResult); got.ID != wake.ID {
			t.Fatalf("proof %s replaced the combined wake: %v then %v", run.id, wake.ID, got.ID)
		}
	}
	if err := s.MarkCallerEvent(ctx, wake.ID, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}

	current := currentGraph(t, s)
	judge := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Action: "judge", Version: 1, Plan: 1, Snapshot: current.Snapshot,
		Reason: "Both observations agree",
		Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R7", Verdict: "holds", Runs: []string{"joined", "provided"}, Reason: "checked"},
			{Requirement: "R3", Verdict: "holds", Runs: []string{"interface"}, Reason: "checked"},
		},
	}
	if _, err := s.DecideDelivery(ctx, judge, "judge", "writer", steerTellAt(), nil, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	checkDeliveryDesign(t, s, deliveryFulfilled)
	requireDesignEvents(t, s, nil)
	if tells, err := s.UndeliveredTells(ctx); err != nil || len(tells) != 0 {
		t.Fatalf("the fulfilled notice prompted the Director: %v %v", tells, err)
	}
	var text, audience string
	var told int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT text, audience, told FROM epic_tells WHERE epic=$1 AND text LIKE '%fulfilled%'`,
		current.GetPlan().GetChanges()[0].GetId(),
	).Scan(&text, &audience, &told); err != nil {
		t.Fatalf("read the fulfilled notice: %v", err)
	}
	if audience != string(TellOwner) || told != 0 || !strings.Contains(text, "Both observations agree") {
		t.Fatalf("fulfilled notice = %q to %s told %d, want an untold owner notice", text, audience, told)
	}

	proofRun(t, s, "new result", graphSecondID, "R7", rows[1].Base, runItem())
	checkDeliveryDesign(t, s, PhaseVerifying)
	if revoked := requireDirectorWake(t, s, "writer", combinedResult); revoked.ID == wake.ID {
		t.Fatal("a revoked judgment reused the delivered wake")
	}
}

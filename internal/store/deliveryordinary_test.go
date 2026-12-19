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

// reopenOrdinary opens s's database again as a restarted controller would, with nothing held over in memory.
func reopenOrdinary(t *testing.T, s *Store) *Store {
	t.Helper()
	restarted, err := Open(t.Context(), fixturePath(s), noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := restarted.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return restarted
}

// turnEnded runs the Director's turn-end check for session.
func turnEnded(t *testing.T, s *Store, session string) {
	t.Helper()
	if err := s.FulfillmentTurnEnded(t.Context(), session, steerTellAt()); err != nil {
		t.Fatal(err)
	}
}

// A read returned the question and marked its wake, but the page never reached the Director, which ended its turn.
// Its turn end raises the wake once more. With no progress since, a second turn end raises nothing, and neither does
// another session's turn end or a gap the Director was given.
func TestOrdinaryDeliveryTurnEndRaisesAServedQuestionOnce(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	shipDelivery(t, s)
	held := currentGraph(t, s)

	asked, err := s.FulfillmentAssessments(ctx, held, steerTellAt())
	if err != nil {
		t.Fatal(err)
	}
	turnEnded(t, s, "writer")
	if pending := requireDirectorWake(t, s, "writer", "context=assessment"); pending.ID != asked {
		t.Fatalf("a turn end replaced an undelivered wake: %v then %v", asked, pending.ID)
	}
	if err = s.MarkCallerEvent(ctx, asked, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	turnEnded(t, s, "other")
	requireDesignEvents(t, s, nil)

	turnEnded(t, s, "writer")
	again := requireDirectorWake(t, s, "writer", "context=assessment")
	if again.ID == asked {
		t.Fatalf("the served question's wake was not raised again: %v", again.ID)
	}
	if err = s.MarkCallerEvent(ctx, again.ID, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	turnEnded(t, s, "writer")
	requireDesignEvents(t, s, nil)

	if err = s.FulfillmentGap(ctx, held, "verifier unavailable", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	gap := requireDirectorWake(t, s, "writer", "Collection gap")
	if err = s.MarkCallerEvent(ctx, gap.ID, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	turnEnded(t, s, "writer")
	requireDesignEvents(t, s, nil)
}

// The Director answered its question, so evidence moved the snapshot, and ended its turn before collection settled.
// The controller restarts, and the repeated pass reports settlement with the words the Director already consumed,
// which wakes no one. The Director's turn end raises one wake. Neither a turn end nor a repeated pass adds another for
// the same progress, before or after it is delivered. New evidence raises it once more.
func TestOrdinaryDeliveryTurnEndRaisesAnUnjudgedSettlementAcrossARestart(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	rows := shipDelivery(t, s)

	asked, err := s.FulfillmentAssessments(ctx, currentGraph(t, s), steerTellAt())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkCallerEvent(ctx, asked, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	proofRun(t, s, "joined", graphSecondID, "R7", rows[1].Base, runItem())
	requireDesignEvents(t, s, nil)

	s = reopenOrdinary(t, s)
	settled := func() {
		t.Helper()
		if readyErr := s.FulfillmentReady(ctx, currentGraph(t, s), steerTellAt()); readyErr != nil {
			t.Fatal(readyErr)
		}
	}
	settled()
	requireDesignEvents(t, s, nil)

	turnEnded(t, s, "writer")
	wake := requireDirectorWake(t, s, "writer", "context=assessment")
	if wake.ID == asked {
		t.Fatalf("the unjudged settlement was not raised again: %v", wake.ID)
	}
	turnEnded(t, s, "writer")
	settled()
	if pending := requireDirectorWake(t, s, "writer", "context=assessment"); pending.ID != wake.ID {
		t.Fatalf("the same progress raised a second wake: %v then %v", wake.ID, pending.ID)
	}
	if err = s.MarkCallerEvent(ctx, wake.ID, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	turnEnded(t, s, "writer")
	settled()
	requireDesignEvents(t, s, nil)

	proofRun(t, s, "provided", graphFirstID, "R7", rows[0].Base, runItem())
	turnEnded(t, s, "writer")
	if moved := requireDirectorWake(t, s, "writer", "context=assessment"); moved.ID == wake.ID {
		t.Fatalf("new evidence did not raise the wake again: %v", moved.ID)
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

// The next question may arrive between assessment reads of one live turn.
// Issuing another prompt to that busy Director would queue a duplicate judgment.
func TestOrdinaryDeliveryWaitsBetweenAssessmentReads(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	shipDelivery(t, s)
	held := currentGraph(t, s)
	state := func(value string) {
		t.Helper()
		if err := s.ApplyEngine(
			ctx,
			[]EngineOp{EngineSet{ID: "writer", Changes: EngineChanges{State: &value}}},
			steerTellAt(),
		); err != nil {
			t.Fatal(err)
		}
	}
	ask := func() string {
		t.Helper()
		id, err := s.FulfillmentAssessments(ctx, held, steerTellAt())
		if err != nil || id == "" {
			t.Fatalf("missing question %q: %v", id, err)
		}
		return id
	}
	read := func(id string) {
		t.Helper()
		if err := s.MarkCallerEvent(ctx, id, "writer", steerTellAt()); err != nil {
			t.Fatal(err)
		}
	}
	first := ask()
	if got := requireDirectorWake(t, s, "writer", combinedResult); got.ID != first {
		t.Fatal("lost initial wake")
	}
	state("working")
	read(first)
	second := ask()
	requireDesignEvents(t, s, nil)
	read(second)
	state("done")
	requireDesignEvents(t, s, nil)
	state("working")
	third := ask()
	requireDesignEvents(t, s, nil)
	state("done")
	if got := requireDirectorWake(t, s, "writer", combinedResult); got.ID != third {
		t.Fatal("lost unread assessment")
	}
}

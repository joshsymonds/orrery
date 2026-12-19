package store

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The writer gave other Designs to another Director after seeing their
// wakes. Both recipients have marks. Neither dispatch nor the writer's
// turn end should revisit those deliveries one at a time.
func TestDeliveryAttentionWithOtherDirectors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	shipDelivery(t, s)
	current := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
	id, err := s.FulfillmentAssessments(ctx, current, steerTellAt())
	if err != nil || id == "" {
		t.Fatalf("assessment wake %q: %v", id, err)
	}
	want := requireDirectorWake(t, s, "writer", "context=assessment")
	if want.ID != id {
		t.Fatalf("dispatched %q, want %q", want.ID, id)
	}

	dispatch := func() int {
		t.Helper()
		recorder := &planRecorder{db: s.read.DB}
		events, readErr := designEventsIn(ctx, sqlcgen.New(recorder))
		if readErr != nil || !reflect.DeepEqual(events, []DesignEvent{want}) {
			t.Fatalf("dispatch = %+v, %v, want the writer's assessment", events, readErr)
		}
		return len(recorder.texts)
	}
	before := dispatch()
	const others = 128
	addMarkedDeliveries(t, s, others)
	after := dispatch()
	t.Logf("DesignEvents statements before/after %d unrelated deliveries: %d/%d", others, before, after)
	if after > before {
		t.Errorf("dispatch added %d reads for already served work", after-before)
	}
	q := sqlcgen.New(s.read)
	attention, err := q.ListDeliveryAttention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("attention rows for one owed wake: %d", len(attention))
	if len(attention) != 1 || attention[0].Contract != graphContractID {
		t.Error("attention should return only the unmarked wake")
	}

	if err = s.MarkCallerEvent(ctx, id, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	wakes, err := q.ListConsumedDeliveryWakes(ctx, "writer")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("turn-end write candidates for one current wake: %d", len(wakes))
	if len(wakes) != 1 || wakes[0].Contract != graphContractID {
		t.Fatalf("want only the writer's current delivery, got %d candidates", len(wakes))
	}

	// Selection does not confer authority. Change Director between the
	// read and the write and check that the same wake reaches the successor.
	if err = s.ContinueDesign(ctx, graphDesignID, "successor", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if err = s.rearmFulfillmentWake(ctx, "writer", wakes[0], steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if got := requireDirectorWake(t, s, "successor", "context=assessment"); got.ID != id {
		t.Fatalf("former Director rearmed %q as %q", id, got.ID)
	}
}

// Populate only the unrelated outbox history. The delivery under test goes
// through the real Plan, shipment, assessment and recipient marks.
func addMarkedDeliveries(t *testing.T, s *Store, count int) {
	t.Helper()
	addDesignSession(t, s, "successor")
	_, err := s.fixtureExec(t.Context(), `
WITH other AS (
    SELECT 'other-' || n AS design, 'example/other-' || n AS contract
    FROM generate_series(1, $1::integer) n
), originals AS (
    INSERT INTO designs (id, title, conversation, created)
    SELECT design, design, 'writer', 1 FROM other
), continued AS (
    INSERT INTO design_conversations (design, seq, session, previous, at)
    SELECT design, 1, 'successor', 'writer', 3 FROM other
), agreements AS (
    INSERT INTO delivery_agreements (design, contract) SELECT design, contract FROM other
), attention AS (
    INSERT INTO delivery_attention (contract, generation, state, snapshot, words, at)
    SELECT contract, 1, 'verifying', '', 'Verify ' || contract, 2 FROM other
), answers AS (
    INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
    SELECT design, 1, 2, 'owner', '', 'answered', '[]', 'Keep it' FROM other
)
INSERT INTO caller_events (event, session, at)
SELECT 'delivery:' || contract || ':1', 'writer', 2 FROM other
UNION ALL SELECT 'delivery:' || contract || ':1', 'successor', 4 FROM other
UNION ALL SELECT 'design:' || design || ':1', 'successor', 4 FROM other`, count)
	if err != nil {
		t.Fatal(err)
	}
}

// Existing marks include the held Change and the digest of the exact notice.
func TestDeliveryAttentionHoldMarksFollowDirector(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	beginGraph(t, s)
	held, err := s.HeldEpics(ctx)
	if err != nil || len(held) != 1 || held[0].ID != graphSecondID {
		t.Fatalf("holds = %+v, %v", held, err)
	}
	const words = "Dependency stopped — inspect the interface"
	if err = s.TellDeliveryHold(ctx, held[0], words, steerTellAt()); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("delivery:%s:1:%s:%x", graphContractID, graphSecondID, sha256.Sum256([]byte(words)))
	check := func(recipient string) {
		t.Helper()
		got, readErr := s.DesignEvents(ctx)
		if readErr != nil || len(got) != 1 || got[0].ID != id || got[0].Recipient.ID != recipient ||
			got[0].Line.Words != words || !reflect.DeepEqual(got[0].Line.IDs, []string{graphContractID, graphSecondID}) {
			t.Fatalf("hold for %s = %+v, %v, want %s", recipient, got, readErr, id)
		}
	}
	check("writer")
	if err = s.MarkCallerEvent(ctx, id, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	requireDesignEvents(t, s, nil)
	addDesignSession(t, s, "successor")
	if err = s.ContinueDesign(ctx, graphDesignID, "successor", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	check("successor")
	if err = s.PauseEpic(ctx, graphSecondID, Maker{By: MakerOwner}, steerTellAt()); err != nil {
		t.Fatal(err)
	}
	requireDesignEvents(t, s, nil)
}

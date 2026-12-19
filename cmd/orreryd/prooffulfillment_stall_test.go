package main

import (
	"context"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFulfillmentSurfacesUnansweredAssessmentOnce(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	judge := f.useDirector(t, &proofStepScript{results: map[string]string{}})
	contract, actor := f.director(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.collector.dispatch(ctx, contract, nil)
	<-judge.bell.raised
	page, err := judge.desk.Outstanding(ctx, actor, contract, f.combination(contract))
	if err != nil || len(page.Assessments) != 1 {
		t.Fatalf("assessment: %+v, %v", page, err)
	}
	request := page.Assessments[0].Request
	requireTells := func(want int) {
		t.Helper()
		var found []store.EpicTell
		for _, id := range []string{f.owner.ID, f.peer} {
			h, historyErr := f.st.EpicHistory(ctx, id)
			if historyErr != nil {
				t.Fatal(historyErr)
			}
			for _, tell := range h.Tells {
				if strings.Contains(tell.Text, request.GetId()) && strings.Contains(tell.Text, contract) {
					found = append(found, tell)
				}
			}
		}
		if len(found) != want || want > 0 && (found[0].Audience != store.TellOwner || found[0].Told ||
			!strings.Contains(found[0].Text, "unanswered")) {
			t.Errorf("want %d factual owner notices for %s, got %+v", want, request.GetId(), found)
		}
	}
	f.endDirectorTurn(t, actor)
	requireTells(0)
	rearmed := f.assessmentEvent(t, contract, actor)
	if err = f.st.MarkCallerEvent(ctx, rearmed, actor, routingNow()); err != nil {
		t.Fatal(err)
	}
	f.endDirectorTurn(t, actor)
	f.endDirectorTurn(t, actor)
	requireTells(1)
	if events, listErr := f.st.DesignEvents(ctx); listErr != nil || len(events) != 0 {
		t.Fatalf("repeated the stalled wake: %+v, %v", events, listErr)
	}
	if tells, listErr := f.st.UndeliveredTells(ctx); listErr != nil || len(tells) != 0 {
		t.Fatalf("prompted the Director through a tell: %+v, %v", tells, listErr)
	}
	run := f.direct(ctx, judge)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if got := <-run; got.err != nil || len(got.answered) != 2 || got.answered[0] != request.GetId() {
		t.Fatalf("pending work was lost: %+v", got)
	}
	requireTells(1)
}

// The Director can answer before a later physical check finishes. No progress at the
// turn end must not report an answer that already landed as missing.
func TestFulfillmentNeverReportsAnAnsweredRequest(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	ctx := t.Context()
	contract, actor := f.director(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		t.Fatal(err)
	}
	desk := f.stages.assessments
	defer desk.collecting(d).end(d.GetSnapshot(), collectionOutcome{})
	defer desk.post(ctx, actor, contract, deskQuestion("answered"), acceptAnswer)()
	if err = desk.summon(ctx, actor, contract); err != nil {
		t.Fatal(err)
	}
	if _, err = desk.Outstanding(ctx, actor, contract, f.combination(contract)); err != nil {
		t.Fatal(err)
	}
	f.endDirectorTurn(t, actor)
	event := f.assessmentEvent(t, contract, actor)
	if err = f.st.MarkCallerEvent(ctx, event, actor, routingNow()); err != nil {
		t.Fatal(err)
	}
	if err = desk.Answer(ctx, actor, contract, "answered", nil); err != nil {
		t.Fatal(err)
	}
	f.endDirectorTurn(t, actor)
	if work, readErr := f.st.OpenWork(ctx, actor); readErr != nil || len(work) != 0 {
		t.Errorf("answered assessment is still pending: %+v, %v", work, readErr)
	}
	h, err := f.st.EpicHistory(ctx, d.GetPlan().GetChanges()[0].GetId())
	if err != nil {
		t.Fatal(err)
	}
	for _, tell := range h.Tells {
		if strings.Contains(tell.Text, "unanswered") {
			t.Fatalf("reported a missing answer after accepting it: %+v", tell)
		}
	}
}

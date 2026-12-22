package store

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func shipDelivery(t *testing.T, s *Store) []ChangeRow {
	t.Helper()
	ctx := t.Context()
	proposal := proofGraphProposal(t)
	plan := decideGraph(t, s, proposal).GetPlan()
	rows := executionRows(t, plan.Changes...)
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Action:   "begin",
		Version:  1,
		Plan:     1,
		Reason:   "Deliver both.",
	}
	if _, err := s.DecideDelivery(ctx, begin, "owner", "", steerTellAt(), rows, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	finish := func(id string) {
		t.Helper()
		if err := s.EndEpic(ctx, id, phaseDone, "delivered", nil, steerTellAt()); err != nil {
			t.Fatal(err)
		}
	}
	finish(graphSecondID)
	checkDeliveryDesign(t, s, "active")
	requireDesignEvents(t, s, nil)
	if tells, err := s.UndeliveredTells(ctx); err != nil || len(tells) != 0 {
		t.Fatalf("premature composition wake: %v %v", tells, err)
	}
	finish(graphFirstID)
	finish(graphFirstID)
	checkDeliveryDesign(t, s, "verifying")
	return rows
}

func requireDirectorWake(t *testing.T, s *Store, recipient, part string) DesignEvent {
	t.Helper()
	events, err := s.DesignEvents(t.Context())
	if err != nil || len(events) != 1 {
		t.Fatalf("want exactly one composition wake, got %v, %v", events, err)
	}
	wake := events[0]
	if wake.Recipient.ID != recipient || wake.Line.Design != graphDesignID || wake.Line.Maker != LogMakerOrreryd ||
		len(wake.Line.IDs) != 1 || wake.Line.IDs[0] != graphContractID || !strings.Contains(wake.Line.Words, part) ||
		!strings.Contains(wake.Line.Words, graphContractID) || strings.Contains(wake.Line.Words, graphAgreement) {
		t.Fatalf("unexpected wake: %+v", wake)
	}
	return wake
}

func TestDeliveryWakeOnComposedResult(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	ctx := t.Context()
	shipDelivery(t, s)
	wake := requireDirectorWake(t, s, "writer", "plan_decide")
	if !strings.Contains(wake.Line.Words, "each required destination") ||
		!strings.Contains(
			wake.Line.Words,
			"queued update",
		) || !strings.Contains(wake.Line.Words, "change_get part releases") || !strings.Contains(wake.Line.Words, "If a claim requires") {
		t.Fatalf("no direction to distinguish queued updates from observed behavior: %s", wake.Line.Words)
	}
	if err := s.MarkCallerEvent(ctx, wake.ID, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	requireDesignEvents(t, s, nil)
	addDesignSession(t, s, "successor")
	if err := s.ContinueDesign(ctx, graphDesignID, "successor", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	next := requireDirectorWake(t, s, "successor", "plan_decide")
	if next.ID != wake.ID {
		t.Fatalf("continuation created a duplicate: %v", next)
	}
	if tells, err := s.UndeliveredTells(ctx); err != nil || len(tells) != 0 {
		t.Fatalf("composition leaked to a Change steerer: %v %v", tells, err)
	}
}

func TestDeliveryWakeRoutesJudgmentAndPendingDecisions(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	ctx := t.Context()
	rows := shipDelivery(t, s)
	initial := requireDirectorWake(t, s, "writer", "plan_decide")
	current := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
	judge := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Action:   "judge",
		Version:  1,
		Plan:     1,
		Snapshot: current.Snapshot,
		Reason:   "Missing proof",
		Verdicts: []*v1.DeliveryVerdict{
			{
				Requirement: "R7",
				Verdict:     "undetermined",
				Reason:      "missing",
			},
			{Requirement: "R3", Verdict: "undetermined", Reason: "missing"},
		},
	}
	if _, err := s.DecideDelivery(ctx, judge, "judge", "writer", steerTellAt(), nil, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	repair := requireDirectorWake(t, s, "writer", "corrective Change")
	if !strings.Contains(repair.Line.Words, "released commit") || !strings.Contains(repair.Line.Words, "successor") {
		t.Fatalf("missing recovery path for a superseded release: %s", repair.Line.Words)
	}
	if repair.ID == initial.ID {
		t.Fatal("correction shared the verification event")
	}
	checkDeliveryDesign(t, s, "needs_work")
	proofRun(t, s, "joined", graphSecondID, "R7", rows[1].Base, runItem())
	renewed := requireDirectorWake(t, s, "writer", "plan_decide")
	if renewed.ID == initial.ID {
		t.Fatal("renewed evidence reused a delivered wake")
	}
	proofRun(t, s, "irrelevant", graphSecondID, "R7", "other-revision", runItem())
	if got := requireDirectorWake(t, s, "writer", "plan_decide"); got.ID != renewed.ID {
		t.Fatal("irrelevant evidence repeated the wake")
	}
	proofRun(t, s, "provided", graphFirstID, "R7", rows[0].Base, runItem())
	proofRun(t, s, "interface", graphFirstID, "R3", rows[0].Base, runItem())
	judge.Snapshot = getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID}).Snapshot
	judge.Reason = "Both observations agree"
	for i, run := range []string{"joined", "interface"} {
		v := judge.Verdicts[i]
		v.Verdict = "holds"
		v.Runs = []string{run}
		if i == 0 {
			v.Runs = append(v.Runs, "provided")
		}
		v.Reason = "checked"
	}
	if _, err := s.DecideDelivery(ctx, judge, "judge", "writer", steerTellAt(), nil, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	requireDesignEvents(t, s, nil)
	checkDeliveryDesign(t, s, "fulfilled")
	requireFulfilledNotice(t, s, current.GetPlan().GetChanges()[0].GetId(), judge.Reason)
	proofRun(t, s, "new result", graphSecondID, "R7", rows[1].Base, runItem())
	requireDirectorWake(t, s, "writer", "plan_decide")
	checkDeliveryDesign(t, s, "verifying")
}

func requireFulfilledNotice(t *testing.T, s *Store, change, reason string) {
	t.Helper()
	if tells, err := s.UndeliveredTells(t.Context()); err != nil || len(tells) != 0 {
		t.Fatalf("the fulfilled notice prompted the Director: %v %v", tells, err)
	}
	tells, err := s.fixtureQueries().ListEpicTells(t.Context(), change)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, tell := range tells {
		if !strings.Contains(tell.Text, "fulfilled") {
			continue
		}
		count++
		if tell.Audience != string(TellOwner) || tell.Told != 0 || tell.SteererDelivered != 1 ||
			!strings.Contains(tell.Text, reason) {
			t.Fatalf("want a pending owner notice with the judgment, got %+v", tell)
		}
	}
	if count != 1 {
		t.Fatalf("want exactly one fulfillment notice, got %v", tells)
	}
}

func requireDeliveryNotice(t *testing.T, s *Store, part string) {
	t.Helper()
	tells, err := s.UndeliveredTells(t.Context())
	if err != nil || len(tells) != 1 || tells[0].Audience != TellOwner || !strings.Contains(tells[0].Text, part) {
		t.Fatalf("want owner notice %q, got %v %v", part, tells, err)
	}
}

func TestDeliveryQuestionRoutesToOwnerThenDirector(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	beginGraph(t, s)
	ask := compactGraphRevision()
	ask.Action = "ask"
	ask.Reason = "must choose"
	pending := decideGraph(t, s, ask)
	requireDeliveryNotice(t, s, "must choose")
	requireDesignEvents(t, s, nil)
	answer := &v1.DeliveryDecideRequest{
		Contract:   graphContractID,
		Plan:       1,
		Version:    1,
		PendingSeq: pending.PendingSeq,
		Action:     "reject",
		Reason:     "Use the original.",
	}
	if _, err := s.DecideDelivery(
		t.Context(),
		answer,
		"owner",
		"",
		steerTellAt(),
		nil,
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	requireDirectorWake(t, s, "writer", "rejected")
}

func TestDeliveryClosedShortOfShipment(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	beginGraph(t, s)
	for _, id := range []string{graphFirstID, graphSecondID} {
		if _, err := s.CloseEpic(
			t.Context(),
			id,
			kindAbandoned,
			"",
			CloserOwner,
			Maker{By: MakerOwner},
			steerTellAt(),
		); err != nil {
			t.Fatal(err)
		}
	}
	checkDeliveryDesign(t, s, deliveryNeedsWork)
	got := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID})
	if got.State != deliveryNeedsWork || got.Snapshot != "" || got.Judgment != "" {
		t.Fatalf("unshipped agreement: %v", got)
	}
	requireDirectorWake(t, s, "writer", "closed without shipping")
}

func checkDeliveryDesign(t *testing.T, s *Store, state string) {
	t.Helper()
	one, err := s.Design(t.Context(), graphDesignID)
	if err != nil || one.State != state || DesignState(one) != state {
		t.Fatalf("design = %s, %v; want %s", one.State, err, state)
	}
	list, err := s.Designs(t.Context())
	if err != nil || len(list) != 1 || list[0].State != state {
		t.Fatalf("design list = %v, %v; want %s", list, err, state)
	}
}

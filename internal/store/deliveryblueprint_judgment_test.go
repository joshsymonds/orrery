package store

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func deliveredBlueprint(t *testing.T, body string) (*Store, *v1.DeliveryDecideRequest) {
	t.Helper()
	s := graphStoreWithAgreement(t, body)
	rows := shipDelivery(t, s)
	proofRun(t, s, "interface", graphFirstID, "R3", rows[0].Base, runItem())
	proofRun(t, s, "provided", graphFirstID, "R7", rows[0].Base, runItem())
	proofRun(t, s, "interaction", graphSecondID, "R7", rows[1].Base, runItem())
	record := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID})
	if record.State != PhaseVerifying || record.Snapshot == "" {
		t.Fatal("missing delivered snapshot")
	}
	return s, &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "judge",
		Snapshot: record.Snapshot,
		Reason:   "Verified the joined result",
		Verdicts: []*v1.DeliveryVerdict{
			{
				Requirement: "R7",
				Verdict:     "holds",
				Reason:      "Both outputs agree",
				Runs:        []string{"interaction", "provided"},
			},
			{Requirement: "R3", Verdict: "holds", Reason: "A compatible interface", Runs: []string{"interface"}},
		},
	}
}

func TestDeliveryBlueprintOwnerJudgment(t *testing.T) {
	t.Parallel()
	s, judge := deliveredBlueprint(t, blueprintAgreement())
	ctx := t.Context()
	decide := func(req *v1.DeliveryDecideRequest, actor, session string) (*v1.DeliveryRecord, error) {
		return s.DecideDelivery(ctx, req, actor, session, runEndedAt(), nil, emptyDeliveryStage)
	}
	blocked := func() {
		t.Helper()
		if _, err := decide(judge, "judge", "writer"); err == nil || !strings.Contains(err.Error(), "owner") {
			t.Fatalf("green evidence without owner observation: %v", err)
		}
	}
	blocked()
	ask := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "ask",
		Reason:   "Continue as agreed?",
	}
	answer := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: 1, Action: "accept", Reason: "Yes"}
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	if _, err := decide(answer, MakerOwner, ""); err != nil {
		t.Fatal(err)
	}
	blocked()
	ask.Snapshot = "wrong"
	if _, err := decide(ask, "director", "writer"); !errors.Is(err, ErrContractVersion) {
		t.Fatalf("stale review request: %v", err)
	}
	ask.Snapshot = judge.Snapshot
	ask.Body = blueprintAgreement()
	if _, err := decide(ask, "director", "writer"); err == nil {
		t.Fatal("combined an observation with a change in scope")
	}
	ask.Body = ""
	pending := decideGraph(t, s, ask)
	last := pending.Decisions[len(pending.Decisions)-1]
	if last.Snapshot != judge.Snapshot || !strings.Contains(last.Reason, "joined") ||
		!strings.Contains(last.Reason, "Matching counts") ||
		strings.Contains(last.Reason, "animation") {
		t.Fatalf("owner did not see the precise agreed observation: %v", last)
	}
	answer.PendingSeq = pending.PendingSeq
	if _, err := decide(answer, "director", "writer"); err == nil {
		t.Fatal("Director supplied the observation")
	}
	if _, err := decide(answer, MakerOwner, "writer"); err == nil {
		t.Fatal("session impersonated the owner")
	}
	proofRun(t, s, "new", graphFirstID, "R3", pending.Plan.Changes[0].Base, runItem())
	if _, err := decide(answer, MakerOwner, ""); !errors.Is(err, ErrContractVersion) {
		t.Fatalf("accepted a stale observation: %v", err)
	}
	answer.Action = "reject"
	fresh, err := decide(answer, MakerOwner, "")
	if err != nil || fresh.Snapshot == ask.Snapshot || fresh.State != PhaseVerifying {
		t.Fatalf("could not dismiss stale review: %v, %v", fresh, err)
	}
	ask.Snapshot, judge.Snapshot = fresh.Snapshot, fresh.Snapshot
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	if _, err = decide(answer, MakerOwner, ""); err != nil {
		t.Fatal(err)
	}
	blocked()
	answer.Action, answer.Reason = "accept", "I opened both and saw matching counts"
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	accepted, err := decide(answer, MakerOwner, "")
	if err != nil || accepted.State != PhaseVerifying || accepted.OwnerVersion != 1 || accepted.Plan.Revision != 1 {
		t.Fatalf("observation replaced Director judgment or revised agreement: %v, %v", accepted, err)
	}
	proofRun(t, s, "later", graphFirstID, "R3", pending.Plan.Changes[0].Base, runItem())
	judge.Snapshot = getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID}).Snapshot
	blocked()
	ask.Snapshot = judge.Snapshot
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	if _, err = decide(answer, MakerOwner, ""); err != nil {
		t.Fatal(err)
	}
	got, err := decide(judge, "judge", "writer")
	if err != nil || got.State != "fulfilled" || len(got.Requirements) != 2 {
		t.Fatalf("judged the agreed requirements with animation still open: %v, %v", got, err)
	}
	owner := got.Decisions[len(got.Decisions)-2]
	if owner.Actor != MakerOwner || owner.Snapshot != judge.Snapshot || owner.Reason != answer.Reason {
		t.Fatalf("lost authenticated observation: %v", owner)
	}
	frozen := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID, Snapshot: judge.Snapshot})
	if !proto.Equal(frozen, got) {
		t.Fatal("historical read stopped before the Director judgment")
	}
}

func TestDeliveryBlueprintOpenArea(t *testing.T) {
	t.Parallel()
	s, judge := deliveredBlueprint(
		t,
		strings.Replace(blueprintAgreement(), `"ownerJudgment":true`, `"ownerJudgment":false`, 1),
	)
	got, err := s.DecideDelivery(t.Context(), judge, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
	if err != nil || got.State != "fulfilled" || len(got.Requirements) != 2 ||
		!strings.Contains(got.Body, "Timing undecided") {
		t.Fatalf("open area blocked or received credit: %v, %v", got, err)
	}
	requireFulfilledNotice(t, s, graphFirstID, "animation")
}

func TestDeliveryBlueprintUnconfirmed(t *testing.T) {
	t.Parallel()
	s, judge := deliveredBlueprint(t, blueprintAgreement())
	judge.Verdicts[0] = &v1.DeliveryVerdict{
		Requirement: "R7",
		Verdict:     "undetermined",
		Reason:      "Awaiting owner judgment",
	}
	got, err := s.DecideDelivery(t.Context(), judge, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
	if err != nil || got.State != "needs_work" || got.Requirements[1].GetVerdict().GetVerdict() != "holds" {
		t.Fatalf("lost the independent interface result: %v, %v", got, err)
	}
}

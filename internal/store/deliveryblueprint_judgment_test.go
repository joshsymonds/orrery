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
		!strings.Contains(last.Reason, "Fulfillment waits on this") ||
		strings.Contains(last.Reason, "animation") {
		t.Errorf("owner did not see the precise agreed observation: %v", last)
	}
	answer.PendingSeq = pending.PendingSeq
	if _, err := decide(answer, "director", "writer"); err == nil {
		t.Fatal("Director supplied the observation")
	}
	if _, err := decide(answer, MakerOwner, "writer"); err == nil {
		t.Fatal("session impersonated the owner")
	}
	answer.Action = "reject"
	if _, err := decide(answer, MakerOwner, ""); err != nil {
		t.Fatal(err)
	}
	blocked()
	answer.Action, answer.Reason = "accept", "I opened both and saw matching counts"
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	proofRun(t, s, "new", graphFirstID, "R3", pending.Plan.Changes[0].Base, runItem())
	accepted, err := decide(answer, MakerOwner, "")
	if err != nil || accepted.State != PhaseVerifying || accepted.OwnerVersion != 1 || accepted.Plan.Revision != 1 {
		t.Fatalf("observation replaced Director judgment or revised agreement: %v, %v", accepted, err)
	}
	if accepted.Snapshot == ask.Snapshot {
		t.Fatal("new evidence did not change the pending snapshot")
	}
	judge.Snapshot = accepted.Snapshot
	proofRun(t, s, "later", graphFirstID, "R3", pending.Plan.Changes[0].Base, runItem())
	if _, err = decide(judge, "judge", "writer"); !errors.Is(err, ErrContractVersion) {
		t.Fatalf("accepted judgment without reading the latest evidence: %v", err)
	}
	judge.Snapshot = currentGraph(t, s).Snapshot
	got, err := decide(judge, "judge", "writer")
	if err != nil || got.State != "fulfilled" || len(got.Requirements) != 2 {
		t.Fatalf("judged the agreed requirements with animation still open: %v, %v", got, err)
	}
	owner := got.Decisions[len(got.Decisions)-2]
	if owner.Actor != MakerOwner || owner.Snapshot != ask.Snapshot || owner.Reason != answer.Reason {
		t.Fatalf("lost authenticated observation: %v", owner)
	}
	// Contrary evidence reopens fulfillment even when the owner saw the expected result.
	run := newRun("discrepancy", runCreatedAt())
	run.Epic, run.Item, run.Revision, run.Phase = graphSecondID, "R7", pending.Plan.Changes[1].Base, "green"
	if err = s.AddEvidenceRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordEvidenceCapture(ctx, run.ID, runCapture()); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordEvidenceVerdict(ctx, run.ID, laterVerdict()); err != nil {
		t.Fatal(err)
	}
	reopened := currentGraph(t, s)
	if reopened.State != PhaseVerifying || reopened.Snapshot == got.Snapshot || !OwnerObservedDelivery(reopened) {
		t.Fatalf("new evidence did not reopen judgment independently of the observation: %v", reopened)
	}
	failure := proto.CloneOf(judge)
	failure.Snapshot, failure.Reason = reopened.Snapshot, "The second capture disagrees"
	failure.Verdicts[0] = &v1.DeliveryVerdict{
		Requirement: "R7", Verdict: "fails", Runs: []string{run.ID}, Reason: failure.Reason,
	}
	if failed, e := decide(failure, "judge", "writer"); e != nil || failed.State != deliveryNeedsWork {
		t.Fatalf("owner observation overrode contrary evidence: %v, %v", failed, e)
	}
	frozen := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID, Snapshot: judge.Snapshot})
	if !proto.Equal(frozen, got) {
		t.Fatal("historical read stopped before the Director judgment")
	}
}

func TestDeliveryBlueprintObservationRevision(t *testing.T) {
	t.Parallel()
	s, judge := deliveredBlueprint(t, blueprintAgreement())
	ask := proto.CloneOf(judge)
	ask.Action, ask.Verdicts = "ask", nil
	answer := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "accept", Reason: "I saw matching counts",
	}
	respond := func() error {
		_, err := s.DecideDelivery(t.Context(), answer, MakerOwner, "", runEndedAt(), nil, emptyDeliveryStage)
		return err
	}
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	if err := respond(); err != nil {
		t.Fatal(err)
	}
	answer.PendingSeq = decideGraph(t, s, ask).PendingSeq
	proofExec(t, s, "UPDATE epics SET stored_base=$1 WHERE id=$2", "replacement", graphSecondID)
	if OwnerObservedDelivery(currentGraph(t, s)) {
		t.Fatal("accepted observation followed the changed release")
	}
	if err := respond(); !errors.Is(err, ErrContractVersion) {
		t.Fatalf("accepted pending observation for superseded release: %v", err)
	}
	answer.Action = "reject"
	if err := respond(); err != nil {
		t.Fatal(err)
	}
	proofRun(t, s, "replacement-run", graphSecondID, "R7", "replacement", runItem())
	judge.Snapshot = currentGraph(t, s).Snapshot
	judge.Verdicts[0].Runs = []string{"replacement-run", "provided"}
	_, err := s.DecideDelivery(t.Context(), judge, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
	if err == nil || !strings.Contains(err.Error(), "owner judgment") {
		t.Fatalf("earlier observation applied to a changed release: %v", err)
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

func TestDeliveryBlueprintCollectedObservation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStoreWithAgreement(t, blueprintAgreement())
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	rows := shipDelivery(t, s)
	original := currentGraph(t, s)
	ask := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "ask",
		Reason:   "Compare panels",
		Snapshot: original.Snapshot,
	}
	answer := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "accept", Reason: "I saw the same count",
		PendingSeq: decideGraph(t, s, ask).PendingSeq,
	}
	requireDesignEvents(t, s, nil)
	if tells, err := s.UndeliveredTells(ctx); err != nil || len(tells) != 0 {
		t.Errorf("owner observation prompted the Director before the answer: %v, %v", tells, err)
	}
	notices, err := s.fixtureQueries().ListEpicTells(ctx, graphFirstID)
	if err != nil || len(notices) == 0 {
		t.Fatalf("missing owner notice: %v, %v", notices, err)
	}
	notice := notices[len(notices)-1]
	if notice.Told != 0 || notice.Audience != string(TellOwner) ||
		!strings.Contains(notice.Text, "Fulfillment waits on this") {
		t.Fatalf("missing pending owner observation: %v", notice)
	}
	proofRun(t, s, "unrelated", graphFirstID, "R3", rows[0].Base, runItem())
	if _, err := s.DecideDelivery(ctx, answer, MakerOwner, "", runEndedAt(), nil, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	// A collector started before the question may finish after the answer.
	if _, err := s.FulfillmentReady(ctx, original, "", runEndedAt()); err != nil {
		t.Fatal(err)
	}
	wake := requireDirectorWake(t, s, "writer", answer.Reason)
	if !strings.Contains(wake.Line.Words, "context=assessment") {
		t.Fatalf("answer displaced the assessment instructions: %s", wake.Line.Words)
	}
}

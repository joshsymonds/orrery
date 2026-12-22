package store

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The first Change ships once and stays put while the second is corrected.
// Its evidence survives only when the correction left its inputs alone.
func TestDeliveryProofCorrectedPeer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		readsPeer, delivered bool
		before, reason       string
	}{
		{name: "own_inputs", before: localObservation},
		{name: "peer_input", readsPeer: true, before: jointObservation, reason: "different delivered combination"},
		{name: "delivered_peer_input", readsPeer: true, delivered: true, before: jointObservation,
			reason: "different delivered combination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, b := traceStore(t)
			s := a.store
			proofExec(t, s, "INSERT INTO epic_task_requirements VALUES ($1,1,2,'R3')", graphFirstID)
			peer := ""
			if tc.readsPeer {
				peer = b.scope.Candidate
			}
			if !tc.delivered {
				combinationMeasurement(t, a, 0, peer, 0, "")
			}
			previous := combinationMeasurement(t, b, 0, "", 0, "")
			for _, id := range []string{graphFirstID, graphSecondID} {
				if err := s.EndEpic(t.Context(), id, phaseDone, "shipped", nil, runEndedAt()); err != nil {
					t.Fatal(err)
				}
			}
			read := func() *v1.DeliveryRecord {
				return getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
			}
			if tc.delivered {
				a.scope.DeliverySnapshot = read().Snapshot
				combinationMeasurement(t, a, 0, peer, 0, "")
			}
			if p := producerProof(t, read(), "R3"); !p.Applicable || p.Phase != tc.before || p.Verdict != "holds" {
				t.Fatalf("before the correction: %v", p)
			}

			proofExec(t, s, "UPDATE epics SET stored_base='corrected' WHERE id=$1", graphSecondID)
			proofExec(t, s, "UPDATE epic_tasks SET revision='corrected' WHERE epic=$1", graphSecondID)
			b.prefix, b.scope.Candidate = "fixed", "corrected"
			b.primary.Scope = b.scope
			b.scope.DeliverySnapshot = read().Snapshot
			combinationMeasurement(t, b, previous, a.scope.Candidate, 0, "")

			current := read()
			runs := len(rowsOf(t, s.db.DB, "evidence_runs"))
			for _, id := range []string{"R1", "R3"} {
				p := producerProof(t, current, id)
				if p.Applicable != (tc.reason == "") || p.InapplicableReason != tc.reason {
					t.Errorf("%s after the correction: applicable=%t phase=%s reason=%q, want reason %q",
						id, p.Applicable, p.Phase, p.InapplicableReason, tc.reason)
				}
			}
			judge := func(verdict string) (*v1.DeliveryRecord, error) {
				return s.DecideDelivery(t.Context(), &v1.DeliveryDecideRequest{
					Contract: graphContractID, Version: 1, Plan: 1, Action: "judge",
					Snapshot: current.Snapshot, Reason: "Judge the corrected combination",
					Verdicts: []*v1.DeliveryVerdict{
						{Requirement: "R3", Verdict: verdict, Reason: "Interface", Runs: []string{"aobs"}},
						{Requirement: "R1", Verdict: "holds", Reason: "Joined", Runs: []string{"fixedobs", "aobs"}},
					},
				}, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
			}
			if tc.reason != "" {
				for _, verdict := range []string{"holds", "fails"} {
					if got, err := judge(verdict); err == nil ||
						!strings.Contains(err.Error(), `requirement R3: run "aobs" is repeated or inapplicable`) {
						t.Fatalf("%s cited the uncorrected peer: state %s, error %v", verdict, got.GetState(), err)
					}
				}
				return
			}
			got, err := judge("holds")
			if err != nil || got.State != deliveryFulfilled {
				t.Fatalf("unchanged inputs: %s %v", got.GetState(), err)
			}
			if after := len(rowsOf(t, s.db.DB, "evidence_runs")); after != runs {
				t.Fatalf("reuse took %d runs, had %d", after, runs)
			}
		})
	}
}

func producerProof(t *testing.T, record *v1.DeliveryRecord, id string) *v1.DeliveryProof {
	t.Helper()
	for _, claim := range record.Requirements {
		if claim.Id == id {
			return findDeliveryProof(t, claim, "aobs")
		}
	}
	t.Fatalf("no requirement %s", id)
	return nil
}

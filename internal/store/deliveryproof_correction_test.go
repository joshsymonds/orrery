package store

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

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
		{name: "delivered_own_inputs", delivered: true, before: localObservation, reason: "different delivered combination"},
		{name: "peer_input", readsPeer: true, before: jointObservation, reason: "different delivered combination: " + graphSecondID + " is now at corrected"},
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
			var seq int64
			if !tc.delivered {
				seq = combinationMeasurement(t, a, 0, peer, 0, "")
			}
			previous := combinationMeasurement(t, b, 0, a.scope.Candidate, 0, "")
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
				seq = combinationMeasurement(t, a, 0, peer, 0, "")
			}
			if p := producerProof(t, read(), "R3"); !p.Applicable || p.Phase != tc.before || p.Verdict != "holds" {
				t.Fatalf("before the correction: %v", p)
			}

			judge := func(snapshot, producer, receiver, verdict string) (*v1.DeliveryRecord, error) {
				return s.DecideDelivery(t.Context(), &v1.DeliveryDecideRequest{
					Contract: graphContractID, Version: 1, Plan: 1, Action: "judge",
					Snapshot: snapshot, Reason: "Judge the corrected combination",
					Verdicts: []*v1.DeliveryVerdict{
						{Requirement: "R3", Verdict: verdict, Reason: "Interface", Runs: []string{producer}},
						{Requirement: "R1", Verdict: "holds", Reason: "Joined", Runs: []string{receiver, producer}},
					},
				}, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
			}
			old, err := judge(read().Snapshot, "aobs", "bobs", "holds")
			if err != nil || old.GetState() != deliveryFulfilled {
				t.Fatalf("initial judgment: %v %v", old.GetState(), err)
			}
			observations := func() int {
				return len(
					rowsOfQuery(
						t,
						s.db.DB,
						"SELECT id FROM proof_records WHERE kind=(SELECT kind FROM proof_records WHERE id='aobs')",
					),
				)
			}
			initial := observations()
			if initial != 2 {
				t.Fatalf("want two original observations, got %d", initial)
			}
			proofExec(t, s, "UPDATE epics SET stored_base='corrected' WHERE id=$1", graphSecondID)
			proofExec(t, s, "UPDATE epic_tasks SET revision='corrected' WHERE epic=$1", graphSecondID)
			b.prefix, b.scope.Candidate = "fixed", "corrected"
			b.primary.Scope = b.scope
			b.scope.DeliverySnapshot = read().Snapshot
			combinationMeasurement(t, b, previous, a.scope.Candidate, 0, "")

			current := read()
			if current.State != PhaseVerifying || current.Snapshot == old.Snapshot {
				t.Fatal("previous judgment survived peer correction")
			}
			for _, r := range current.GetRequirements() {
				if r.Verdict != nil {
					t.Fatal("carried forward a verdict")
				}
			}
			if _, err = judge(old.Snapshot, "aobs", "bobs", "holds"); !errors.Is(err, ErrContractVersion) {
				t.Fatalf("obsolete decision: %v", err)
			}
			for _, id := range []string{"R1", "R3"} {
				p := producerProof(t, current, id)
				if p.Applicable != (tc.reason == "") || p.InapplicableReason != tc.reason {
					t.Errorf("%s after the correction: applicable=%t phase=%s reason=%q, want reason %q",
						id, p.Applicable, p.Phase, p.InapplicableReason, tc.reason)
				}
			}
			producer := "aobs"
			want := initial + 1
			if tc.reason != "" {
				for _, verdict := range []string{"holds", "fails"} {
					if got, err := judge(current.Snapshot, "aobs", "fixedobs", verdict); err == nil ||
						!strings.Contains(err.Error(), `requirement R3: run "aobs" is repeated or inapplicable`) {
						t.Fatalf("%s cited the uncorrected peer: state %s, error %v", verdict, got.GetState(), err)
					}
				}
				a.scope.DeliverySnapshot = current.Snapshot
				a.prefix = "fresh"
				combinationMeasurement(t, a, seq, b.scope.Candidate, 0, "")
				producer = "freshobs"
				want++
			}
			got, err := judge(read().Snapshot, producer, "fixedobs", "holds")
			if err != nil || got.State != deliveryFulfilled {
				t.Fatalf("corrected inputs: %s %v", got.GetState(), err)
			}
			if after := observations(); after != want {
				t.Fatalf("got %d observations, want %d", after, want)
			}
			filed := getGraph(
				t,
				s,
				&v1.DeliveryGetRequest{Contract: graphContractID, Snapshot: old.Snapshot, Version: 1, Plan: 1},
			)
			for i, r := range old.Requirements {
				if !proto.Equal(r, filed.Requirements[i]) {
					t.Fatalf("lost previous claim %s", r.Id)
				}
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

func TestDeliveryProofDigestOnlyPeer(t *testing.T) {
	t.Parallel()
	a, b := traceStore(t)
	s := a.store
	proofExec(t, s, "INSERT INTO epic_task_requirements VALUES ($1,1,2,'R3')", graphFirstID)
	sourceMeasurement(t, a, 0, "", strings.Repeat("1", 64), 0, "")
	for _, f := range []traceFixture{a, b} {
		if err := s.EndEpic(t.Context(), f.scope.Change, phaseDone, "shipped", nil, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	}
	current := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
	if p := producerProof(t, current, "R3"); p.Applicable || !strings.Contains(p.InapplicableReason, graphSecondID) {
		t.Fatalf("digest cannot establish which peer revision was observed: %v", p)
	}
}

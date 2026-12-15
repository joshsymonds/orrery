package kinds

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofSelectionFloors(t *testing.T) {
	t.Parallel()
	records := make([]*proof.Record, 0, 10)
	var choices []*v1.ProofRecord_Disposition
	batch := &v1.ProofRecord_Execution{ManifestId: "suite"}
	for i, id := range []string{"overlap", "fresh", "independent", "capture", "always", "unresolved", "missing", "late", "required", "gap"} {
		c := &v1.ProofRecord_Consumer{ConsumerId: id, Slot: proto.Uint32(uint32(i))}
		batch.Consumers = append(batch.Consumers, c)
		ob := &v1.ProofRecord_Obligation{
			Consumer:     c,
			Fresh:        id == "fresh",
			Always:       id == "always",
			Required:     id == "required",
			AfterRelease: id == "late",
		}
		records = append(records, &proof.Record{Id: id, Payload: &v1.ProofRecord_Obligation_{Obligation: ob}})
		choice := &v1.ProofRecord_Disposition{
			ObligationId: id,
			Action:       "skip",
			Reason:       "The selected suite covers the same inputs and assertions",
		}
		if id == "gap" {
			choice.Coverage = &v1.ProofRecord_Coverage{Gaps: []string{"new report"}}
		}
		if id != "missing" {
			choices = append(choices, choice)
		}
	}
	floor := SelectionFloor{
		Independent: []string{"independent"},
		Captures:    []string{"capture"},
		Unresolved:  []string{"unresolved"},
	}
	proposal := &proof.SelectionReturn{
		Decision: &v1.ProofRecord_SelectionDecision{Dispositions: choices},
		Batches:  []*v1.ProofRecord_Execution{batch},
	}
	for _, test := range []struct {
		name     string
		proposal *proof.SelectionReturn
		want     string
	}{{"omit overlap", proposal, "skip"}, {"fallback", nil, "run"}, {"recovery", proposal, "run"}} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if test.name == "recovery" {
				test.proposal = &proof.SelectionReturn{
					Decision: proto.CloneOf(proposal.Decision),
					Batches:  proposal.Batches,
				}
				test.proposal.Decision.Dispositions[0].Action = "run"
				test.proposal.Decision.Dispositions[0].Reason = "The retry changed compiler flags"
			}
			result := SettleProofSelection(records, floor, test.proposal)
			if len(result.Dispositions) != len(records) {
				t.Fatal(result)
			}
			for i, choice := range result.Dispositions {
				want := "run"
				if i == 0 {
					want = test.want
				} else if records[i].Id == "late" {
					want = "defer"
				}
				if choice.Action != want || choice.Reason == "" || choice.State == v1.ProofRecord_OUTCOME_SUCCEEDED {
					t.Fatal(choice)
				}
			}
			if test.proposal != nil && len(result.Batches) != 1 {
				t.Fatal("lost shared execution", result)
			}
			for _, b := range result.Batches {
				for _, c := range b.Consumers {
					if result.Dispositions[c.GetSlot()].Action != "run" {
						t.Fatal(c)
					}
				}
			}
		})
	}
}

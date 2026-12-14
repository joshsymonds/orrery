package kinds

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// SelectionFloor carries scheduling facts from the trusted caller, never the proposal.
type SelectionFloor struct {
	Released                          bool
	Captures, Independent, Unresolved []string
}

// SettleProofSelection assigns no verdict. Even a selected run remains pending until judged.
func SettleProofSelection(
	obligations []*proof.Record,
	floor SelectionFloor,
	proposal *proof.SelectionReturn,
) *v1.ProofRecord_Selected {
	out := new(v1.ProofRecord_Selected)
	if proposal == nil {
		proposal = &proof.SelectionReturn{}
	}
	selected := make(map[*v1.ProofRecord_Execution]*v1.ProofRecord_Execution)
	for _, record := range obligations {
		disposition := settleDisposition(record, floor, proposal.Decision.GetDispositions())
		out.Dispositions = append(out.Dispositions, disposition)
		if disposition.Action != string(ActRun) {
			continue
		}
		consumer := record.GetObligation().Consumer
		batch := selectedBatch(consumer, proposal.Batches)
		if batch == nil {
			disposition.Uncertainties = append(
				disposition.Uncertainties,
				"No unique execution proposed. Resolve the outstanding work.",
			)
			continue
		}
		if selected[batch] == nil {
			group := proto.CloneOf(batch)
			group.Consumers = nil
			selected[batch] = group
			out.Batches = append(out.Batches, group)
		}
		selected[batch].Consumers = append(selected[batch].Consumers, consumer)
	}
	return out
}

func settleDisposition(
	record *proof.Record,
	floor SelectionFloor,
	choicesIn []*v1.ProofRecord_Disposition,
) *v1.ProofRecord_Disposition {
	ob := record.GetObligation()
	id := record.Id
	disposition := &v1.ProofRecord_Disposition{
		ObligationId: id,
		Action:       string(ActRun),
		Reason:       "No usable choice. Keep this obligation due.",
		State:        v1.ProofRecord_OUTCOME_PENDING,
	}
	var choices int
	for _, choice := range choicesIn {
		if choice.GetObligationId() != id {
			continue
		}
		choices++
		if strings.TrimSpace(choice.Reason) != "" && (choice.Action == string(ActRun) || choice.Action == "skip") {
			disposition.Action, disposition.Reason = choice.Action, choice.Reason
			disposition.Coverage = proto.CloneOf(choice.Coverage)
			disposition.Uncertainties = slices.Clone(choice.Uncertainties)
		}
	}
	switch {
	case ob.AfterRelease && !floor.Released:
		disposition.Action, disposition.Reason = "defer", "Due only after release"
	case floor.mandatory(ob, id):
		if disposition.Action != string(ActRun) {
			disposition.Action, disposition.Reason = string(
				ActRun,
			), "Required, fresh, independent, unresolved or capture work remains due"
		}
	case choices > 1 || len(disposition.Uncertainties) > 0 || len(disposition.Coverage.GetGaps()) > 0:
		disposition.Action, disposition.Reason = string(ActRun), "Conflicting choices or coverage gaps remain"
	}
	if disposition.Action == "skip" {
		disposition.State = v1.ProofRecord_OUTCOME_SKIPPED
	}

	return disposition
}

func (f SelectionFloor) mandatory(ob *v1.ProofRecord_Obligation, id string) bool {
	return ob.Required || ob.Always || ob.Fresh || slices.Contains(f.Captures, id) ||
		slices.Contains(f.Independent, id) ||
		slices.Contains(f.Unresolved, id)
}

func selectedBatch(receiver *v1.ProofRecord_Consumer, batches []*v1.ProofRecord_Execution) *v1.ProofRecord_Execution {
	var found *v1.ProofRecord_Execution
	for _, batch := range batches {
		for _, consumer := range batch.GetConsumers() {
			if proto.Equal(receiver, consumer) {
				if found != nil {
					return nil
				}
				found = batch
			}
		}
	}
	return found
}

package interpret

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
)

// SelectProofs is a staged entry point. The caller supplies an authenticated write fence and
// the request. Re-read every alternative at the same snapshot before consulting the selector.
func SelectProofs(
	ctx context.Context,
	reader proof.Reader,
	access proof.Access,
	writer proof.Appender,
	write proof.Append,
	request *proof.Record,
	floor kinds.SelectionFloor,
	model proof.Selector,
) (proof.Receipt, error) {
	var none proof.Receipt
	selection := request.GetRequest().GetSelection()
	if selection == nil || len(selection.ObligationIds) == 0 || !proto.Equal(request.Scope, write.Scope) ||
		write.Actor != access.Principal.ID ||
		request.Reason == "" {
		return none, proof.ErrInvalid
	}
	role, err := proof.BuildContext(
		ctx,
		reader,
		access,
		"verification",
		&v1.ProofsGetRequest{Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: write.Scope.Change}},
	)
	if err != nil {
		return none, fmt.Errorf("proof selection: %w", err)
	}
	obs, err := selectionRecords(ctx, reader, access, role, write.Scope, selection.ObligationIds)
	if err != nil {
		return none, fmt.Errorf("proof selection: %w", err)
	}
	manifests, err := selectionRecords(ctx, reader, access, role, write.Scope, selection.ManifestIds)
	if err != nil {
		return none, fmt.Errorf("proof selection: %w", err)
	}
	for _, ob := range obs {
		if ob.GetObligation() == nil {
			return none, proof.ErrInvalid
		}
	}
	request = proto.CloneOf(request)
	request.Actor, request.RequestId = write.Actor, request.Id
	input := proof.SelectionInput{Context: role, Request: proto.CloneOf(request), Manifests: manifests}
	for _, ob := range obs {
		input.Obligations = append(input.Obligations, proto.CloneOf(ob))
	}
	proposal, err := selectionProposal(ctx, model, input, selection)
	if err != nil {
		return none, err
	}
	settled := kinds.SettleProofSelection(obs, floor, proposal)
	write.Records = selectionOutcome(request, settled)
	recoveries, recErr := recoveryRequests(request, proposal)
	if recErr != nil {
		return none, recErr
	}
	write.Records = append(write.Records, recoveries...)
	receipt, err := writer.AppendProofs(ctx, write)
	if err != nil {
		return none, fmt.Errorf("persist selection: %w", err)
	}
	return receipt, nil
}

func selectionOutcome(request *proof.Record, settled *v1.ProofRecord_Selected) []*proof.Record {
	decision, result := proto.CloneOf(request), proto.CloneOf(request)
	decision.Id, result.Id = request.Id+"-decision", request.Id+"-result"
	decision.Reason = "Verification choices with mandatory floors and default runs"
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: request.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{Dispositions: settled.Dispositions},
			},
		},
	}
	result.Reason = "Pending execution or evidence review. Skips give no credit."
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{
			DecisionId: decision.Id,
			Operation:  &v1.ProofRecord_Result_Selection{Selection: settled},
		},
	}
	records := []*proof.Record{request, decision, result}
	for _, r := range records {
		r.State = v1.ProofRecord_OUTCOME_PENDING
	}

	return records
}

func selectionRecords(
	ctx context.Context,
	reader proof.Reader,
	access proof.Access,
	role *proof.RoleContext,
	scope *v1.ProofRecord_Scope,
	ids []string,
) ([]*proof.Record, error) {
	records := make([]*proof.Record, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		query := proto.CloneOf(role.Query)
		query.Selector = &v1.ProofsGetRequest_RecordId{RecordId: id}
		page, readErr := reader.ReadProofs(ctx, access, query)
		if readErr != nil {
			return nil, fmt.Errorf("read selection record: %w", readErr)
		}
		if seen[id] || page.Snapshot != query.Snapshot || len(page.Records) != 1 || page.Records[0].Id != id ||
			!proto.Equal(page.Records[0].Scope, scope) {
			return nil, proof.ErrStale
		}
		seen[id] = true
		records = append(records, page.Records[0])
	}
	return records, nil
}

func recoveryRequests(request *proof.Record, proposal *proof.SelectionReturn) ([]*proof.Record, error) {
	records := make([]*proof.Record, 0, len(proposal.Recovery))
	for _, recovery := range proposal.Recovery {
		if len(recovery.GetConsumers()) == 0 {
			return nil, proof.ErrInvalid
		}
		rec := proto.CloneOf(request)
		rec.Id = request.Id + "-recover-" + recovery.AttemptId
		rec.RequestId = rec.Id
		rec.Reason = recovery.Interruption
		rec.Payload = &v1.ProofRecord_Request_{
			Request: &v1.ProofRecord_Request{
				Receiver:  recovery.Consumers[0],
				Operation: &v1.ProofRecord_Request_Recovery{Recovery: recovery},
			},
		}
		records = append(records, rec)
	}

	return records, nil
}

func selectionProposal(
	ctx context.Context,
	model proof.Selector,
	input proof.SelectionInput,
	selection *v1.ProofRecord_Selection,
) (*proof.SelectionReturn, error) {
	proposal, err := model.Select(ctx, input)
	if err != nil && !errors.Is(err, proof.ErrUnavailable) {
		return nil, fmt.Errorf("proof selection: %w", err)
	}
	if err != nil || proposal == nil {
		proposal = &proof.SelectionReturn{}
	}
	for _, batch := range proposal.Batches {
		if !slices.Contains(selection.ManifestIds, batch.GetManifestId()) {
			proposal = &proof.SelectionReturn{}
			break
		}
	}

	return proposal, nil
}

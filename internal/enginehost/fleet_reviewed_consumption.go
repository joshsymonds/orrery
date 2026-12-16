package enginehost

import (
	"context"
	"errors"

	"google.golang.org/protobuf/proto"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewedBinding derives the durable placement a verified return must name. Every identity the committed fence, result and
// receipt carry must agree: the receipt digest, the record sealed to that digest, the request, and the attempt, lease and
// machine of the committed result. The placement is then the fence's grant, host and attempt for the selector's generation.
// It reads no ledger, so a torn or substituted return is refused before any durable state is consulted.
func reviewedBinding(sel ReviewedSelector, imported ReviewedImported) (ReviewedPlacement, error) {
	fence, result := imported.Fence, imported.Result.GetResult()
	if fence == nil || imported.Receipt == nil || imported.Digest == "" || imported.Result == nil || result == nil {
		return ReviewedPlacement{}, ErrReviewedReturn
	}
	if err := reviewedSealed(imported); err != nil {
		return ReviewedPlacement{}, err
	}
	if err := reviewedSubject(sel, imported); err != nil {
		return ReviewedPlacement{}, err
	}
	return ReviewedPlacement{
		Generation: sel.Identity.Generation,
		Grant:      fence.GetGrantId(),
		Host:       fence.GetMachine().GetMachineId(),
		Attempt:    fence.GetAttemptId(),
	}, nil
}

// reviewedSealed checks that the receipt digests to the imported digest and that the result record is sealed to that digest.
func reviewedSealed(imported ReviewedImported) error {
	digest, err := ft.ReceiptSHA256(imported.Fence, imported.Receipt)
	if err != nil || digest != imported.Digest {
		return errors.Join(ErrReviewedReturn, err)
	}
	if imported.Result.GetRecordId() != "result-"+digest {
		return ErrReviewedReturn
	}
	return nil
}

// reviewedSubject checks that the fence, the result and the record name the selector's request, and that the result's
// attempt, lease and machine are the fence's, with the grant, attempt and machine the placement needs.
func reviewedSubject(sel ReviewedSelector, imported ReviewedImported) error {
	fence, result := imported.Fence, imported.Result.GetResult()
	if fence.GetRequestId() != sel.Identity.Request || imported.Result.GetRequestId() != sel.Identity.Request {
		return ErrReviewedSubstitution
	}
	if result.GetAttemptId() != fence.GetAttemptId() || result.GetLeaseId() != fence.GetLeaseId() ||
		!proto.Equal(result.GetMachine(), fence.GetMachine()) {
		return ErrReviewedSubstitution
	}
	if fence.GetGrantId() == "" || fence.GetAttemptId() == "" || fence.GetMachine().GetMachineId() == "" {
		return ErrReviewedSubstitution
	}
	return nil
}

// reviewedBound refuses a verified return unless the durable stage holds the selector's exact occurrence and the placement
// the return names is the placement the ledger recorded for that occurrence. Only the durable record decides the placement;
// the return can only name it.
func reviewedBound(
	ctx context.Context,
	st *store.Store,
	physical *ProofPhysical,
	sel ReviewedSelector,
	imported ReviewedImported,
) error {
	if st == nil || physical == nil || physical.Store == nil {
		return ErrReviewedAuthority
	}
	held, err := reviewedStageOf(ctx, st, physical, sel.Identity)
	if err != nil {
		return err
	}
	placement, err := reviewedBinding(sel, imported)
	if err != nil {
		return err
	}
	return reviewedDurable(ctx, physical, held, sel, placement)
}

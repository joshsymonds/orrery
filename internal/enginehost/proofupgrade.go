package enginehost

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// UpgradeProofEpic reads both reviewed files at the exact origin revision
// already adopted by this execution. Never run a reporter from a task tip.
func (s *epicService) UpgradeProofEpic(
	ctx context.Context,
	req *connect.Request[v1.UpgradeProofEpicRequest],
) (*connect.Response[v1.UpgradeProofEpicResponse], error) {
	id := req.Msg.GetId()
	if id == "" || req.Msg.GetBase() == "" || isBlank(req.Msg.GetReason()) {
		return nil, refuseEpic(connect.CodeInvalidArgument, "id, base and reason required")
	}
	if s.delivery == nil || s.epics == nil {
		return nil, refuseEpic(connect.CodeFailedPrecondition, "delivery unavailable")
	}
	maker, err := s.controlMaker(ctx, id, req.Header())
	if err != nil {
		return nil, err
	}
	if !writerUpgradeCaller(req, maker) {
		return nil, refuseEpic(connect.CodePermissionDenied, "requires the owner or steering Director")
	}
	row, err := s.delivery.Epic(ctx, id)
	if err != nil {
		return nil, epicControlError(id, err)
	}
	if row.Base != req.Msg.GetBase() || row.ProofPin != nil {
		return nil, refuseEpic(connect.CodeFailedPrecondition, "base changed or proof already pinned")
	}
	if err = s.writerPolicy(ctx, &row); err != nil {
		return nil, refuseEpic(connect.CodeFailedPrecondition, err.Error())
	}
	if err = s.delivery.UpgradeWriterProof(ctx, row, req.Msg.GetReason(), maker, time.Now()); err != nil {
		return nil, refuseEpic(connect.CodeFailedPrecondition, err.Error())
	}
	message, err := s.storedEpic(ctx, id)
	if err != nil {
		return nil, epicStoreError(err)
	}
	return connect.NewResponse(&v1.UpgradeProofEpicResponse{Epic: message}), nil
}

func (s *epicService) writerPolicy(ctx context.Context, row *store.ChangeRow) error {
	reader := proofReader{hosts: s.hosts}
	pin, err := proof.Resolve(
		ctx,
		reader,
		proof.ResolveRequest{
			Repository: row.Repository,
			Host:       row.Host,
			Base:       row.Base,
			Authority:  "writer gate upgrade " + row.ID + " at " + row.Base,
		},
	)
	if err != nil {
		return fmt.Errorf("reviewed declaration: %w", err)
	}
	if pin == nil {
		return fmt.Errorf("no declaration at %s", row.Base)
	}
	row.ProofPin = pin
	row.ProofStages, err = s.resolveStages(ctx, *row)
	if err != nil {
		return fmt.Errorf("reviewed gates: %w", err)
	}
	if row.ProofStages == nil {
		return fmt.Errorf("no stage policy at %s", row.Base)
	}
	matches, err := WriterPolicyMatches(ctx, s.hosts, pin, row.ProofStages, row.StoredBase)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("stored base differs from reviewed writer policy")
	}
	return nil
}

// WriterPolicyMatches checks the immutable starting tree. A writer already
// working on a legacy base retains the full project gate on a new attempt.
func WriterPolicyMatches(
	ctx context.Context,
	hosts hostexec.Hosts,
	pin *proof.Pin,
	policy *proof.StagePin,
	base string,
) (bool, error) {
	if pin == nil || policy == nil || base == "" {
		return false, proof.ErrInvalid
	}
	reader := proofReader{hosts: hosts}
	for path, want := range map[string]string{proof.DeclarationPath: pin.GitObject, proof.StagePolicyPath: policy.GitObject} {
		got, _, found, readErr := reader.ReadProofBlob(ctx, pin.Repository, pin.Host, base, path)
		if readErr != nil {
			return false, fmt.Errorf("read %s at writer base: %w", path, readErr)
		}
		if !found || got != want {
			return false, nil
		}
	}
	return true, nil
}

func writerUpgradeCaller(req *connect.Request[v1.UpgradeProofEpicRequest], maker store.Maker) bool {
	_, identified := epicCallerOf(req.Header())
	return maker.By == store.MakerConversation || (!identified && maker.By == store.MakerOwner)
}

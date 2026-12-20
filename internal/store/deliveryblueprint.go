package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/blueprint"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Recheck stored agreements before Begin and review. readDeliveryBody derives
// each owner from the pinned Plan, independently of the scenario mapping.
func reviewedBlueprints(current *v1.DeliveryRecord) ([]*enginev1.DesignBlueprint, error) {
	body, err := decodeEpicContract(current.GetBody())
	if err != nil {
		return nil, err
	}
	if len(body.GetBlueprints()) == 0 {
		return body.GetBlueprints(), nil
	}
	if err = blueprint.Validate(body); err != nil {
		return nil, fmt.Errorf("agreement: %w", err)
	}
	for _, requirement := range current.GetRequirements() {
		if requirement.GetOwner() == "" {
			return nil, fmt.Errorf("assign an owner for requirement %s", requirement.GetId())
		}
	}
	return body.GetBlueprints(), nil
}

// Check both the proposal and the exact body restored by settleDeliveryQuestion.
// A repository move also changes the meaning of each repository-relative pin.
func checkBlueprintRevision(
	ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, req *v1.DeliveryDecideRequest, actor string,
) error {
	if req.GetBody() == "" || req.GetAction() == deliveryReject {
		return nil
	}
	before, err := decodeEpicContract(current.GetBody())
	if err != nil {
		return err
	}
	after, err := decodeEpicContract(req.GetBody())
	if err != nil {
		return err
	}
	if sameBlueprints(before, after) {
		return nil
	}
	if actor != MakerOwner && req.GetAction() != deliveryAsk {
		return errors.New("use ask with the revised agreement for the owner to decide a blueprint change")
	}
	prior, next := before.GetBlueprints(), after.GetBlueprints()
	moved := before.GetRepository() != after.GetRepository()
	byID := make(map[string]*enginev1.DesignBlueprint, len(prior))
	for _, b := range prior {
		byID[b.GetId()] = b
	}
	added := make(map[string]uint32)
	for _, b := range next {
		old := byID[b.GetId()]
		if old == nil {
			added[b.GetId()] = b.GetRevision()
		} else if (moved || !proto.Equal(old, b)) && b.GetRevision() <= old.GetRevision() {
			return fmt.Errorf("blueprint %q changed; advance its revision past %d", b.GetId(), old.GetRevision())
		}
	}
	if len(added) == 0 {
		return nil
	}
	return checkReturningBlueprints(ctx, db, current, added)
}

func sameBlueprints(before, after *enginev1.EpicContract) bool {
	if len(before.GetBlueprints()) > 0 && before.GetRepository() != after.GetRepository() {
		return false
	}
	return slices.EqualFunc(before.GetBlueprints(), after.GetBlueprints(), func(a, b *enginev1.DesignBlueprint) bool {
		return proto.Equal(a, b)
	})
}

// A withdrawn id still names its accepted revisions. Only an addition needs
// this history lookup. Unaccepted drafts before Begin never set a baseline.
func checkReturningBlueprints(
	ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, added map[string]uint32,
) error {
	versions, err := sqlcgen.New(db).ListContractVersions(ctx, current.GetContract())
	if err != nil {
		return fmt.Errorf("read blueprint history: %w", err)
	}
	var first int64
	for _, decision := range current.GetDecisions() {
		if decision.GetAction() == deliveryBegin {
			first = decision.GetVersion()
			break
		}
	}
	for _, version := range versions {
		if version.Version < first || version.Version >= current.GetVersion() {
			continue
		}
		body, decodeErr := decodeEpicContract(version.Body)
		if decodeErr != nil {
			return decodeErr
		}
		for _, old := range body.GetBlueprints() {
			if revision, ok := added[old.GetId()]; ok && revision <= old.GetRevision() {
				return fmt.Errorf(
					"blueprint %q previously used revision %d; advance its revision",
					old.GetId(),
					old.GetRevision(),
				)
			}
		}
	}
	return nil
}

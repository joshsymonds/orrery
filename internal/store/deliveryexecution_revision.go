package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// CheckDeliveryAmendment redirects callers to the agreement before the service
// checks who may amend an unplanned execution. The writer rechecks membership.
func (s *Store) CheckDeliveryAmendment(ctx context.Context, id string) error {
	return refuseDeliveryAmendment(ctx, s.read, id)
}

// refuseDeliveryAmendment checks both direct and planner amendments inside the
// same write. Recapture uses the item already agreed and never changes it.
func refuseDeliveryAmendment(ctx context.Context, db sqlcgen.DBTX, id string) error {
	var contract string
	err := db.QueryRowContext(ctx, `SELECT contract FROM delivery_changes WHERE change_id=$1 LIMIT 1`, id).
		Scan(&contract)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read agreement of change %s: %w", id, err)
	}
	return RefusalError(
		fmt.Sprintf(
			"change %s is governed by agreement %s; read plan_get by change. The Director or Orchestrator can use "+
				"plan_decide revise with the reason, effective agreement and revised Change specification, or add a corrective Change",
			id,
			contract,
		),
	)
}

// reason is present only on an agreement revision. A Plan edit alone cannot
// change what an already authorized execution claims or how it proves it.
type executionRevision struct {
	plan   int64
	at     time.Time
	reason string
}

// A graph edit can reserialize a specification without changing the execution.
func sameExecutionSpec(before, change *v1.DeliveryChange) bool {
	if before.GetSpecification() == change.GetSpecification() {
		return true
	}
	original, err := DeliverySpecification(before)
	if err != nil {
		return false
	}
	updated, err := DeliverySpecification(change)
	return err == nil && proto.Equal(original, updated)
}

func (rev executionRevision) project(
	ctx context.Context,
	db sqlcgen.DBTX,
	head sqlcgen.Epic,
	before, change *v1.DeliveryChange,
) error {
	if sameExecutionSpec(before, change) {
		return nil
	}
	original, err := DeliverySpecification(before)
	if err != nil {
		return err
	}
	updated, err := DeliverySpecification(change)
	if err != nil {
		return err
	}
	if rev.reason == "" || ShippedPhase(head.Phase) || IsClosedPhase(head.Phase) || head.Phase == PhaseReleasing {
		return fmt.Errorf(
			"change %s already has an execution; use plan_decide revise for unshipped requirements or give replacement work a new id",
			head.ID,
		)
	}
	prior, next := original.GetRequirements(), updated.GetRequirements()
	original.Requirements, updated.Requirements = nil, nil
	if !proto.Equal(original, updated) || len(prior) != len(next) {
		return fmt.Errorf("change %s: retain its execution settings and assigned ids, or use a new id", head.ID)
	}
	if err = rev.projectRows(ctx, db, head, prior, next); err != nil {
		return err
	}
	if head.Phase == PhaseHeld && updated.GetAssignment() != nil {
		return refreshHeldAssignment(ctx, db, head.ID, updated.GetAssignment())
	}
	return nil
}

func (rev executionRevision) projectRows(ctx context.Context, db sqlcgen.DBTX, head sqlcgen.Epic,
	prior, next []*enginev1.EpicRequirement,
) error {
	byID := make(map[string]*enginev1.EpicRequirement, len(prior))
	for _, row := range prior {
		byID[row.GetId()] = row
	}
	for _, row := range next {
		previous := byID[row.GetId()]
		if previous == nil {
			return fmt.Errorf("change %s: retain assigned requirement ids or use a new id", head.ID)
		}
		if proto.Equal(previous, row) {
			continue
		}
		if err := rev.projectRequirement(ctx, db, head, previous, row); err != nil {
			return err
		}
	}
	return nil
}

func (rev executionRevision) projectRequirement(ctx context.Context, db sqlcgen.DBTX, head sqlcgen.Epic,
	prior, next *enginev1.EpicRequirement,
) error {
	id := prior.GetId()
	if strings.TrimSpace(next.GetText()) == "" {
		return fmt.Errorf("change %s: supply a claim for requirement %s", head.ID, id)
	}
	text, item := next.GetText(), next.GetItem()
	next.Text, next.Item = prior.GetText(), prior.GetItem()
	if !proto.Equal(prior, next) {
		return fmt.Errorf("change %s: revise only the claim and evidence item of %s", head.ID, id)
	}
	if text != prior.GetText() {
		if err := rev.projectClaim(ctx, db, head, id, text); err != nil {
			return err
		}
	}
	if proto.Equal(prior.GetItem(), item) {
		return nil
	}
	queries := sqlcgen.New(db)
	amend := Amendment{Requirement: id, Item: EvidenceItemOf(item), Reason: rev.reason}
	if claimChanged(EvidenceItemOf(prior.GetItem()), amend.Item) && !afterReleaseUnlanded(amend.Item, head) {
		return fmt.Errorf(
			"change %s requirement %s needs a fresh red check; use a new id for the replacement Change so the check runs before it builds",
			head.ID,
			id,
		)
	}
	started, err := startAmendment(ctx, queries, head.ID, amendStart{
		amender: AmenderOrreryd, delivery: true, Amendment: amend,
	}, rev.at)
	if err != nil {
		return fmt.Errorf("change %s requirement %s: %w", head.ID, id, err)
	}
	applied, err := applyUnchanged(ctx, queries, started, rev.at)
	if err != nil {
		return err
	}
	if applied.State == AmendmentChecking {
		return fmt.Errorf(
			"change %s requirement %s needs a fresh red check; give replacement work a new id",
			head.ID,
			id,
		)
	}
	return nil
}

func (rev executionRevision) projectClaim(
	ctx context.Context,
	db sqlcgen.DBTX,
	head sqlcgen.Epic,
	id, text string,
) error {
	change := head.ID
	result, err := db.ExecContext(ctx, `UPDATE epic_requirements SET text=$1 WHERE epic=$2 AND id=$3`, text, change, id)
	if err != nil {
		return fmt.Errorf("update claim %s of %s: %w", id, change, err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count claim %s of %s: %w", id, change, err)
	}
	if count != 1 {
		return fmt.Errorf("change %s must have one existing requirement %s; give replacement work a new id", change, id)
	}
	queries := sqlcgen.New(db)
	key := fmt.Sprintf("delivery-%d-%s", rev.plan, id)
	cause := fmt.Sprintf("Revised requirement %s under %s. Read its current claim before continuing.", id, rev.reason)
	if _, err = appendDecision(ctx, queries, change, key, cause, 0, Maker{By: MakerOrreryd}, "", rev.at); err != nil {
		return err
	}
	if head.Phase == PhaseHeld {
		// The first assignment or planning pass will see the revised claim.
		return nil
	}
	return insertTrigger(ctx, queries, change, key, cause, rev.at)
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/blueprint"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// validateDeliveryPlan checks graph structure and the exact set of canonical
// ids each execution will receive. The assigned work and its proof can differ
// from the whole-result claim, whose meaning the judge evaluates.
func validateDeliveryPlan(contract, body string, plan *v1.DeliveryPlan, previous map[string]*v1.DeliveryChange) error {
	agreement, err := decodeEpicContract(body)
	if err != nil {
		return err
	}
	if err = blueprint.Validate(agreement); err != nil {
		return fmt.Errorf("agreement: %w", err)
	}
	if agreement.GetId() != contract {
		return fmt.Errorf("agreement id %q does not match contract %s", agreement.GetId(), contract)
	}
	if agreement.GetAssignment() != nil {
		return errors.New("an agreement cannot carry an assignment; put it in the specification of one change")
	}
	if len(plan.GetChanges()) == 0 {
		return errors.New("provide a plan with at least one change")
	}
	if len(agreement.GetRequirements()) == 0 {
		return errors.New("name at least one agreement requirement for the plan to deliver")
	}
	owners := map[string]string{}
	for _, requirement := range agreement.GetRequirements() {
		id := requirement.GetId()
		if _, ok := owners[id]; ok || strings.TrimSpace(id) == "" {
			return fmt.Errorf("blank or duplicate agreement requirement %q", id)
		}
		owners[id] = ""
	}
	if _, err = DeliveryOrder(plan); err != nil {
		return err
	}
	for _, change := range plan.GetChanges() {
		if err = validateDeliveryProjection(change, previous[change.GetId()], owners); err != nil {
			return fmt.Errorf("change %s: %w", change.GetId(), err)
		}
	}
	for _, requirement := range agreement.GetRequirements() {
		if owners[requirement.GetId()] == "" {
			return fmt.Errorf("assign an owner for requirement %s", requirement.GetId())
		}
	}
	return nil
}

func validateDeliveryProjection(change, previous *v1.DeliveryChange, owners map[string]string) error {
	for _, field := range []string{change.GetId(), change.GetTitle(), change.GetRepository(), change.GetBase(), change.GetTarget(), change.GetReason()} {
		if strings.TrimSpace(field) == "" {
			return errors.New("provide an id, title, repository, base, target and reason")
		}
	}
	specification, err := DeliverySpecification(change)
	if err != nil {
		return err
	}
	if len(specification.GetBlueprints()) != 0 {
		return errors.New("keep blueprints in the agreement; assign only local requirements in each change")
	}
	// A delivered specification records what shipped. A later graph can
	// reassign or drop those obligations without rewriting that specification.
	shipped := ShippedPhase(previous.GetPhase()) && sameExecutionSpec(previous, change)
	if err = CheckAssignment(specification); err != nil && !shipped {
		return err
	}
	projected := slices.Concat(change.GetOwns(), change.GetContributes())
	if len(projected) == 0 && !shipped {
		return errors.New("name the requirements this change owns or contributes to")
	}
	ids := make(map[string]bool, len(projected))
	for _, id := range projected {
		if _, ok := owners[id]; !ok || ids[id] {
			return fmt.Errorf("unknown or repeated requirement %s", id)
		}
		ids[id] = true
	}
	for _, id := range change.GetOwns() {
		if owners[id] != "" {
			return fmt.Errorf("requirement %s already owned by %s", id, owners[id])
		}
		owners[id] = change.GetId()
	}
	return matchExecutionRequirements(specification, ids, shipped)
}

func matchExecutionRequirements(spec *enginev1.EpicContract, assigned map[string]bool, shipped bool) error {
	seen := make(map[string]bool, len(spec.GetRequirements()))
	for _, item := range spec.GetRequirements() {
		id := item.GetId()
		if seen[id] || (!assigned[id] && !shipped) {
			return fmt.Errorf("unexpected or repeated execution requirement %s", id)
		}
		seen[id] = true
		delete(assigned, id)
	}
	if len(assigned) != 0 {
		return errors.New("execution specification must include every assigned requirement exactly once")
	}
	return nil
}

// DeliverySpecification decodes a Change for validation or execution. The
// specification cannot redirect the Change to a different repository or base.
func DeliverySpecification(change *v1.DeliveryChange) (*enginev1.EpicContract, error) {
	specification, err := decodeEpicContract(change.GetSpecification())
	if err != nil {
		return nil, fmt.Errorf("read execution specification: %w", err)
	}
	if specification.GetId() != change.GetId() || specification.GetRepository() != change.GetRepository() ||
		specification.GetTitle() != change.GetTitle() ||
		(specification.GetBase() != "" && specification.GetBase() != change.GetBase()) {
		return nil, errors.New("execution specification must match the change id, repository, title and base")
	}
	specification.Base = change.GetBase()
	return specification, nil
}

// DeliveryOrder validates the dependency graph and returns the Change IDs in start order for Designs.Begin.
func DeliveryOrder(plan *v1.DeliveryPlan) ([]string, error) {
	changes := make(map[string]bool, len(plan.GetChanges()))
	for _, change := range plan.GetChanges() {
		if changes[change.GetId()] {
			return nil, fmt.Errorf("duplicate change %s", change.GetId())
		}
		changes[change.GetId()] = true
	}
	incoming := map[string]int{}
	consumers := map[string][]string{}
	var ready []string
	for _, change := range plan.GetChanges() {
		id := change.GetId()
		seen := map[string]bool{}
		for _, edge := range change.GetAfter() {
			parent := edge.GetChange()
			if !changes[parent] || seen[parent] || strings.TrimSpace(edge.GetReason()) == "" {
				return nil, fmt.Errorf(
					"change %s: name each predecessor once with a reason; invalid edge to %q",
					id,
					parent,
				)
			}
			seen[parent] = true
			consumers[parent] = append(consumers[parent], id)
		}
		incoming[id] = len(seen)
		if len(seen) == 0 {
			ready = append(ready, id)
		}
	}
	for index := 0; index < len(ready); index++ {
		for _, id := range consumers[ready[index]] {
			incoming[id]--
			if incoming[id] == 0 {
				ready = append(ready, id)
			}
		}
	}
	if len(ready) != len(changes) {
		return nil, errors.New("plan contains a dependency cycle; remove the circular wait")
	}
	return ready, nil
}

// expandDeliveryReferences resolves id-only members against the exact Plan
// checked under the writer lock. A partial edit is not a reference: validate
// it as a full Change rather than silently discarding fields the caller sent.
func expandDeliveryReferences(plan *v1.DeliveryPlan, previous map[string]*v1.DeliveryChange) error {
	for i, change := range plan.GetChanges() {
		id := change.GetId()
		if !proto.Equal(change, &v1.DeliveryChange{Id: id}) {
			continue
		}
		prior := previous[id]
		if prior == nil {
			return fmt.Errorf("change %q is not in the current plan; supply a complete change", id)
		}
		plan.Changes[i] = proto.CloneOf(prior)
	}
	return nil
}

// prepareDeliveryPlan assigns server-owned identities without trusting copied
// run state. Even a proposed Change consumes a stable number across reordering,
// removal and later proposal. Only a started Change retains authorization.
func prepareDeliveryPlan(
	ctx context.Context,
	db sqlcgen.DBTX,
	req *v1.DeliveryDecideRequest,
	current *v1.DeliveryRecord,
) error {
	plan := req.GetProposed()
	previous := make(map[string]*v1.DeliveryChange, len(current.GetPlan().GetChanges()))
	for _, change := range current.GetPlan().GetChanges() {
		previous[change.GetId()] = change
	}
	if err := expandDeliveryReferences(plan, previous); err != nil {
		return err
	}
	version, body := current.GetVersion(), current.GetBody()
	if req.GetBody() != "" {
		version++
		body = req.GetBody()
	}
	if err := validateDeliveryPlan(current.GetContract(), body, plan, previous); err != nil {
		return err
	}
	var high, revision int64
	err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0),COALESCE(MAX(number),0)
		FROM delivery_changes WHERE contract=$1`, current.GetContract()).Scan(&revision, &high)
	if err != nil {
		return fmt.Errorf("read latest plan identities: %w", err)
	}
	plan.Revision, plan.Version = revision+1, version
	if strings.TrimSpace(plan.GetReason()) == "" {
		plan.Reason = req.GetReason()
	}
	for _, change := range plan.GetChanges() {
		change.Phase, change.ReleasedRevision = "", ""
		change.AuthorizedVersion, change.AuthorizedPlan = plan.Version, plan.Revision
		if prior := previous[change.GetId()]; prior != nil && current.GetAcceptedPlan() != 0 {
			change.Number, change.ColourIndex = prior.Number, prior.ColourIndex
			change.AuthorizedVersion, change.AuthorizedPlan = prior.AuthorizedVersion, prior.AuthorizedPlan
			continue
		}
		if identityErr := assignDeliveryIdentity(ctx, db, current.GetContract(), change, &high); identityErr != nil {
			return identityErr
		}
	}
	return nil
}

func assignDeliveryIdentity(
	ctx context.Context,
	db sqlcgen.DBTX,
	contract string,
	change *v1.DeliveryChange,
	high *int64,
) error {
	id := change.GetId()
	held, err := contractIDHeld(ctx, sqlcgen.New(db), id)
	if err != nil {
		return err
	}
	if held {
		return fmt.Errorf("change %s: id is already in use; choose a fresh id", id)
	}
	var parent string
	err = db.QueryRowContext(ctx, `SELECT contract, number, colour_index FROM delivery_changes WHERE change_id=$1 ORDER BY revision DESC LIMIT 1`, id).
		Scan(&parent, &change.Number, &change.ColourIndex)
	if errors.Is(err, sql.ErrNoRows) {
		const hues = 8
		*high++
		change.Number, change.ColourIndex = *high, (*high-1)%hues
		return nil
	}
	if err != nil {
		return fmt.Errorf("read identity of change %s: %w", id, err)
	}
	if parent != contract {
		return fmt.Errorf("change %s already belongs to %s", id, parent)
	}
	return nil
}

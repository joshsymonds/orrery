package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// startDeliveryChanges activates an entire validated Plan in its agreement write.
// Prepared rows are keyed by Change id, never by the order of preparation or the
// order of the graph. Only the first activation inserts all of them.
func startDeliveryChanges(ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, plan *v1.DeliveryPlan,
	rows []ChangeRow, at time.Time,
) error {
	prior := make(map[string]*v1.DeliveryChange)
	if current.GetAcceptedPlan() != 0 {
		for _, change := range current.GetPlan().GetChanges() {
			prior[change.GetId()] = change
		}
	}
	revision := executionRevision{plan: plan.GetRevision(), at: at}
	if plan.GetVersion() > current.GetVersion() {
		var words string
		err := db.QueryRowContext(ctx, `SELECT words FROM contract_versions WHERE contract=$1 AND version=$2`,
			current.GetContract(), plan.GetVersion()).Scan(&words)
		if err != nil {
			return fmt.Errorf("read effective agreement revision: %w", err)
		}
		revision.reason = fmt.Sprintf(
			"agreement %s v%d, Plan %d: %s",
			current.GetContract(),
			plan.GetVersion(),
			revision.plan,
			words,
		)
	}
	if err := activateExecutions(ctx, db, prior, plan, rows, revision); err != nil {
		return err
	}
	queries := sqlcgen.New(db)
	for _, removed := range current.GetPlan().GetChanges() {
		if prior[removed.GetId()] == nil {
			continue
		}
		if err := supersedeExecution(ctx, queries, removed, plan, current.GetContract(), at); err != nil {
			return err
		}
	}
	return nil
}

// activateExecutions consumes retained ids from prior, leaving only the Changes
// that must be superseded, in the same write, after their successors exist.
func activateExecutions(ctx context.Context, db sqlcgen.DBTX, prior map[string]*v1.DeliveryChange,
	plan *v1.DeliveryPlan, rows []ChangeRow, revision executionRevision,
) error {
	prepared := make(map[string]*ChangeRow, len(rows))
	for index := range rows {
		row := &rows[index]
		if _, duplicate := prepared[row.ID]; duplicate {
			return fmt.Errorf("change %s was prepared twice", row.ID)
		}
		prepared[row.ID] = row
	}
	for _, change := range plan.GetChanges() {
		id := change.GetId()
		if previous := prior[id]; previous != nil {
			if err := retainExecution(ctx, db, previous, change, revision); err != nil {
				return err
			}
			delete(prior, id)
			continue
		}
		row, ready := prepared[id]
		if !ready {
			return fmt.Errorf("change %s has no prepared execution; prepare every new change", id)
		}
		if err := insertExecution(ctx, db, *row, change, plan.GetRevision()); err != nil {
			return err
		}
		delete(prepared, id)
	}
	for id := range prepared {
		return fmt.Errorf("change %s is not a new member of the plan", id)
	}
	return nil
}

// A new predecessor is unshipped whether it has been inserted yet or not.
func insertExecution(
	ctx context.Context,
	db sqlcgen.DBTX,
	row ChangeRow,
	change *v1.DeliveryChange,
	revision int64,
) error {
	spec, specErr := DeliverySpecification(change)
	if specErr != nil {
		return specErr
	}
	if err := validateExecution(row, change, spec); err != nil {
		return err
	}
	queries := sqlcgen.New(db)
	for _, edge := range change.GetAfter() {
		phase, err := executionPhase(ctx, db, edge.GetChange())
		if err != nil {
			return err
		}
		if !ShippedPhase(phase) {
			row.Phase = PhaseHeld
			break
		}
	}
	if err := insertEpic(ctx, queries, row, spec.GetAssignment()); err != nil {
		return err
	}
	if err := queries.SetEpicNumber(
		ctx,
		sqlcgen.SetEpicNumberParams{Number: change.GetNumber(), ID: row.ID},
	); err != nil {
		return fmt.Errorf("set number of change %s: %w", row.ID, err)
	}
	colour := sqlcgen.SetEpicColourIndexParams{ColourIndex: change.GetColourIndex(), ID: row.ID}
	if err := queries.SetEpicColourIndex(ctx, colour); err != nil {
		return fmt.Errorf("set colour of change %s: %w", row.ID, err)
	}
	if row.Phase == PhaseHeld {
		return writeDeliveryHold(ctx, db, change, revision)
	}
	return nil
}

func validateExecution(row ChangeRow, change *v1.DeliveryChange, spec *enginev1.EpicContract) error {
	workflow := change.GetWorkflow()
	if workflow == "" {
		workflow = DefaultWorkflowName
	}
	if row.Workflow.Name != workflow {
		return fmt.Errorf("prepared change %s must pin workflow %q, not %q", row.ID, workflow, row.Workflow.Name)
	}
	if row.Base != change.GetBase() || row.Title != change.GetTitle() || row.Phase != phaseAccepted ||
		row.Repository == "" || change.GetHost() != "" && row.Host != change.GetHost() {
		return fmt.Errorf("prepared change %s does not match the approved plan; prepare it again", row.ID)
	}
	if err := validatePreparedOverrides(row, spec); err != nil {
		return err
	}
	return validatePreparedRequirements(row, spec)
}

// Ownership transfers do not rewrite historical work. A reasoned agreement
// revision can update a retained unshipped claim and its executable proof.
func retainExecution(
	ctx context.Context,
	db sqlcgen.DBTX,
	before, change *v1.DeliveryChange,
	revision executionRevision,
) error {
	if before.GetBase() != change.GetBase() ||
		before.GetHost() != change.GetHost() || before.GetRepository() != change.GetRepository() ||
		before.GetTarget() != change.GetTarget() || before.GetTitle() != change.GetTitle() ||
		before.GetWorkflow() != change.GetWorkflow() {
		return fmt.Errorf("change %s has an execution; give replacement work a new id", change.GetId())
	}
	head, err := epicHead(ctx, sqlcgen.New(db), change.GetId())
	if err != nil {
		return err
	}
	if projectErr := revision.project(ctx, db, head, before, change); projectErr != nil {
		return projectErr
	}
	if head.Phase == PhaseHeld {
		return writeDeliveryHold(ctx, db, change, revision.plan)
	}
	for _, edge := range change.GetAfter() {
		if !slices.ContainsFunc(before.GetAfter(), func(prior *v1.DeliveryDependency) bool {
			return prior.GetChange() == edge.GetChange()
		}) {
			return fmt.Errorf("change %s already started; give work needing a new predecessor a new id", head.ID)
		}
	}
	return nil
}

func supersedeExecution(ctx context.Context, queries *sqlcgen.Queries, removed *v1.DeliveryChange,
	plan *v1.DeliveryPlan, contract string, at time.Time,
) error {
	head, err := epicHead(ctx, queries, removed.GetId())
	if err != nil {
		return err
	}
	if ShippedPhase(head.Phase) || IsClosedPhase(head.Phase) {
		return nil
	}
	if head.Paused != 0 {
		return fmt.Errorf("change %s is paused; retain it or explicitly close it before replacing it", head.ID)
	}
	steps, err := queries.ListOpenEpicSteps(ctx, head.ID)
	if err != nil {
		return fmt.Errorf("read active steps of change %s: %w", head.ID, err)
	}
	if len(steps) != 0 || head.Phase == PhaseReleasing {
		return fmt.Errorf("change %s has work in flight; stop it before replacing it", head.ID)
	}
	by := replacementFor(removed, plan, contract)
	if _, err = closeEpicIn(ctx, queries, head.ID, kindSuperseded, by, CloserPlanner, at); err != nil {
		return err
	}
	_, err = appendEpicAction(ctx, queries, head.ID, ActionClose, Maker{By: MakerOrreryd}, "", "", at)
	return err
}

// A split or withdrawn requirement need not have a single successor. In that
// case point to the replacing Plan rather than inventing one Change as its heir.
func replacementFor(removed *v1.DeliveryChange, plan *v1.DeliveryPlan, contract string) string {
	var successors []string
	for _, change := range plan.GetChanges() {
		if slices.ContainsFunc(change.GetOwns(), func(id string) bool {
			return slices.Contains(removed.GetOwns(), id) || slices.Contains(removed.GetContributes(), id)
		}) {
			successors = append(successors, change.GetId())
		}
	}
	if len(successors) == 1 {
		return successors[0]
	}
	return fmt.Sprintf("%s plan %d", contract, plan.GetRevision())
}

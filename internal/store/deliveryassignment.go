package store

import (
	"context"
	"fmt"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// startExecutionWork gives a new execution its first work. A Director's
// assignment becomes T1, whose turn 0 says no planner wrote it. Any other
// Change asks for planning.
func startExecutionWork(ctx context.Context, queries *sqlcgen.Queries, row ChangeRow, change *v1.DeliveryChange) error {
	spec, err := DeliverySpecification(change)
	if err != nil {
		return err
	}
	if spec.GetAssignment() == nil {
		return insertTrigger(ctx, queries, row.ID, createdTriggerID, createdTriggerCause, row.Created)
	}
	if err = CheckAssignment(spec); err != nil {
		return fmt.Errorf("change %s: %w", row.ID, err)
	}
	tasks := []EpicTaskInput{assignmentTask(row, spec.GetAssignment())}
	if err = insertTasks(ctx, queries, row.ID, 0, tasks, taskFanOut{}, row.Created); err != nil {
		return fmt.Errorf("assign change %s: %w", row.ID, err)
	}
	return nil
}

// assignmentTask is the whole Change as one task. It never quotes the base,
// which moves when a held Change starts.
func assignmentTask(row ChangeRow, a *enginev1.EngineerAssignment) EpicTaskInput {
	task := EpicTaskInput{
		Title: row.Title, Deliverable: row.Intent + "\n" + row.Approach,
		Writer: a.GetWriter(), WriterReason: a.GetWriterReason(), Files: a.GetFiles(), TestChanges: a.GetTestChanges(),
		Gate: a.GetGate(),
	}
	if candidate := a.GetCandidate(); candidate != "" {
		task.Deliverable += "\nOffered commit " + candidate + " against this Change's base. Inspect this work. " +
			"Fast-forward your private branch to it with git merge --ff-only before any corrections. " +
			"Return the unchanged commit if sound. Report any blockage. The baseline is a reconstructed comparison."
	}
	for i, requirement := range row.Requirements {
		task.Requirements = append(task.Requirements, requirement.ID)
		if i == 0 {
			task.Evidence = requirement.Item
		} else {
			task.AdditionalEvidence = append(task.AdditionalEvidence, requirement.Item)
		}
	}
	for _, item := range a.GetAdditionalEvidence() {
		task.AdditionalEvidence = append(task.AdditionalEvidence, EvidenceItemOf(item))
	}
	return task
}

// refreshHeldAssignment gives a held Change's T1 the evidence a revision just
// agreed. The task has not started, so nothing was observed under the old items.
func refreshHeldAssignment(ctx context.Context, db sqlcgen.DBTX, change *v1.DeliveryChange) error {
	spec, err := DeliverySpecification(change)
	if err != nil || spec.GetAssignment() == nil {
		return err
	}
	row, err := readEpic(ctx, sqlcgen.New(db), change.GetId())
	if err != nil {
		return err
	}
	task := assignmentTask(row, spec.GetAssignment())
	item, err := encodeItem(task.Evidence)
	if err != nil {
		return err
	}
	proofs, err := encodeList(task.AdditionalEvidence)
	if err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `UPDATE epic_tasks SET evidence=$1,additional_evidence=$2
 WHERE epic=$3 AND seq=1 AND turn=0`, item, proofs, row.ID); err != nil {
		return fmt.Errorf("revise the assignment of held change %s: %w", row.ID, err)
	}
	return nil
}

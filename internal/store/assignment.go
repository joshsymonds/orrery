package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// DirectAssignment identifies the task issued by acceptance. Planner turns
// start at one, including the first recovery after a direct assignment.
func (task ChangeTask) DirectAssignment() bool {
	return task.Seq == 1 && task.Turn == 0
}

// DirectAssignment reports whether acceptance created the first task.
func (row ChangeRow) DirectAssignment() bool {
	return len(row.Tasks) != 0 && row.Tasks[0].DirectAssignment()
}

// Commissioned includes assignments recorded by earlier controllers as turns.
func (row ChangeRow) Commissioned() bool {
	return row.DirectAssignment() || slices.ContainsFunc(row.Turns, EpicTurn.Assigned)
}

// PlanOutcomeAssigned identifies a historical assignment with no planning step.
const PlanOutcomeAssigned = "assigned"

// Assigned reports a successful direct commission, which never has a model step.
func (turn EpicTurn) Assigned() bool {
	return turn.Seq == 1 && turn.State == turnSucceeded && turn.Step == "" && turn.Outcome == PlanOutcomeAssigned
}

var assignmentCommit = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// CheckAssignment refuses a Change's assignment for every fault its text alone
// shows. A specification with no assignment passes. Roles, gates and commits
// are resolved where the execution is prepared.
func CheckAssignment(spec *enginev1.EpicContract) error {
	a := spec.GetAssignment()
	if a == nil {
		return nil
	}
	var refusals []error
	refuse := func(format string, args ...any) { refusals = append(refusals, fmt.Errorf(format, args...)) }
	for _, field := range []struct{ name, value string }{
		{"writer", a.GetWriter()},
		{"writer_reason", a.GetWriterReason()},
		{"gate", a.GetGate()},
	} {
		if strings.TrimSpace(field.value) == "" {
			refuse("assignment.%s: empty", field.name)
		}
	}
	if len(a.GetFiles()) == 0 {
		refuse("assignment.files: no files")
	}
	for _, line := range evidence.PathLines("files", a.GetFiles()) {
		refuse("assignment.%s", line)
	}
	for i, file := range a.GetTestChanges() {
		if !slices.Contains(a.GetFiles(), file) {
			refuse("assignment.test_changes[%d]: not one of the assignment's files", i)
		}
	}
	if candidate := a.GetCandidate(); candidate != "" && !assignmentCommit.MatchString(candidate) {
		refuse("assignment.candidate: give the full lowercase commit id")
	}
	checkAssignmentEvidence(spec, refuse)
	return errors.Join(refusals...)
}

func checkAssignmentEvidence(spec *enginev1.EpicContract, refuse func(string, ...any)) {
	if len(spec.GetRequirements()) == 0 {
		refuse("requirements: an assignment needs at least one with evidence")
	}
	for field, item := range AssignmentItems(spec) {
		for _, line := range evidence.CheckTask(EvidenceItemOf(item)) {
			refuse("%s.%s", field, line)
		}
	}
	// CheckTask allows both of these on a task, but here neither would ever be observed.
	for i, item := range spec.GetAssignment().GetAdditionalEvidence() {
		if item.GetKind() == string(evidence.KindClosure) {
			refuse("assignment.additional_evidence[%d].kind: closure must stand alone in a correction round", i)
		}
		if item.GetAfterRelease() {
			refuse(
				"assignment.additional_evidence[%d].after_release: only a Requirement's item is read after release",
				i,
			)
		}
	}
}

// AssignmentItems yields every proof of an assigned Change with its field name:
// each Requirement's item, then the assignment's additional evidence.
func AssignmentItems(spec *enginev1.EpicContract) iter.Seq2[string, *enginev1.EvidenceItem] {
	return func(yield func(string, *enginev1.EvidenceItem) bool) {
		for i, requirement := range spec.GetRequirements() {
			if !yield(fmt.Sprintf("requirements[%d].item", i), requirement.GetItem()) {
				return
			}
		}
		for i, item := range spec.GetAssignment().GetAdditionalEvidence() {
			if !yield(fmt.Sprintf("assignment.additional_evidence[%d]", i), item) {
				return
			}
		}
	}
}

// ErrNoAssignment distinguishes Changes needing planning from a failed read.
var ErrNoAssignment = errors.New("no active Director assignment")

// Assignment reads only the current accepted Change specification. A proposal
// has no execution, so it cannot commission work. A superseded revision cannot
// supply an assignment. A later plan or agreement revision must retain a
// started Change's assignment or use a new id (executionRevision.project).
func (s *Store) Assignment(ctx context.Context, change string) (*enginev1.EngineerAssignment, error) {
	var body string
	err := s.read.QueryRowContext(ctx, `SELECT c.value FROM delivery_changes d
 JOIN delivery_plans p ON p.contract=d.contract AND p.revision=d.revision
 JOIN epics e ON e.id=d.change_id
 JOIN LATERAL json_array_elements(orrery_internal.project_json(p.body)->'changes') c ON c.value->>'id'=d.change_id
 WHERE d.change_id=$1 AND d.revision=(SELECT MAX(revision) FROM delivery_plans WHERE contract=d.contract)`, change).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoAssignment
	}
	if err != nil {
		return nil, fmt.Errorf("read assignment for %s: %w", change, err)
	}
	var c v1.DeliveryChange
	if err = protojson.Unmarshal([]byte(body), &c); err != nil {
		return nil, fmt.Errorf("read assigned change %s: %w", change, err)
	}
	spec, err := DeliverySpecification(&c)
	if err != nil {
		return nil, err
	}
	if spec.GetAssignment() == nil {
		return nil, ErrNoAssignment
	}
	return spec.GetAssignment(), nil
}

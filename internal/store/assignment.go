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
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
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
	checkAssignmentFiles(a, refuse)
	if candidate := a.GetCandidate(); candidate != "" && !assignmentCommit.MatchString(candidate) {
		refuse("assignment.candidate: give the full lowercase commit id")
	}
	checkAssignmentEvidence(spec, refuse)
	return errors.Join(refusals...)
}

// checkAssignmentFiles lets an assignment leave its files to the Engineer, who
// declares each discovered edit on return. The Director still names every
// protected test the Engineer may change. An offered commit has no return to
// declare files in, so its assignment lists them.
func checkAssignmentFiles(a *enginev1.EngineerAssignment, refuse func(string, ...any)) {
	files, tests := a.GetFiles(), a.GetTestChanges()
	if len(files) != 0 {
		for _, line := range evidence.PathLines("files", files) {
			refuse("assignment.%s", line)
		}
		for i, file := range tests {
			if !slices.Contains(files, file) {
				refuse("assignment.test_changes[%d]: not one of the assignment's files", i)
			}
		}
		return
	}
	switch {
	case a.GetCandidate() != "":
		refuse("assignment.files: an offered commit needs the files it may change")
	case len(tests) == 0:
		refuse(
			"assignment.files: no files; to leave them to the Engineer, name the tests it may change in test_changes",
		)
	}
	for _, line := range evidence.PathLines("test_changes", tests) {
		refuse("assignment.%s", line)
	}
}

// assignmentFiles are the paths the task owns when it starts. Without listed
// files these are the granted tests, since a writer needs at least one.
func assignmentFiles(a *enginev1.EngineerAssignment) []string {
	if files := a.GetFiles(); len(files) != 0 {
		return files
	}
	return a.GetTestChanges()
}

func checkAssignmentEvidence(spec *enginev1.EpicContract, refuse func(string, ...any)) {
	if len(spec.GetRequirements()) == 0 {
		refuse("requirements: an assignment needs at least one with evidence")
	}
	for field, item := range AssignmentItems(spec) {
		if item.GetKind() == string(evidence.KindClosure) {
			refuse("%s.kind: closure must stand alone in a correction round", field)
		}
		for _, line := range evidence.CheckTask(EvidenceItemOf(item)) {
			refuse("%s.%s", field, line)
		}
	}
	// Only a Requirement can carry an observation past publication.
	for i, item := range spec.GetAssignment().GetAdditionalEvidence() {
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

// assignmentTask is the whole Change as one task. It never quotes the base,
// which moves when a held Change starts.
func assignmentTask(row ChangeRow, a *enginev1.EngineerAssignment) EpicTaskInput {
	task := EpicTaskInput{
		Title: row.Title, Deliverable: row.Intent + "\n" + row.Approach,
		Writer: a.GetWriter(), WriterReason: a.GetWriterReason(),
		Files: assignmentFiles(a), TestChanges: a.GetTestChanges(), Gate: a.GetGate(),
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

// refreshUnstartedAssignment keeps an unstarted T1 on the latest agreement,
// including during a pause. A build fixes the original inputs for recovery.
func refreshUnstartedAssignment(
	ctx context.Context,
	db sqlcgen.DBTX,
	id string,
	assignment *enginev1.EngineerAssignment,
) error {
	stored, err := sqlcgen.New(db).ListEpicRequirements(ctx, id)
	if err != nil {
		return fmt.Errorf("read assignment requirements of %s: %w", id, err)
	}
	requirements, err := convertInOrder(stored, requirementOf)
	if err != nil {
		return err
	}
	task := assignmentTask(ChangeRow{Requirements: requirements}, assignment)
	item, err := encodeItem(task.Evidence)
	if err != nil {
		return err
	}
	proofs, err := encodeList(task.AdditionalEvidence)
	if err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `UPDATE epic_tasks SET evidence=$1,additional_evidence=$2
 WHERE epic=$3 AND seq=1 AND turn=0 AND generation=0 AND status='open' AND stage=''
 AND NOT EXISTS (SELECT 1 FROM epic_node_runs WHERE epic=$3 AND kind='build' AND task=1)`, item, proofs, id); err != nil {
		return fmt.Errorf("revise the assignment of change %s: %w", id, err)
	}
	return nil
}

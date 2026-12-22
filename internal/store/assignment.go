package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// PlanOutcomeAssigned records a Director assignment with no planning step.
const PlanOutcomeAssigned = "assigned"

func (turn EpicTurn) Assigned() bool {
	return turn.Seq == 1 && turn.State == "succeeded" && turn.Step == "" && turn.Outcome == PlanOutcomeAssigned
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
	for _, line := range assignmentFileLines(a.GetFiles()) {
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
	if len(spec.GetRequirements()) == 0 {
		refuse("requirements: an assignment needs at least one with evidence")
	}
	for i, requirement := range spec.GetRequirements() {
		for _, line := range evidence.CheckTask(EvidenceItemOf(requirement.GetItem())) {
			refuse("requirements[%d].item.%s", i, line)
		}
	}
	return errors.Join(refusals...)
}

// assignmentFileLines applies evidence's repository path rules to files. Those
// rules are exposed only through an item, so the files are checked as supplied
// ones in an item that is otherwise well formed.
func assignmentFileLines(files []string) []string {
	if len(files) == 0 {
		return []string{"files: no files"}
	}
	lines := evidence.CheckTask(evidence.Item{
		Kind: evidence.KindSupplied, Supplied: files, Conclusion: "owned", Judge: "engine",
	})
	for i, line := range lines {
		lines[i] = "files" + strings.TrimPrefix(line, "supplied")
	}
	return lines
}

// Assignment reads only the current accepted Change specification. A proposal
// has no execution, so it cannot commission work. A superseded revision cannot
// supply an assignment. A later plan or agreement revision must retain a
// started Change's assignment or use a new id (executionRevision.project).
func (s *Store) Assignment(ctx context.Context, change string) (*enginev1.EngineerAssignment, error) {
	var body string
	err := s.read.QueryRowContext(ctx, `SELECT p.body FROM delivery_changes d
 JOIN delivery_plans p ON p.contract=d.contract AND p.revision=d.revision
 JOIN epics e ON e.id=d.change_id
 WHERE d.change_id=$1 AND d.revision=(SELECT MAX(revision) FROM delivery_plans WHERE contract=d.contract)`, change).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read assignment for %s: %w", change, err)
	}
	var plan v1.DeliveryPlan
	if err = protojson.Unmarshal([]byte(body), &plan); err != nil {
		return nil, fmt.Errorf("read assignment plan: %w", err)
	}
	for _, c := range plan.GetChanges() {
		if c.GetId() == change {
			spec, decodeErr := DeliverySpecification(c)
			if decodeErr != nil {
				return nil, decodeErr
			}
			return spec.GetAssignment(), nil
		}
	}
	return nil, fmt.Errorf("change %s missing from its accepted plan", change)
}

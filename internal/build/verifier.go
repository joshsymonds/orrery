package build

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

// Subject is what a verifier step checks a finding of: the epic, its task at task stage and nil at epic stage, and the
// base and revision the change spans.
type Subject struct {
	Epic           store.ChangeRow
	Task           *store.ChangeTask
	Base, Revision string
}

// VerifierStart returns the start of the verifier step id that checks finding of subject, under agent: a read-only step
// at the subject's revision in the epic's repository, with the verifier schema and its return check. runs are the test
// runs the reviewer that raised the finding asked for, the node checks of its step, which the prompt carries. The step
// carries the epic's label, and its task's label when the subject is a task. Its purpose names the finding and the
// review it belongs to: the task's review when the subject is a task, the epic's review otherwise.
func VerifierStart(
	subject Subject,
	finding store.TaskFinding,
	runs []store.NodeCheck,
	id, agent string,
) enginehost.StepStart {
	epic := subject.Epic
	start := enginehost.StepStart{
		ID:          id,
		Agent:       agent,
		ReadOnly:    true,
		Workspace:   epic.Repository,
		Revision:    subject.Revision,
		Schema:      VerifierSchema,
		ReturnCheck: VerifierCheck,
		DoneValue:   "done",
		Epic:        epic.ID,
		Role:        "task-verifier",
	}
	if subject.Task == nil {
		start.Prompt = epicVerifierPrompt(epic, subject.Base, subject.Revision, finding, runs)
		start.Purpose = fmt.Sprintf("Verify finding %s of epic %s's review.", finding.ID, epic.ID)
	} else {
		start.Prompt = VerifierPrompt(epic, *subject.Task, subject.Base, subject.Revision, finding, runs)
		start.Task = taskLabel(subject.Task.Seq)
		start.Purpose = fmt.Sprintf("Verify finding %s of %s's review.", finding.ID, start.Task)
	}
	return start
}

// VerifierCommon is the text the finding verifier and the closure verifier roles share: the Freeze, Evidence and Return
// sections and the undetermined result line. It is embedded from verifier_common.md, and each role's text ends with it.
//
//go:embed verifier_common.md
var VerifierCommon string

// verifierOwn is the text of the finding verifier role that only it has: its title and intro, how it decides, and its
// confirmed and dropped results.
//
//go:embed verifier.md
var verifierOwn string

// VerifierRole returns the role text of a verifier step: the read-only role that confirms or drops one finding a review
// raised. It is verifier.md's own text followed by VerifierCommon.
func VerifierRole() string {
	return verifierOwn + VerifierCommon
}

// requirementsHeading opens the Requirements block of a verifier prompt.
const requirementsHeading = "Requirements:"

// VerifierSchema is the schema a verifier step's return must match: its status and one result per finding.
const VerifierSchema = `{
  "title": "Verifier return",
  "type": "object",
  "additionalProperties": false,
  "required": ["status", "result", "evidence"],
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "result": {"type": "string", "enum": ["confirmed", "dropped", "undetermined"]},
    "evidence": {"type": "string"}
  }
}`

// Match the exact schema retained by steps started before single finding returns.
const wrappedVerifierSchema = `{
  "title": "Verifier return",
  "type": "object",
  "additionalProperties": false,
  "required": ["status", "results"],
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "results": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["id", "evidence", "result"],
        "properties": {
          "id": {"type": "string"},
          "evidence": {"type": "string"},
          "result": {"type": "string", "enum": ["confirmed", "dropped", "undetermined"]}
        }
      }
    }
  }
}`

// VerifierPrompt renders the prompt of a verifier step for one finding of task T<seq> of epic: the role, the task, the
// lines naming its spec version when it is past version 1 (taskspec.Lines), its Deliverable, the files its implementer
// declared beyond its owned files with each reason, when it declared any, the gate-needed changes its implementer
// declared under the heading that says when each is in scope, its Requirements, the range the change spans
// from base to revision, the finding with its citation, location, evidence and verify-by step, and runs, the test runs
// the reviewer asked for.
func VerifierPrompt(
	epic store.ChangeRow,
	task store.ChangeTask,
	base, revision string,
	finding store.TaskFinding,
	runs []store.NodeCheck,
) string {
	body := slices.Concat(
		[]string{
			fmt.Sprintf("Task T%d of epic %s (%s): %s", task.Seq, epic.ID, epic.Title, task.Title),
		},
		taskspec.Lines(task),
		[]string{
			"Deliverable: " + task.Deliverable,
		},
		[]string{ownedFilesHeading},
		bullets(task.Files),
		[]string{"Test changes:"},
		bullets(task.TestChanges),
		declaredFilesLines(task.DeclaredFiles),
		[]string{reviewDeclaredHeading},
		bullets(GateChangeItems(task.GateChanges)),
		[]string{requirementsHeading},
		requirementLines(epic.Requirements, task.Requirements),
		reviewScopeLines(epic),
		findingLines(base, revision, finding, runs),
	)
	return VerifierRole() + "\n" + strings.Join(body, "\n")
}

// epicVerifierPrompt renders the prompt of a verifier step for one finding of epic: the role, the epic and every
// Requirement it declares, the gate-needed changes its tasks declared under the heading that says when each is in
// scope, the range the change spans from base to revision, the finding, and runs, the test runs the reviewer asked for.
func epicVerifierPrompt(
	epic store.ChangeRow, base, revision string, finding store.TaskFinding, runs []store.NodeCheck,
) string {
	ids := make([]string, len(epic.Requirements))
	for i, requirement := range epic.Requirements {
		ids[i] = requirement.ID
	}
	body := slices.Concat(
		[]string{
			fmt.Sprintf("Epic %s (%s)", epic.ID, epic.Title),
			requirementsHeading,
		},
		requirementLines(epic.Requirements, ids),
		reviewScopeLines(epic),
		[]string{EpicDeclaredHeading},
		bullets(EpicGateChangeItems(epic.Tasks)),
		findingLines(base, revision, finding, runs),
	)
	return VerifierRole() + "\n" + strings.Join(body, "\n")
}

// reviewScopeLines carries the owner's terms independently of the writer's
// declarations. A planner or controller record cannot authorize a departure.
func reviewScopeLines(epic store.ChangeRow) []string {
	var lines []string
	if len(epic.Exclusions) != 0 {
		lines = append(lines, "Must Not Ship:")
		lines = append(lines, bullets(epic.Exclusions)...)
	}
	for _, d := range epic.Decisions {
		if d.Maker.By == store.MakerOwner {
			lines = append(lines, "Owner "+d.ID+": "+d.Text)
		}
	}
	return lines
}

// testRunsHeading opens the test runs a finding's verifier prompt carries when the reviewer that raised it asked for
// any.
const testRunsHeading = "Test runs the reviewer asked for, which it judged with:"

// findingLines renders the range the change spans from base to revision, the finding with its citation, location,
// evidence and verify-by step, the test runs the reviewer asked for under their heading when there are any
// (enginehost.GateRunLines), and the closing instruction to return one result for it.
func findingLines(base, revision string, finding store.TaskFinding, runs []store.NodeCheck) []string {
	var testRuns []string
	if len(runs) > 0 {
		testRuns = append([]string{testRunsHeading}, enginehost.GateRunLines(runs)...)
	}
	return slices.Concat(
		[]string{
			fmt.Sprintf("The change is %s..%s; this worktree is checked out at %s.", base, revision, revision),
			"Finding " + finding.ID + ": " + finding.Claim,
			"Citation: " + finding.Citation,
			"Location: " + finding.Location,
			"Evidence: " + finding.Evidence,
			"Verify by: " + finding.VerifyBy,
		},
		testRuns,
		[]string{"Return exactly one result, for " + finding.ID + "."},
	)
}

// VerifierCheck checks a schema-valid decision on the step's assigned finding.
// The closed schema fixes the result vocabulary and excludes target IDs.
func VerifierCheck(_ context.Context, value json.RawMessage) []string {
	var ret struct {
		Status   string `json:"status"`
		Result   string `json:"result"`
		Evidence string `json:"evidence"`
	}
	if err := json.Unmarshal(value, &ret); err != nil {
		return []string{"verifier return: " + err.Error()}
	}
	if strings.TrimSpace(ret.Evidence) == "" {
		return []string{"evidence: cite your evidence or name what is missing and why"}
	}
	if ret.Status == statusBlocked && ret.Result != "undetermined" {
		return []string{"result: a blocked check is undetermined"}
	}
	return nil
}

// WrappedVerifierCheck restores the single-entry constraint of in-flight finding and closure steps.
func WrappedVerifierCheck(_ context.Context, value json.RawMessage) []string {
	var ret struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(value, &ret); err != nil {
		return []string{"verifier return: " + err.Error()}
	}
	if len(ret.Results) != 1 {
		return []string{fmt.Sprintf("results: want exactly one result, got %d", len(ret.Results))}
	}
	return nil
}

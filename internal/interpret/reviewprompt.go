package interpret

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// closureOwn is the text of the closure verifier role that only it has: its title and intro, how it closes, and its
// closed and open results.
//
//go:embed closure.md
var closureOwn string

// closureRole returns the role text of a closure verifier step: the read-only role that decides whether one confirmed
// finding still holds at the corrected revision. It is closure.md's own text followed by build.VerifierCommon.
func closureRole() string {
	return closureOwn + build.VerifierCommon
}

// closureResultUndetermined is the closure result a verifier gives when the evidence at its revision cannot decide the
// finding.
const closureResultUndetermined = "undetermined"

// ClosureSchema is the schema a closure verifier step's return must match: its status and one result for the finding,
// closed, open or undetermined.
const ClosureSchema = `{
  "title": "Closure return",
  "type": "object",
  "additionalProperties": false,
  "required": ["status", "result", "evidence"],
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "result": {"type": "string", "enum": ["closed", "open", "undetermined"]},
    "evidence": {"type": "string"}
  }
}`

// Match the exact schema retained by steps started before single finding returns.
const wrappedClosureSchema = `{
  "title": "Closure return",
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
          "result": {"type": "string", "enum": ["closed", "open", "undetermined"]}
        }
      }
    }
  }
}`

// epicVerifierStart returns the start of the epic-stage verifier step id for finding, a ledger finding of the review of
// epic over base..frozen. It is the start build.VerifierStart gives for the epic subject, with finding converted to the
// store.TaskFinding the verifier checks, its ID the ledger id, and runs, the test runs of the step of the reviewer that
// raised it, which its prompt carries.
func epicVerifierStart(
	epic store.ChangeRow, base, frozen string, finding store.LedgerFinding, runs []store.NodeCheck, id, agent string,
) enginehost.StepStart {
	start := build.VerifierStart(
		build.Subject{Epic: epic, Base: base, Revision: frozen},
		store.TaskFinding{
			Position: finding.Position, ID: finding.ID, Claim: finding.Claim, Citation: finding.Citation,
			Location: finding.Location, Evidence: finding.Evidence, VerifyBy: finding.VerifyBy,
			Step: finding.Step, Result: finding.Result, Reason: finding.Reason, Unverified: finding.Unverified,
		},
		runs, id, agent,
	)
	start.Purpose = fmt.Sprintf("Verify finding %s of %s's review.", finding.ID, build.Slug(epic.ID))
	return start
}

// closureStart returns the start of the closure verifier step id for finding, a confirmed ledger finding, at revision,
// the corrected revision the closure round runs at. The step runs agent read-only at revision, with the closure schema
// and its return check. Its Task label is set by the caller. slowdowns are the recorded durations a cost ruling's
// closure reads at revision (closurePrompt); a finding of another reviewer takes none.
func closureStart(
	epic store.ChangeRow, frozen, revision string, finding store.LedgerFinding, id, agent string,
	slowdowns ...runcost.Slowdown,
) enginehost.StepStart {
	return enginehost.StepStart{
		ID:          id,
		ReadOnly:    true,
		Workspace:   epic.Repository,
		Revision:    revision,
		Agent:       agent,
		Schema:      ClosureSchema,
		Prompt:      closurePrompt(epic, frozen, revision, finding, slowdowns),
		ReturnCheck: closureCheck,
		DoneValue:   "done",
		Epic:        epic.ID,
		Role:        "closure-verifier",
		Purpose:     fmt.Sprintf("Check finding %s is closed.", finding.ID),
	}
}

// closurePrompt renders the prompt of the closure verifier for finding of epic: the role, the range the change spans
// from frozen to revision, the decisions of epic as planner.DecisionsSummary gives them with no turn's, the finding
// with its claim, citation, location, evidence, verify-by step and the confirmation that stood at the freeze, each
// earlier round whose closure left the finding undetermined (closureUndeterminedLines), and, for a cost ruling, the
// durations at revision (closureDurationLines).
func closurePrompt(
	epic store.ChangeRow, frozen, revision string, finding store.LedgerFinding, slowdowns []runcost.Slowdown,
) string {
	decisions := planner.DecisionsSummary(epic, 0, "")
	if len(decisions) == 0 {
		decisions = []string{"- none"}
	}
	var exclusions []string
	if len(epic.Exclusions) != 0 {
		exclusions = append([]string{mustNotShipHeading}, epicStageBullets(epic.Exclusions)...)
	}
	body := slices.Concat(
		[]string{fmt.Sprintf("The change is %s..%s; this worktree is checked out at %s.", frozen, revision, revision)},
		exclusions,
		[]string{"Recorded decisions by maker:"},
		decisions,
		[]string{
			"Finding " + finding.ID + ": " + finding.Claim,
			"Citation: " + finding.Citation,
			"Location: " + finding.Location,
			"Evidence: " + finding.Evidence,
			"Verify by: " + finding.VerifyBy,
			"Confirmation: " + finding.Reason,
		},
		closureUndeterminedLines(finding),
		closureDurationLines(finding, revision, slowdowns),
		[]string{"Return exactly one result, for " + finding.ID + "."},
	)
	return closureRole() + "\n" + strings.Join(body, "\n")
}

// closureUndeterminedLines returns the lines that name the earlier closures that left finding undetermined, in the
// order the finding holds them: a heading line, then `- round <n> (step <id>): <reason>` for each, with no ` (step
// <id>)` when the closure names no step. A finding no closure left undetermined gives none.
func closureUndeterminedLines(finding store.LedgerFinding) []string {
	var lines []string
	for _, closure := range finding.Closures {
		if closure.Result != closureResultUndetermined {
			continue
		}
		step := ""
		if closure.Step != "" {
			step = " (step " + closure.Step + ")"
		}
		lines = append(lines, fmt.Sprintf("- round %d%s: %s", closure.Round, step, closure.Reason))
	}
	if len(lines) == 0 {
		return nil
	}
	return append([]string{"Earlier closure rounds left this finding undetermined:"}, lines...)
}

// closureDurationLines returns the lines that give a cost ruling's closure the durations its gate and tests have at
// revision: a heading line, then one line per slowdown (costDurationLine), or the line that no slowdown is listed. A
// finding of another reviewer gives none.
func closureDurationLines(finding store.LedgerFinding, revision string, slowdowns []runcost.Slowdown) []string {
	if finding.Reviewer != runcost.ReviewerName {
		return nil
	}
	if len(slowdowns) == 0 {
		return []string{"no slowdown is listed at " + revision}
	}
	lines := []string{"Recorded durations at " + revision + ":"}
	for _, slowdown := range slowdowns {
		lines = append(lines, costDurationLine(slowdown))
	}
	return lines
}

// costDurationLine returns the line that gives one slowdown to a closure: what it measures, its candidate seconds, its
// history mean and deviation, and the seconds it adds.
func costDurationLine(slowdown runcost.Slowdown) string {
	name := "gate " + slowdown.Gate
	if slowdown.Test != "" {
		name = fmt.Sprintf("test %s in %s, run by gate %s", slowdown.Test, slowdown.Package, slowdown.Gate)
	}
	return fmt.Sprintf("- %s: candidate %s s, history mean %s s, deviation %s s, seconds added %s s",
		name, costSeconds(slowdown.Candidate.Duration), costSeconds(slowdown.Mean),
		costSeconds(slowdown.Deviation), costSeconds(slowdown.Added))
}

// closureCheck shares the finding verifier's evidence and blocked checks after ClosureSchema.
func closureCheck(ctx context.Context, value json.RawMessage) []string {
	return build.VerifierCheck(ctx, value)
}

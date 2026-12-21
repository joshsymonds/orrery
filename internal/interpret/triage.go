package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// roleTriage is the role a gate triage runs under, read from the machine's role file. A role file with no triage role
// runs it under the judge role, the read-only agent that judges a release.
const roleTriage = "triage"

// TriageSchema is the schema a gate triage returns: its status, its verdict, the evidence it quotes for an environment
// or flake verdict, the failing line it cites for a change, its reason, and optionally the open ledger item the failure
// is or the identity of the failure. The kind enum is store.FailureKinds, other for a failure no other kind fits, and
// offers no empty kind, since an identity with no kind is not kept.
const TriageSchema = triageHeader + triageRequired + triageFields +
	triageIdentityField + triagePackageRule + triageIdentityDetails + triageEnd

// Step triage records a gate signature and may select an open item. It never files a new identity.
const stepTriageSchema = triageHeader + triageRequired + triageFields + triageEnd

// Earlier steps used the same required fields on both verdict branches.
const unscopedTriageSchema = triageHeader + `  "required": ["status", "verdict", "evidence", "citation", "reason"],
` + triageFields + triageIdentityField + "Empty when it names none." + triageIdentityDetails + triageEnd

const triageRequired = `  "required": ["status", "verdict", "reason"],
`

const triageHeader = `{
  "title": "Gate triage return",
  "type": "object",
  "additionalProperties": false,
`

const triageFields = `  "properties": {
    "status": {"type": "string", "enum": ["done"]},
    "verdict": {"type": "string", "enum": ["environment", "flake", "change"]},
    "evidence": {
      "type": "string",
      "description": "For environment or flake, the lines of the output tails or key lines that show it, copied exactly."
    },
    "citation": {
      "type": "string",
      "description": "For change, the failing test or lint line copied exactly from the tails or key lines; empty if none."
    },
    "reason": {"type": "string", "description": "Why, in one or two sentences."},
    "item": {
      "type": "integer",
      "description": "The id of the open ledger item of the repository this failure is, whether the Open ledger items section lists it or the failure_list search found it. Leave out when it is none of them."
    }`

const triageIdentityField = `,
    "identity": {
      "type": "object",
      "additionalProperties": false,
      "required": ["package", "test", "file", "kind", "description"],
      "description": "The identity of this failure when it is none of the open ledger items. Leave out when you name none.",
      "properties": {
        "package": {
          "type": "string",
          "description": "The package the failure is in, as the output's failure lines print it, such as github.com/x/y. `

const triagePackageRule = "Omit identity if no package is named."

const triageIdentityDetails = `"
        },
        "test": {
          "type": "string",
          "description": "The test the failure is in, as the output prints it, such as TestFoo or TestFoo/case. A subtest may be named by itself. Empty when it is in no test."
        },
        "file": {
          "type": "string",
          "description": "The file the failure names, as the output prints it, such as foo_test.go. Empty when it names none."
        },
        "kind": {
          "type": "string",
          "enum": ["assertion", "hang", "panic", "build", "lint", "cleanup", "environment", "cost", "clock", "other"],
          "description": "The kind of the failure: assertion, hang, panic, build, lint, cleanup, environment, cost, clock, or other when no other kind fits."
        },
        "description": {"type": "string", "description": "What the failure said, in a line or two."}
      }
    }`

const triageEnd = `
  }
}`

// triage carries out one ActTriage action of a gate, command or integrate run, as the first of its items says: the
// start of the triage step of a check that ran and failed, or the record of its triage once that step has ended.
func (r *Runner) triage(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	switch act.Items[0] {
	case kinds.TriageStart:
		return r.startTriage(ctx, epic, act, at)
	case kinds.TriageRecord:
		return r.recordTriage(ctx, epic, act, at)
	default:
		return fmt.Errorf("triage work %s is not one the executor carries out", act.Items[0])
	}
}

// startTriage starts the triage step act names: a read-only step under the role file's triage agent, or its judge agent
// when it names no triage agent, at the triaged check's revision in the epic's repository, labeled with the run's path
// so the run's rows read it. Its prompt states the facts of the failure (triageFacts), and its return check is
// kinds.TriageFailures, so a quote the check's output does not hold is sent back to be fixed. A role that does not
// resolve, and a start refused for good, would be refused the same way on every later try, so nothing can judge the
// failure: the triage is recorded change at once with why, the check fails as it would with no triage, and the planner
// reads why. Any other start error is recorded (recordTriageStart) and returned: the start is tried again on a later pass,
// and once it fails the same way again with the epic unchanged, the walk starts nothing and the stall check judges the
// epic, so the planner reads the failure.
func (r *Runner) startTriage(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if r.steps == nil {
		return missingService("steps")
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	check, found := checkOf(flow.Checks, act.IDs[1])
	if !found {
		return fmt.Errorf("check %s of epic %s is not stored", act.IDs[1], epic.ID)
	}
	role, err := roles.GetOr(r.getenv, roleTriage, roleJudge)
	if err != nil {
		return r.refuseTriage(ctx, epic, act, "the triage did not start: "+err.Error(), at)
	}
	facts, err := r.triageFacts(ctx, epic, act, check, flow)
	if err != nil {
		return err
	}
	start := enginehost.StepStart{
		ID: act.IDs[0], Agent: role.Name, Prompt: triagePrompt(facts), Schema: TriageSchema, Workspace: epic.Repository,
		Revision: check.Revision, ReadOnly: true, Epic: epic.ID, Task: act.Path,
		Role:    "triage",
		Purpose: fmt.Sprintf("Triage the failed %s of %s.", facts.what(), build.Slug(epic.ID)),
		ReturnCheck: func(_ context.Context, value json.RawMessage) []string {
			return kinds.ScopedTriageFailures(check, value)
		},
	}
	if _, err = r.steps.Start(ctx, start); err != nil {
		if !refusedForGood(err) {
			if !errors.Is(err, store.ErrChangePaused) {
				r.recordTriageStart(ctx, epic.ID, act.Path, start.ID, err)
			}
			return fmt.Errorf("start triage %s: %w", start.ID, err)
		}
		r.clearTriageStart(epic.ID, start.ID)
		return r.refuseTriage(ctx, epic, act, "the triage did not start: "+err.Error(), at)
	}
	r.clearTriageStart(epic.ID, start.ID)
	return nil
}

// readoptTriageCheck returns the return check of row, a gate triage step re-adopted after a restart: kinds.TriageFailures
// against the check it triages, as startTriage gave it, so a quote that the check's tails and key lines do not hold is
// sent back as it is for a step that never restarted. The check is the one of the node run the row's Task label names
// whose triage step has the row's id (kinds.TriagedCheck), read from the row's epic. A check that cannot be found is an
// error.
func readoptTriageCheck(
	ctx context.Context,
	epics interface {
		EpicFlow(ctx context.Context, id string) (store.EpicFlow, error)
	},
	row store.StepRow,
) (func(context.Context, json.RawMessage) []string, error) {
	flow, err := epics.EpicFlow(ctx, row.Epic)
	if err != nil {
		return nil, fmt.Errorf("read epic %s: %w", row.Epic, err)
	}
	id, found := kinds.TriagedCheck(flowRows(flow), row.Task, row.ID)
	if !found {
		return nil, fmt.Errorf("triage step %s of epic %s triages no check of node run %s", row.ID, row.Epic, row.Task)
	}
	check, found := checkOf(flow.Checks, id)
	if !found || row.Revision != "" && row.Revision != check.Revision {
		return nil, fmt.Errorf("triage step %s does not match check %s at revision %s", row.ID, id, row.Revision)
	}
	return func(_ context.Context, value json.RawMessage) []string {
		if row.Schema == unscopedTriageSchema {
			return kinds.TriageFailures(check, value)
		}
		return kinds.ScopedTriageFailures(check, value)
	}, nil
}

// recordTriage records the triage act names once the try of its step that act names has ended, as kinds.JudgeTriage
// judges the step's row against the triaged check. Once stored, an environment or flake verdict is also recorded in
// the failure ledger, best-effort (recordTriageFailure).
func (r *Runner) recordTriage(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	row, err := r.taskStep(ctx, epic.ID, act.Path, act.IDs[0])
	if err != nil {
		return err
	}
	check, err := r.store.NodeCheck(ctx, act.IDs[1])
	if err != nil {
		return fmt.Errorf("read check %s of epic %s: %w", act.IDs[1], epic.ID, err)
	}
	triage := kinds.JudgeTriage(check, row)
	triage.Check, triage.Path, triage.Step = check.ID, act.Path, row.ID
	if storeErr := r.storeTriage(ctx, epic, triage, at); storeErr != nil {
		return storeErr
	}
	r.recordTriageFailure(ctx, epic, act, check, row, triage, at)
	return nil
}

// refuseTriage records the triage act names as change with reason, the triage whose step could never start. Its step is
// the id the step would have run under.
func (r *Runner) refuseTriage(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	reason string,
	at time.Time,
) error {
	return r.storeTriage(ctx, epic, store.GateTriage{
		Check: act.IDs[1], Path: act.Path, Step: act.IDs[0], Verdict: kinds.TriageChange, Reason: reason,
	}, at)
}

// storeTriage stores triage of epic, once.
func (r *Runner) storeTriage(ctx context.Context, epic store.ChangeRow, triage store.GateTriage, at time.Time) error {
	if err := r.store.RecordGateTriage(ctx, epic.ID, triage, at); err != nil {
		return fmt.Errorf("record triage of check %s of node %s: %w", triage.Check, triage.Path, err)
	}
	return nil
}

// checkOf returns the check with id among checks, and whether there is one.
func checkOf(checks []store.NodeCheck, id string) (store.NodeCheck, bool) {
	i := slices.IndexFunc(checks, func(check store.NodeCheck) bool { return check.ID == id })
	if i < 0 {
		return store.NodeCheck{}, false
	}
	return checks[i], true
}

package interpret

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepDone is the end of a step that returned done.
const stepDone = "done"

// StepGateStore reads what a failed step gate's triage states: the epic, the implementer step whose gate failed, whose
// start revision is the task's base, and the epic's failure ledger. *store.Store satisfies it.
type StepGateStore interface {
	ledgerStore
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
}

// StepGateSteps starts the triage step of a failed step gate and follows its end. *enginehost.Steps satisfies it.
type StepGateSteps interface {
	Start(ctx context.Context, start enginehost.StepStart) (string, error)
	Subscribe(ctx context.Context, ids []string) (*enginehost.StepSubscription, error)
}

// StepGateTriage rules on a failed gate of a writing step, as enginehost.StepGateTriage asks: it starts a read-only triage
// step of the gate and returns the verdict that step gives. The Steps the triage steps start through is configured with
// this triage, so the triage is built first and given its Steps afterwards (SetSteps).
type StepGateTriage struct {
	store  StepGateStore
	hosts  hostexec.Hosts
	getenv func(string) string
	steps  StepGateSteps
}

var _ enginehost.StepGateTriage = (*StepGateTriage)(nil)

// NewStepGateTriage returns a StepGateTriage that reads st, runs its git reads on hosts and reads the triage role from
// getenv's role file. It starts no step until SetSteps gives it the Steps.
func NewStepGateTriage(st StepGateStore, hosts hostexec.Hosts, getenv func(string) string) *StepGateTriage {
	return &StepGateTriage{store: st, hosts: hosts, getenv: getenv}
}

// SetSteps gives the triage the Steps its triage steps start through. It is called before the Steps runs a step.
func (t *StepGateTriage) SetSteps(steps StepGateSteps) {
	t.steps = steps
}

// TriageStepGate rules on failure, a failed gate of a writing step. The triage step is a read-only step at the failure's
// commit, under the triage role (roles.GetOr), labeled with the failure's task. Its prompt states the facts of the
// failure (triagePrompt), and its return check is kinds.TriageFailures, so a quote the gate's output does not hold is sent
// back to be fixed. The verdict and reason are what the step's done return gives, as kinds.JudgeTriage reads a node check's
// triage, and the item is the open ledger item the return names, if any, any open item of the repository whether or not
// the prompt listed it (kinds.TriageIdentity). A ledger whose open items cannot be read names no item. A triage that
// does not start, or whose step ends without a done return, gives no verdict, and that is an error, so the round is sent
// back as it is with no triage.
func (t *StepGateTriage) TriageStepGate(
	ctx context.Context, failure enginehost.StepGateFailure,
) (enginehost.StepGateVerdict, error) {
	if t.steps == nil {
		return enginehost.StepGateVerdict{}, missingService("steps")
	}
	epic, err := t.store.Epic(ctx, failure.Epic)
	if err != nil {
		return enginehost.StepGateVerdict{}, fmt.Errorf("read epic %s: %w", failure.Epic, err)
	}
	step, err := t.store.Step(ctx, failure.Step)
	if err != nil {
		return enginehost.StepGateVerdict{}, fmt.Errorf("read step %s: %w", failure.Step, err)
	}
	role, err := roles.GetOr(t.getenv, roleTriage, roleJudge)
	if err != nil {
		return enginehost.StepGateVerdict{}, fmt.Errorf("the triage of step %s did not start: %w", failure.Step, err)
	}
	facts, err := t.facts(ctx, epic, step, failure)
	if err != nil {
		return enginehost.StepGateVerdict{}, err
	}
	check := stepGateCheck(failure.Check, failure.Commit)
	id, err := t.steps.Start(ctx, enginehost.StepStart{
		Agent: role.Name, Prompt: triagePrompt(facts), Schema: stepTriageSchema, Workspace: epic.Repository,
		Revision: failure.Commit, ReadOnly: true, Epic: epic.ID, Task: failure.Task,
		Role:    "gate-triage",
		Purpose: fmt.Sprintf("Triage the failed gate %s of step %s.", failure.Gate, failure.Step),
		ReturnCheck: func(_ context.Context, value json.RawMessage) []string {
			return kinds.ScopedTriageFailures(check, value)
		},
	})
	if err != nil {
		return enginehost.StepGateVerdict{}, fmt.Errorf("start the triage of step %s: %w", failure.Step, err)
	}
	row, err := t.await(ctx, id)
	if err != nil {
		return enginehost.StepGateVerdict{}, err
	}
	if row.End != stepDone {
		return enginehost.StepGateVerdict{}, fmt.Errorf("the triage step %s ended %s and gave no verdict", id, row.End)
	}
	ruling := kinds.JudgeTriage(check, row)
	if ruling.Verdict == kinds.TriageChange {
		return enginehost.StepGateVerdict{Verdict: ruling.Verdict, Reason: ruling.Reason}, nil
	}
	// A ledger whose open items cannot be read names no item, and the verdict stands without one.
	open, err := openLedgerItems(ctx, t.store, epic.ID)
	if err != nil {
		open = nil
	}
	// The identity the return names is not carried: the step loop keys the occurrence by the gate's sign.
	item, _ := kinds.TriageIdentity(check, row, open, failure.Gate)
	return enginehost.StepGateVerdict{Verdict: ruling.Verdict, Reason: ruling.Reason, Item: item}, nil
}

// facts gathers the facts of failure, a failed gate that ran in step on the commit failure names: the change from the
// step's start revision, the task's base, to that commit, read with git in the epic's repository on its host, the slice
// of the epic's failure ledger the epic reported (reportedItems), and the gate's detail and output tails. A diff git
// cannot read is stated in place of the diff, as the node check's triage states it.
func (t *StepGateTriage) facts(
	ctx context.Context, epic store.ChangeRow, step store.StepRow, failure enginehost.StepGateFailure,
) (triageFacts, error) {
	facts := triageFacts{
		gate: failure.Gate, path: failure.Step, host: epic.Host, base: step.Revision, step: true,
		detail: failure.Check.Detail, check: stepGateCheck(failure.Check, failure.Commit),
	}
	facts.ledger, facts.ledgerErr = reportedItems(ctx, t.store, epic.ID)
	if facts.base == "" {
		facts.diffErr = "the step has no base to measure the change from"
		return facts, nil
	}
	host, err := t.hosts.Host(epic.Host)
	if err != nil {
		return triageFacts{}, fmt.Errorf("gather the facts of the triage of step %s: host of epic %s: %w",
			failure.Step, epic.ID, err)
	}
	facts.diffStat, facts.changed, facts.diffErr = changeOf(ctx, host, epic.Repository, facts.base, failure.Commit)
	if target := cmp.Or(epic.Candidate, epic.StoredBase); target != "" && target != facts.base {
		stat, diffErr := gitOutput(ctx, host, epic.Repository, "diff", "--stat=120,80,5", facts.base, target)
		if diffErr != nil {
			stat = "Diff unavailable"
		}
		facts.refresh = fmt.Sprintf(
			`Task base %s differs from current target %s. Check change_get {"id":%q,"part":"tasks"} and inspect the diff for a sibling fix to the failing fixture or dependency. A composed commit need not have passed. If the failure requires that fix, use change and tell the writer why to request needs_context with the sibling ID. A same-tree retry cannot incorporate it.
%s

`,
			facts.base,
			target,
			epic.ID,
			stat,
		)
	}
	return facts, nil
}

// await waits for the step with id to end, and returns its row. The end is published to a subscription on the step, so
// the wait wakes on it and ends with ctx. A row the subscription holds with no end is a usage-limit hold, and the wait
// goes on past it.
func (t *StepGateTriage) await(ctx context.Context, id string) (store.StepRow, error) {
	sub, err := t.steps.Subscribe(ctx, []string{id})
	if err != nil {
		return store.StepRow{}, fmt.Errorf("follow the triage step %s: %w", id, err)
	}
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return store.StepRow{}, fmt.Errorf("wait for the triage step %s: %w", id, ctx.Err())
		case <-sub.Ready():
			for _, row := range sub.Take() {
				if row.End != "" {
					return row, nil
				}
			}
		}
	}
}

// stepGateCheck returns check, a failed gate of a writing step that ran on commit, as the node check a triage reads: its
// output tails, and the key lines of the check (stepKeyLines).
func stepGateCheck(check store.StepCheck, commit string) store.NodeCheck {
	return store.NodeCheck{
		Revision: commit, Stdout: check.Stdout, Stderr: check.Stderr, KeyLines: stepKeyLines(check),
	}
}

// stepKeyLines returns the key lines of a failed step gate: the key lines of its whole output the check kept, when it has
// any, and otherwise the key lines of its output tails, as a node check keeps them: the first keylines.HeadLines lines of
// each stream that are not blank, and each failure line after them (keylines.Failure), capped as keylines.Cap caps them.
func stepKeyLines(check store.StepCheck) []string {
	if len(check.KeyLines) > 0 {
		return check.KeyLines
	}
	var lines []string
	for _, text := range []string{check.Stdout, check.Stderr} {
		seen := 0
		for line := range strings.SplitSeq(kinds.TriageText(text), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			seen++
			if seen <= keylines.HeadLines || keylines.Failure(line) {
				lines = append(lines, line)
			}
		}
	}
	return keylines.Cap(lines)
}

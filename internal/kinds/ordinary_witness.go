package kinds

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store"
)

// The kinds of check a PlannedSkip names.
const (
	SkippedGate         = "gate"
	SkippedReproduction = "reproduction"
)

// PlannedSkip is one check the recorded selection left out for the integrated candidate, chosen before any diff
// existed: a Done gate no floor ran, or a test item's reproduction, with the reason given for it and the step that
// chose it (Verification.Step). The independent reviewer judges whether each reason survives the actual diff.
type PlannedSkip struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	By     string `json:"by"`
}

// The reproduction and the gate output must come from the same passed attempt.
func ordinaryIntegration(rows Rows) (store.NodeRun, *Verification) {
	for _, run := range slices.Backward(rows.Runs) {
		if run.State != store.NodeEnded || run.Outcome != outcomePassed ||
			run.Revision != rows.Epic.StoredBase ||
			run.Revision == "" {
			continue
		}
		var choice *Verification
		switch run.Kind {
		case kindIntegrate:
			choice, _ = recordedVerifications(run.Result)
		case kindTakeMain:
			merge, err := ParseTakeMainResult(run.Result)
			if err != nil || merge.Origin != rows.Epic.Base {
				return store.NodeRun{}, nil
			}
			choice = merge.verification(run)
		default:
			continue
		}
		if choice == nil || choice.Unplanned != "" {
			return store.NodeRun{}, nil
		}
		return run, choice
	}
	return store.NodeRun{}, nil
}

// OrdinaryGateChecks reads the deciding runs of the selected Done gates, following
// the same retries as integration. Other attempts can share the path and revision.
func OrdinaryGateChecks(flow store.EpicFlow) ([]store.NodeCheck, error) {
	rows := Rows{Epic: flow.Epic, Runs: flow.Runs, Checks: flow.Checks, Triages: flow.Triages}
	run, choice := ordinaryIntegration(rows)
	if choice == nil {
		return nil, errors.New("no current integration for gate output")
	}
	// A passed composition without an output duty has no command cost
	// sample. Resolve the binding at the recorded base. A specialist still
	// needs the literal command, as does any check already started.
	var bound []string
	if choice.CompositionBase != "" {
		project := rows.Epic
		project.Base = choice.CompositionBase
		bound = compositionChecks(project, run.Kind)
	}
	var checks []store.NodeCheck
	for i, gate := range rows.Epic.DoneGates {
		if choice.Skips(gate) {
			continue
		}
		if byComposition(bound, gate, i, run, rows.Checks) {
			continue
		}
		check, _ := checkChain(run, rows, donePart(i), true)
		if check.State != store.NodeEnded || check.Path != run.Path || check.Epic != rows.Epic.ID ||
			check.Revision != run.Revision || check.Gate != gate || check.Stopped != "" || !checkPassed(check) {
			return nil, fmt.Errorf("no completed Done gate %s on %s for integration %s", gate, run.Revision, run.Path)
		}
		checks = append(checks, check)
	}
	return checks, nil
}

// IntegrationWitness ties the reviewer’s output to the exact receipts used to check its answers.
type IntegrationWitness struct {
	Output       string
	Skips        []PlannedSkip
	Tasks        []store.ChangeTask
	Required     bool
	requirements []store.ChangeRequirement
	results      []reproduced
}

type reproduced struct {
	item  evidence.Item
	check store.NodeCheck
}

// OrdinaryWitness binds the selected test reproductions to the successful integration attempt, and returns the actual
// outputs for the independent reviewer with every check the selection skipped. An exit code alone cannot establish
// that a particular test caught the defect, and skips alone give the reviewer no output to inspect, so a selection
// that reproduced no test item gives no witness.
func OrdinaryWitness(rows Rows) (IntegrationWitness, error) {
	run, choice := ordinaryIntegration(rows)
	if choice == nil {
		return IntegrationWitness{}, errors.New("no current integration for the independent reviewer")
	}
	tests := choice.reproductionTests(rows.Epic.Requirements)
	if len(tests) == 0 {
		return IntegrationWitness{}, fmt.Errorf(
			"no test reproduction selected on %s for the independent reviewer",
			run.Revision,
		)
	}
	plan := Comparisons(rows.Epic)
	tasks := plan.Tasks
	if len(integratedTasks(run, rows, tasks)) != len(tasks) {
		return IntegrationWitness{}, errors.New("the passed integration lacks a comparison task")
	}
	w := IntegrationWitness{
		Tasks:        tasks,
		Required:     plan.Required,
		Skips:        plannedSkips(choice),
		requirements: rows.Epic.Requirements,
	}
	tests = plan.tests(tests, w.requirements)
	var facts strings.Builder
	for _, test := range tests {
		check, _, ok := reproCheck(rows.Checks, run, test.ref)
		if !ok || reproductionShortfall(check, test.item) != "" ||
			len(tasks) > 0 && (check.Epic != rows.Epic.ID || check.Path != run.Path) {
			return IntegrationWitness{}, fmt.Errorf("no completed reproduction for %s on %s", test.ref, run.Revision)
		}
		w.results = append(w.results, reproduced{item: test.item, check: check})
		fmt.Fprintf(
			&facts,
			"Reproduction %s at %s with tests from %s on base %s (overlay %s), argv %q, exit %d, stdout %q, stderr %q\n",
			test.ref,
			check.ID,
			run.Revision,
			rows.Epic.Base,
			check.Revision,
			check.Argv,
			check.Exit,
			failtext.Tail(check.Stdout),
			failtext.Tail(check.Stderr),
		)
	}
	w.Output = facts.String()
	return w, nil
}

// plannedSkips returns, in recorded order, each gate choice records as not run and each reproduction it skips with a
// reason, as reproductionTests leaves it out.
func plannedSkips(choice *Verification) []PlannedSkip {
	var skips []PlannedSkip
	for _, g := range choice.Gates {
		if !g.Run {
			skips = append(skips, PlannedSkip{Kind: SkippedGate, Name: g.Gate, Reason: g.Reason, By: choice.Step})
		}
	}
	for _, c := range choice.Reproductions {
		if !c.Run && c.Reason != "" {
			skips = append(skips, PlannedSkip{
				Kind: SkippedReproduction, Name: c.Requirement, Reason: c.Reason, By: choice.Step,
			})
		}
	}
	return skips
}

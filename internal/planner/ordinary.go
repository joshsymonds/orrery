package planner

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The private ordinary delivery (internal/ordinary) has no verification step: the planner selects the verification of
// the work it plans in the same return, as the string verification, and the integrate run that composes that work
// records it (kinds.SettlePlannedVerification) and runs the Done gates it settles to. The public planner is unchanged.

// OrdinarySchema returns Schema with verification, a required string, before unresolvable, which stays the return's
// only optional property and its last (TestPlannerSchemaPutsEachOptionalPropertyLast). verification is a JSON object
// written as a string, as args is, so the grammar grows by one string property.
func OrdinarySchema() string {
	schema := strings.Replace(Schema, `"unresolvable": {"type": "string"}`,
		`"verification": {"type": "string"},`+"\n\t\t"+`"unresolvable": {"type": "string"}`, 1)
	return strings.Replace(schema, `"question_calls", "outcome"]`, `"question_calls", "outcome", "verification"]`, 1)
}

// stepContract returns the schema a planner step of epic is held to, and its return check: Schema and check for the
// public delivery, and for the private ordinary delivery OrdinarySchema and check with checkSelection's refusals added.
// A return that does not parse is refused by check already, and gets no selection line.
func stepContract(
	private bool, epic store.ChangeRow, check func(context.Context, json.RawMessage) []string,
) (string, func(context.Context, json.RawMessage) []string) {
	if !private {
		return Schema, check
	}
	return OrdinarySchema(), func(ctx context.Context, value json.RawMessage) []string {
		refusals := check(ctx, value)
		if _, err := Parse(value); err != nil {
			return refusals
		}
		return append(refusals, checkSelection(value, epic)...)
	}
}

// checkSelection returns the refusals of the verification a planner return selects, value, for epic. A return that
// proposes tasks selects one, since the integrate run that composes them runs what it selects and never a fallback; a
// return that proposes none may leave it blank, and the latest selection stands. A selection that is given is refused
// what kinds.PlannedSelectionRefusals refuses, against epic's Done gates and Requirements.
func checkSelection(value json.RawMessage, epic store.ChangeRow) []string {
	var keyed struct {
		Tasks        []json.RawMessage `json:"tasks"`
		Verification string            `json:"verification"`
	}
	if err := json.Unmarshal(value, &keyed); err != nil {
		return []string{"verification: " + err.Error()}
	}
	if strings.TrimSpace(keyed.Verification) == "" {
		if len(keyed.Tasks) == 0 {
			return nil
		}
		return []string{
			"verification: the return proposes tasks and selects no verification; return a JSON object written as a " +
				"string with the Done gates to run, the Requirements to capture and the reproductions to run",
		}
	}
	refusals := kinds.PlannedSelectionRefusals(keyed.Verification, epic.DoneGates, epic.Requirements)
	for i, refusal := range refusals {
		refusals[i] = "verification: " + refusal
	}
	return refusals
}

// selectionSection is the part of an ordinary planner turn's prompt that asks for the selection: what it decides, its
// shape, and the epic's Done gates, each of which it names. The public planner's prompt has none.
func selectionSection(private bool, epic store.ChangeRow) string {
	if !private {
		return ""
	}
	gates := make([]string, 0, len(epic.DoneGates))
	for _, gate := range epic.DoneGates {
		gates = append(gates, "`"+gate+"`")
	}
	named := "none"
	if len(gates) > 0 {
		named = strings.Join(gates, ", ")
	}
	return "\n\n## Verification\n\n" +
		"No verification step runs for this epic. When your return proposes tasks, `verification` selects how the " +
		"candidate that integrates them is verified, as a JSON object written as a string: " +
		"`{\"gates\":[{\"gate\":…,\"run\":…,\"reason\":…}],\"requirements\":[{\"requirement\":…,\"capture\":…," +
		"\"reason\":…}],\"reproductions\":[{\"requirement\":…,\"run\":…,\"reason\":…}]}`. Name each Done gate once (" +
		named + ") with whether it runs and why; a gate declared always, or one that does not resolve, runs whatever " +
		"you choose. Integration proves no Requirement: the release proves them on the integrated candidate, and " +
		"`requirements` and `reproductions` tell it what to capture and which test items to reproduce at the base. " +
		"Return `\"\"` when the return proposes no task; your latest selection stands.\n"
}

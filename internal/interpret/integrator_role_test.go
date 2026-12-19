package interpret

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func requireIntegratorInstructions(t *testing.T, instructions ...string) {
	t.Helper()
	for _, want := range instructions {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
}

func TestIntegratorRoleMergesCleanOrConflicting(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(t,
		"Preserve both the accepted contribution and the changes already on origin",
		"Read the Contract, Decisions, Tasks, commits and changes on both sides",
		"Inspect interactions even where Git found no conflict",
		"Work only in the assigned worktree",
		"Never push, tag, move a ref, abort the merge or rebase",
		"HEAD is the release tip (ours) and MERGE_HEAD is origin (theirs)",
		"Read all conflicts and the base, ours and theirs versions before editing",
		"Keep both contributions and explain any choice of just one side",
		"Never skip, delete or weaken a test",
		"Explain each necessary restatement against the agreed behavior",
		"Make no unrelated repairs",
	)
}

func TestIntegratorRolePreservesMeasurementsAndRegeneratesFromSources(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(t,
		"Take a conflicted measurement baseline from origin unchanged and never remeasure it",
		"Regenerate generated files from resolved sources",
		"Renumber the tip's migrations exactly as Migration collisions directs and update references",
		"When the tip already holds origin there is no MERGE_HEAD and the renumbering is the only change",
		"List all changes outside conflicts, including generated files, in other_changes",
	)
	for _, project := range []string{
		"testdata/", "test-budget.json", "remote-test-budget-update", "CPU budget",
		"just remote", "just check", "go test", "golangci-lint", "the web client", "Android",
	} {
		if strings.Contains(integratorRole, project) {
			t.Errorf("integrator role names a specific project's %q", project)
		}
	}
}

func TestIntegratorRoleRunsEveryCommandToItsEnd(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(
		t,
		"For any other substantial work use command_start, wait for command_end or use command_wait, and read command_result",
		"Run every command to its end and read its result before you return",
	)
}

func TestIntegratorRoleChecksTheCommittedMerge(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(
		t,
		"check for unmerged files and markers",
		"Commit once with the given message followed by a line for each conflict resolution",
		"Inspect the committed diff and verify the parents in order, release tip then origin, or only the tip for a renumber without a merge",
		"List the inspection commands and results in checks",
		"Return done with the full commit ID",
	)
	if strings.Index(integratorRole, "Commit once") > strings.Index(integratorRole, "Inspect the committed diff") {
		t.Error("integrator instructed to inspect the diff before committing")
	}
}

func TestIntegratorRoleRequestsEngineChecks(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(
		t,
		"Do not run Done gates",
		"The controller runs the gates you select in fresh checkouts of that commit after your return",
		"In gates name every Done gate exactly once",
		"Set run true to request execution, including every always gate",
		"If a gate cannot resolve, return blocked",
		"Cover all affected behavior and interactions with the least costly adequate selection",
		"Check inputs, assertions, flags, environments and reports before relying on prior evidence",
		"For each skip give a specific reason, naming covering gates and explaining why any unique checks are inapplicable",
		"A skip earns no pass",
		"Do not claim a result for a requested gate",
	)
}

func TestIntegratorRoleBlocksOnUnresolvedDecisions(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(
		t,
		"an unresolved decision, missing input or broken interaction prevents a defensible merge, return blocked with an empty commit",
		"Describe unresolved paths, each side's intent and the needed decision",
		"Use side candidate for changes needed before merging and merge for decisions about combining the two",
		"Include evidence even when there is no path to name",
	)
}

func TestIntegratorRoleDecidesWhetherEachEarlierVerdictStands(t *testing.T) {
	t.Parallel()
	requireIntegratorInstructions(
		t,
		"For every reviewer in Earlier reviews, explain whether the earlier verdict still stands after the changes on origin and any resolutions",
		"If anything may affect that verdict, set stands false",
	)
}

// The schema supplies the exact resolution vocabulary. An inspection reports a result,
// while a gate selection requests work and cannot carry a result.
func TestIntegratorRoleReturnSchema(t *testing.T) {
	t.Parallel()
	var schema struct {
		Properties map[string]struct {
			Items struct {
				Required             []string `json:"required"`
				AdditionalProperties *bool    `json:"additionalProperties"`
				Properties           map[string]struct {
					Enum        []string `json:"enum"`
					Description string   `json:"description"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(IntegratorSchema), &schema); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string][]string{
		"resolutions": {"path", "took", "kept"},
		"checks":      {"command", "result"},
		"gates":       {"gate", "run", "reason"},
		"reviews":     {"reviewer", "stands", "reason"},
	} {
		item := schema.Properties[field].Items
		if item.AdditionalProperties == nil || *item.AdditionalProperties || len(item.Properties) != len(want) ||
			!slices.Equal(item.Required, want) {
			t.Errorf("%s entries must require exactly %v, got %+v", field, want, item)
		}
		for _, key := range want {
			if _, ok := item.Properties[key]; !ok {
				t.Errorf("%s lacks %s", field, key)
			}
		}
	}
	took := schema.Properties["resolutions"].Items.Properties["took"].Enum
	if !slices.Equal(took, []string{"both", "origin", "candidate", "regenerated"}) {
		t.Errorf("resolution choices = %v", took)
	}
	gate := schema.Properties["gates"].Items.Properties
	if !strings.Contains(gate["run"].Description, "request an engine check on the committed merge") ||
		!strings.Contains(gate["reason"].Description, "covering gate") {
		t.Errorf("gate selection lacks execution and coverage instructions: %+v", gate)
	}
}

// TestTaskIntegratorRoleClashesOnAnyReasonOfTheSameWeight asserts that the task integrator's reasons to return clash
// are examples of a merge it cannot stand behind, not a closed list.
func TestTaskIntegratorRoleClashesOnAnyReasonOfTheSameWeight(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"Return clash when you cannot finish a merge you can stand behind, because finishing it would mean deciding " +
			"what neither the task nor the candidate decided.",
		"They are examples, not the whole of it: return clash for any reason of the same weight, and say what it is.",
		"The two sides decide one behavior differently, and neither the task nor the candidate says which holds.",
	} {
		if !strings.Contains(taskIntegratorRole, want) {
			t.Errorf("task integrator role lacks %q", want)
		}
	}
	if strings.Contains(taskIntegratorRole, "Return clash when any of these holds.") {
		t.Error("task integrator role still gives a closed list of reasons to clash")
	}
}

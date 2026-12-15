package stage

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
)

// stageRoleHome returns a getenv whose HOME and XDG_CONFIG_HOME are one temp dir holding the role file, with a table
// for each role named in names, each under the claude harness.
func stageRoleHome(t *testing.T, names ...string) func(string) string {
	t.Helper()
	dir := t.TempDir()
	rs := make([]roles.Role, 0, len(names))
	for _, name := range names {
		rs = append(rs, roles.Role{Name: name, Harness: roles.HarnessClaude})
	}
	rolestest.Write(t, dir, rs...)
	return func(name string) string {
		if name == "HOME" || name == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}
}

func TestStageRolesScoutStartsUnderItsRoleAgent(t *testing.T) {
	t.Parallel()
	getenv := stageRoleHome(t, "scout", "steelman")
	const question = "Does Foo call Bar?"
	const checkout = "Your working directory is a temporary worktree at revision abc1234."
	start, err := ScoutStart(getenv, "/repo", "abc1234", checkout, question)
	if err != nil {
		t.Fatalf("ScoutStart: %v", err)
	}
	want := enginehost.StepStart{
		Agent:     "scout",
		Prompt:    scoutContract + "\n## Checkout\n\n" + checkout + "\n\n## Question\n\n" + question,
		Schema:    scoutSchema,
		Workspace: "/repo",
		Revision:  "abc1234",
		ReadOnly:  true,
		DoneValue: "done",
		Role:      "scout",
	}
	if !reflect.DeepEqual(start, want) {
		t.Fatalf("ScoutStart = %+v, want %+v", start, want)
	}
	if !strings.HasPrefix(start.Prompt, scoutContract) || scoutContract == "" {
		t.Fatal("ScoutStart prompt does not open with the embedded scout contract")
	}
}

func TestStageRolesSteelmanStartsUnderItsRoleAgent(t *testing.T) {
	t.Parallel()
	getenv := stageRoleHome(t, "scout", "steelman")
	const packet = "Draft contract: Intent, R1, P1."
	start, err := SteelmanStart(getenv, "/repo", packet)
	if err != nil {
		t.Fatalf("SteelmanStart: %v", err)
	}
	want := enginehost.StepStart{
		Agent:     "steelman",
		Prompt:    steelmanContract + packet,
		Schema:    steelmanSchema,
		Workspace: "/repo",
		ReadOnly:  true,
		DoneValue: "done",
		Role:      "steelman",
	}
	if !reflect.DeepEqual(start, want) {
		t.Fatalf("SteelmanStart = %+v, want %+v", start, want)
	}
	if !strings.HasPrefix(start.Prompt, steelmanContract) || steelmanContract == "" {
		t.Fatal("SteelmanStart prompt does not open with the embedded steelman contract")
	}
}

// Closure uses its own role table when present, but its prompt and recorded role remain steelman's.
func TestStageRolesSteelmanClosureRunsUnderItsOwnRole(t *testing.T) {
	t.Parallel()
	const packet = "Closure: frozen ledger S1, delta R3."
	cases := []struct {
		name  string
		roles []string
		want  string
	}{
		{"its own role", []string{"steelman", "steelman_closure"}, "steelman_closure"},
		{"fallback to discovery", []string{"steelman"}, "steelman"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start, err := SteelmanClosureStart(stageRoleHome(t, tc.roles...), "/repo", packet)
			if err != nil {
				t.Fatalf("SteelmanClosureStart: %v", err)
			}
			want := enginehost.StepStart{
				Agent:     tc.want,
				Prompt:    steelmanContract + packet,
				Schema:    steelmanSchema,
				Workspace: "/repo",
				ReadOnly:  true,
				DoneValue: "done",
				Role:      "steelman",
			}
			if !reflect.DeepEqual(start, want) {
				t.Fatalf("SteelmanClosureStart = %+v, want %+v", start, want)
			}
		})
	}
	discovery, err := SteelmanStart(stageRoleHome(t, cases[0].roles...), "/repo", packet)
	if err != nil || discovery.Agent != "steelman" {
		t.Fatalf("SteelmanStart with a steelman_closure table = agent %q, %v; want steelman",
			discovery.Agent, err)
	}
	_, err = SteelmanClosureStart(stageRoleHome(t, "scout"), "/repo", packet)
	if err == nil || !strings.Contains(err.Error(), "steelman_closure role") ||
		!errors.Is(err, roles.ErrNoRole) || !strings.Contains(err.Error(), `"steelman"`) {
		t.Fatalf(
			"SteelmanClosureStart with neither table: error %v, want a steelman_closure role error naming steelman",
			err,
		)
	}
}

func TestStageRolesRefusesRoleWithoutItsKey(t *testing.T) {
	t.Parallel()
	_, err := ScoutStart(stageRoleHome(t, "steelman"), "/repo", "abc1234", "checkout", "q")
	if err == nil || !strings.Contains(err.Error(), "scout role") {
		t.Fatalf("ScoutStart without a scout table: error %v, want a scout role error", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("ScoutStart error %v wraps no cause", err)
	}
	_, err = SteelmanStart(stageRoleHome(t, "scout"), "/repo", "packet")
	if err == nil || !strings.Contains(err.Error(), "steelman role") {
		t.Fatalf("SteelmanStart without a steelman table: error %v, want a steelman role error", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("SteelmanStart error %v wraps no cause", err)
	}
}

func TestStageRolesDecodeSteelmanReadsFindingsLedgerAndConcerns(t *testing.T) {
	t.Parallel()
	result := `{"status":"done","pass":"closure","verdict":"STILL_OPEN",` +
		`"strongest_case":"the case","strongest_alternative":"the alternative",` +
		`"findings":[{"id":"S1","contract":"R2","impact":"breaks retries","evidence":"x.go:3","change":"add R3"}],` +
		`"ledger":[{"id":"S1","word":"not_satisfied","note":"R2 unchanged"},` +
		`{"id":"S2","word":"satisfied","note":"P1 now states the limit"}],` +
		`"concerns":[{"id":"C1","contract":"P1","text":"the limit now bites the retry path"}],` +
		`"evidence_and_coverage":"read x.go"}`
	got, err := DecodeSteelman(result)
	if err != nil {
		t.Fatalf("DecodeSteelman: %v", err)
	}
	want := SteelmanReturn{
		Status:               "done",
		Pass:                 "closure",
		Verdict:              "STILL_OPEN",
		StrongestCase:        "the case",
		StrongestAlternative: "the alternative",
		Findings: []SteelmanFinding{
			{ID: "S1", Contract: "R2", Impact: "breaks retries", Evidence: "x.go:3", Change: "add R3"},
		},
		Ledger: []SteelmanLedgerItem{
			{ID: "S1", Word: "not_satisfied", Note: "R2 unchanged"},
			{ID: "S2", Word: "satisfied", Note: "P1 now states the limit"},
		},
		Concerns: []SteelmanConcern{
			{ID: "C1", Contract: "P1", Text: "the limit now bites the retry path"},
		},
		EvidenceAndCoverage: "read x.go",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecodeSteelman = %+v, want %+v", got, want)
	}

	minimal, err := DecodeSteelman(`{"status":"blocked","pass":"discovery",` +
		`"verdict":"BLOCKED","evidence_and_coverage":"none"}`)
	if err != nil {
		t.Fatalf("DecodeSteelman of a minimal return: %v", err)
	}
	if minimal.Verdict != "BLOCKED" || minimal.Findings != nil || minimal.Ledger != nil || minimal.Concerns != nil {
		t.Fatalf("minimal DecodeSteelman = %+v, want a blocked return with no lists", minimal)
	}

	for _, bad := range []string{"not a return", `{"findings":"none"}`, `{"ledger":[{"id":3}]}`} {
		if _, err := DecodeSteelman(bad); err == nil {
			t.Fatalf("DecodeSteelman(%s): nil error, want an error", bad)
		}
	}
}

func TestStageRolesSchemasRequireTheirFields(t *testing.T) {
	t.Parallel()
	var scout struct {
		Required   []string
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(scoutSchema), &scout); err != nil {
		t.Fatalf("scout schema does not parse as JSON: %v", err)
	}
	required := slices.Clone(scout.Required)
	slices.Sort(required)
	if want := []string{"answer", "checkout", "evidence", "not_inspected", "status"}; !slices.Equal(required, want) {
		t.Fatalf("scout schema requires %v, want %v", required, want)
	}
	if got := scout.Properties["status"].Enum; !slices.Equal(got, []string{"done", "blocked"}) {
		t.Fatalf("scout schema status enum = %v, want [done blocked]", got)
	}

	var steelman struct {
		Required   []string
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(steelmanSchema), &steelman); err != nil {
		t.Fatalf("steelman schema does not parse as JSON: %v", err)
	}
	required = slices.Clone(steelman.Required)
	slices.Sort(required)
	if want := []string{"evidence_and_coverage", "pass", "status", "verdict"}; !slices.Equal(required, want) {
		t.Fatalf("steelman schema requires %v, want %v", required, want)
	}
	if got := steelman.Properties["pass"].Enum; !slices.Equal(got, []string{"discovery", "closure"}) {
		t.Fatalf("steelman schema pass enum = %v, want [discovery closure]", got)
	}
	if got := steelman.Properties["verdict"].Enum; !slices.Equal(got, []string{
		"READY", "REVISE", "NEEDS_DECISION", "BLOCKED", "STILL_OPEN", "CHANGE_INDUCED_CONCERN",
	}) {
		t.Fatalf("steelman schema verdict enum = %v", got)
	}
}

func TestStageRolesTextsNameNoClaudeHome(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		"scout contract":    scoutContract,
		"scout schema":      scoutSchema,
		"steelman contract": steelmanContract,
		"steelman schema":   steelmanSchema,
	}
	for name, text := range texts {
		lower := strings.ToLower(text)
		for _, banned := range []string{"/.claude"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("%s names %q, which points at another install", name, banned)
			}
		}
	}
}

// Check for chosen waits even when both contracts are independently useful.
func TestSteelmanDiscoveryChecksTheDesignsOrder(t *testing.T) {
	t.Parallel()
	for _, phrase := range []string{
		"Check each Plan edge and any older order edge the prompt gives",
		"An edge that waits on a whole Change for its interfaces alone is a finding",
		"show which shared interfaces the work needs first",
		"An edge is only for behavior the later Change needs. An edge whose reason is anything else is a finding",
		"convenience, avoiding a merge conflict, wanting the earlier Change's real data first, or files both " +
			"Changes edit, which integration merges",
		"Its `change` is to drop the edge, so the two Changes build at once",
		"Only the owner can begin the agreement and Plan together",
	} {
		if !strings.Contains(steelmanContract, phrase) {
			t.Errorf("the steelman role does not say %q", phrase)
		}
	}
}

func TestSteelmanDiscoveryChallengesFragmentation(t *testing.T) {
	t.Parallel()
	discoveryAt := strings.Index(steelmanContract, "\n## Discovery\n")
	ledgerAt := strings.Index(steelmanContract, "\n## The frozen ledger\n")
	if discoveryAt < 0 || ledgerAt < discoveryAt {
		t.Fatalf("the steelman role's Discovery section does not come before The frozen ledger: at %d, %d",
			discoveryAt, ledgerAt)
	}
	discovery := steelmanContract[discoveryAt:ledgerAt]
	for _, phrase := range []string{
		"one coherent, independently deliverable and verifiable outcome of any size",
		"Challenge gratuitous fragmentation",
		"inside a single Change",
		"first safe use",
		"evidence that cannot be recovered",
		"proof requires one release",
		"name the contracts, the outcome they share and the evidence for combining them",
		"one agreement", "plan_get", "canonical Requirement", "Change", "plan_decide",
		"Internal parallelism is not a reason to split a contract",
		"shared interfaces and structures first, then tasks in parallel except for actual dependencies",
		"No line, task or file count decides the boundary",
	} {
		if !strings.Contains(discovery, phrase) {
			t.Errorf("the steelman role's Discovery section does not say %q", phrase)
		}
	}
}

// TestSteelmanTestsTheRepositorysStatedPrinciples checks that the steelman role asks a discovery pass to read the
// principles the contract's repository states for itself and to test the contract against each, that a departure no
// decision is recorded for is a finding that quotes the principle, that a recorded decision, open or answered, excuses
// the departure, and that a closure pass tests its delta against the same principles and raises such a departure as a
// concern. The Discovery section holds the first three and the Closure section the last. It also checks that the role
// says the prompt gives the contract's answered decisions, each with its answer and who gave it.
func TestSteelmanTestsTheRepositorysStatedPrinciples(t *testing.T) {
	t.Parallel()
	if want := "the prompt gives the contract's decisions that already have an answer, when it has any: each D row " +
		"with its question and options, the row it concerns, its answer, and who gave the answer"; !strings.Contains(
		steelmanContract, want) {
		t.Errorf("the steelman role does not say %q", want)
	}
	discoveryAt := strings.Index(steelmanContract, "\n## Discovery\n")
	ledgerAt := strings.Index(steelmanContract, "\n## The frozen ledger\n")
	closureAt := strings.Index(steelmanContract, "\n## Closure\n")
	passesAt := strings.Index(steelmanContract, "\n## Passes and decisions\n")
	if discoveryAt < 0 || ledgerAt < discoveryAt || closureAt < ledgerAt || passesAt < closureAt {
		t.Fatalf("the steelman role's sections are not Discovery, The frozen ledger, Closure, Passes and decisions, "+
			"in that order: at %d, %d, %d, %d", discoveryAt, ledgerAt, closureAt, passesAt)
	}
	sections := []struct {
		name    string
		text    string
		phrases []string
	}{
		{name: "Discovery", text: steelmanContract[discoveryAt:ledgerAt], phrases: []string{
			"Read the principles the contract's repository states for itself: its CLAUDE.md, AGENTS.md or " +
				"CONTRIBUTING.md, whichever states what every change to the repository is judged against",
			"Test the contract against each principle",
			"A contract that departs from one, with no decision recorded for the departure, is a finding",
			"quote the principle in `evidence` with its `path:line`",
			"or `Decision:` when the departure may be what the person wants",
			"A decision recorded for the departure, open or answered, excuses it: an open one asks the person, and " +
				"an answered one is settled, so do not raise the departure again",
			"The answered decisions name who gave each answer",
			"A repository that states no principles gives no such finding",
		}},
		{name: "Closure", text: steelmanContract[closureAt:passesAt], phrases: []string{
			"Test the delta, and only the delta, against the principles the contract's repository states for itself",
			"A delta that makes the contract depart from one, with no decision recorded for the departure, open or " +
				"answered, is a material concern",
			"quote the principle in its `evidence`",
		}},
	}
	for _, section := range sections {
		for _, phrase := range section.phrases {
			if !strings.Contains(section.text, phrase) {
				t.Errorf("the steelman role's %s section does not say %q", section.name, phrase)
			}
		}
	}
}

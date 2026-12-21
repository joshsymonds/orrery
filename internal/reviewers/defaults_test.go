package reviewers

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
)

// mergedDefaults returns the reviewers orrery's defaults merge to, freshly built for each caller.
func mergedDefaults(t *testing.T) []Reviewer {
	t.Helper()
	rs, err := Merge(Defaults())
	if err != nil {
		t.Fatalf("Merge(Defaults()): %v", err)
	}
	return rs
}

// conformanceIndex returns the position of the conformance reviewer in rs, failing the test when rs holds none.
func conformanceIndex(t *testing.T, rs []Reviewer) int {
	t.Helper()
	i := slices.Index(names(rs), "conformance")
	if i < 0 {
		t.Fatalf("no conformance reviewer in %v", names(rs))
	}
	return i
}

// checkRoleText asserts a default's role text says it never edits and reports in the gate's verdict schema.
func checkRoleText(t *testing.T, name, prompt string) {
	t.Helper()
	for _, phrase := range []string{"never edits", "verdict schema"} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("%s: role text does not say %q", name, phrase)
		}
	}
}

func TestDefaultsMerge(t *testing.T) {
	t.Parallel()
	readOnly := []string{"Read", "Bash"}
	got := mergedDefaults(t)
	want := []Reviewer{
		{
			Name:  "floor",
			Stage: []string{StageTask},
			Must: []string{
				"The change does what the task asked, leaves the checks that judge it intact, and the tests it adds " +
					"or changes would fail if the behavior they cover were removed.",
			},
			MustNot: []string{
				"The change introduces a security or data-loss failure with a reachable precondition.",
				"The change breaks an existing consumer of the behavior it changes: a caller, reader or stored value " +
					"outside the task's files that relied on the old behavior, and is still reachable, now gets a wrong result.",
			},
			Model:   "claude-opus-5-6[1m]",
			Effort:  "high",
			Tools:   readOnly,
			Limit:   1800,
			Verify:  true,
			Enabled: true,
		},
		{
			Name:    "conformance",
			Stage:   []string{StageEpic},
			MustNot: []string{"The change does something the contract did not ask for.", scopeRefusal},
			Model:   "claude-fable-5-2[1m]", Effort: "high",
			Tools:   readOnly,
			Limit:   1800,
			Verify:  true,
			Enabled: true,
		},
		{
			Name:  "integration",
			Stage: []string{StageEpic},
			MustNot: []string{
				"A task's change breaks an interface, ordering, lifecycle, configuration or data format " +
					"that another task's change relies on.",
			},
			Model: "gpt-6.3-astra", Harness: "codex",
			Effort: "medium",

			Limit:   1800,
			Verify:  true,
			Enabled: true,
		},
		{
			Name:  "security",
			Stage: []string{StageEpic},
			MustNot: []string{
				"The change introduces a security, data-loss or resource failure with a reachable precondition.",
			},
			Model: "claude-opus-5-6[1m]", Effort: "high",
			Tools:   readOnly,
			Limit:   1800,
			Verify:  true,
			Enabled: true,
		},
		{
			Name:    "release",
			Stage:   []string{StageRelease},
			MustNot: []string{releaseMustNot, scopeRefusal},
			Model:   "claude-opus-5-6[1m]",
			Tools:   readOnly,
			Limit:   1800,
			Enabled: true,
		},
	}
	for i := range got {
		checkRoleText(t, got[i].Name, got[i].Prompt)
		if got[i].Prompt == "" {
			t.Errorf("%s: prompt is empty", got[i].Name)
		}
		got[i].Prompt = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Merge(Defaults()) =\n%+v\nwant\n%+v", got, want)
	}
}

// releaseMustNot is the release reviewer's must_not: a refusal is the assertion holding, so the reviewer refuses only for
// a danger the contract did not anticipate.
const releaseMustNot = "The candidate carries a clear danger to the release's destination that the contract did not anticipate."

func TestDefaultsSource(t *testing.T) {
	t.Parallel()
	for i, entry := range Defaults() {
		if entry.Source != "orrery defaults" {
			t.Errorf("entry %d source = %q, want %q", i, entry.Source, "orrery defaults")
		}
		if entry.Index != i {
			t.Errorf("entry %d index = %d", i, entry.Index)
		}
	}
}

func TestDefaultsForStage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		stage string
		want  []string
	}{
		{stage: StageTask, want: []string{"floor"}},
		{stage: StageEpic, want: []string{"conformance", "integration", "security"}},
		{stage: StageRelease, want: []string{"release"}},
	}
	for _, tc := range tests {
		t.Run(tc.stage, func(t *testing.T) {
			t.Parallel()
			if got := names(ForStage(mergedDefaults(t), tc.stage)); !slices.Equal(got, tc.want) {
				t.Errorf("ForStage(%s) = %v, want %v", tc.stage, got, tc.want)
			}
		})
	}
}

// TestFloorOneQuestionAsksTheHolisticQuestionAndTheSecurityClaim: the floor's gate asserts one holistic question as its
// must, whether the change does what the task asked, leaves the checks that judge it intact and would be caught by its
// own tests, and two must_nots: the introduced security or data-loss failure, and a reachable existing consumer of the
// changed behavior that the change breaks.
func TestFloorOneQuestionAsksTheHolisticQuestionAndTheSecurityClaim(t *testing.T) {
	t.Parallel()
	rs := mergedDefaults(t)
	i := slices.Index(names(rs), "floor")
	if i < 0 {
		t.Fatalf("no floor reviewer in %v", names(rs))
	}
	var musts, mustNots []string
	for _, a := range rs[i].Gate().Assertions {
		switch a.Kind {
		case gates.KindMust:
			musts = append(musts, a.Text)
		case gates.KindMustNot:
			mustNots = append(mustNots, a.Text)
		}
	}
	wantMust := []string{
		"The change does what the task asked, leaves the checks that judge it intact, and the tests it adds " +
			"or changes would fail if the behavior they cover were removed.",
	}
	wantMustNot := []string{
		"The change introduces a security or data-loss failure with a reachable precondition.",
		"The change breaks an existing consumer of the behavior it changes: a caller, reader or stored value " +
			"outside the task's files that relied on the old behavior, and is still reachable, now gets a wrong result.",
	}
	if !slices.Equal(musts, wantMust) {
		t.Errorf("floor must-assertions = %q, want %q", musts, wantMust)
	}
	if !slices.Equal(mustNots, wantMustNot) {
		t.Errorf("floor must-not-assertions = %q, want %q", mustNots, wantMustNot)
	}
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		exclusions []string
		added      []string
	}{
		{name: "no exclusions add nothing"},
		{
			name:       "a No entry appends its assertion",
			exclusions: []string{"No money moves without a ledger row."},
			added:      []string{"The change does what this entry rules out: No money moves without a ledger row."},
		},
		{
			name:       "entries append in order after the conformance's own must_nots",
			exclusions: []string{"No retries past the budget.", "No writes outside the epic's directory."},
			added: []string{
				"The change does what this entry rules out: No retries past the budget.",
				"The change does what this entry rules out: No writes outside the epic's directory.",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Generate(mergedDefaults(t), tc.exclusions)
			want := mergedDefaults(t)
			conformance := conformanceIndex(t, want)
			want[conformance].MustNot = append(want[conformance].MustNot, tc.added...)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Generate =\n%+v\nwant\n%+v", got, want)
			}
		})
	}
}

func TestGenerateDisabledConformance(t *testing.T) {
	t.Parallel()
	rs := mergedDefaults(t)
	conformance := conformanceIndex(t, rs)
	rs[conformance].Enabled = false
	want := mergedDefaults(t)
	want[conformance].Enabled = false
	if got := Generate(rs, []string{"No money moves without a ledger row."}); !reflect.DeepEqual(got, want) {
		t.Errorf("Generate on a disabled conformance =\n%+v\nwant\n%+v", got, want)
	}
}

func TestGenerateLeavesInputAlone(t *testing.T) {
	t.Parallel()
	rs := mergedDefaults(t)
	conformance := conformanceIndex(t, rs)
	n := len(rs[conformance].MustNot)
	// A must_not slice with spare capacity: an append in place would write past its length.
	backing := make([]string, n, n+2)
	copy(backing, rs[conformance].MustNot)
	rs[conformance].MustNot = backing
	want := mergedDefaults(t)
	want[conformance].MustNot = slices.Clone(backing)
	Generate(rs, []string{"No money moves without a ledger row.", "No retries past the budget."})
	if !reflect.DeepEqual(rs, want) {
		t.Errorf("Generate changed its input =\n%+v\nwant\n%+v", rs, want)
	}
	if spare := backing[:cap(backing)]; spare[n] != "" {
		t.Errorf("Generate wrote %q past the input's must_not", spare[n])
	}
}

// TestReviewerRolesPromptsTightened: the default reviewers' role texts leave the verdict instruction's report paragraph
// to the shared verdict schema, and keep the report sentence each role adds.
func TestReviewerRolesPromptsTightened(t *testing.T) {
	t.Parallel()
	const reportSentence = "Report your findings in the gate's verdict schema."
	roles := []struct {
		name      string
		prompt    string
		sentences []string
	}{
		{name: "floor", prompt: floorRole, sentences: []string{reportSentence}},
		{name: "conformance", prompt: conformanceRole, sentences: []string{reportSentence}},
		{name: "integration", prompt: integrationRole, sentences: []string{reportSentence}},
		{name: "security", prompt: securityRole, sentences: []string{
			reportSentence,
			"For each security, data-loss or resource claim, fill precondition and consequence.",
		}},
	}
	t.Run("no reviewer role file repeats the verdict instruction's report paragraph", func(t *testing.T) {
		t.Parallel()
		repeated := []string{
			"Give each declared assertion one result",
			"Put anything else you notice in observations",
			"Put the observations in observations",
			"For a security or data-loss claim, fill precondition and consequence",
		}
		for _, role := range roles {
			for _, phrase := range repeated {
				if strings.Contains(role.prompt, phrase) {
					t.Errorf("%s: role text repeats the verdict instruction: contains %q", role.name, phrase)
				}
			}
		}
	})
	t.Run("each reviewer role file keeps its role-specific report sentence", func(t *testing.T) {
		t.Parallel()
		for _, role := range roles {
			for _, sentence := range role.sentences {
				if !strings.Contains(role.prompt, sentence) {
					t.Errorf("%s: role text does not say %q", role.name, sentence)
				}
			}
		}
	})
}

// TestReviewersHaveNoRepository_DefaultsNameFiveReviewersAndSetNoGateOutput: orrery's defaults name the five
// reviewers that judge any repository, and none of them sets gate_output, which a project's own reviewer sets for the
// gate output.
func TestReviewersHaveNoRepository_DefaultsNameFiveReviewersAndSetNoGateOutput(t *testing.T) {
	t.Parallel()
	entries := Defaults()
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
		if entry.GateOutput != nil {
			t.Errorf("default %s sets gate_output, want no default to", entry.Name)
		}
	}
	want := []string{"floor", "conformance", "integration", "security", "release"}
	if !slices.Equal(names, want) {
		t.Errorf("Defaults() names = %v, want %v", names, want)
	}
}

// TestReviewersHaveNoRepository_ProjectWithoutReviewersMergesNoGateOutputReviewer: a project file with no [[reviewers]]
// merged over the defaults leaves the five defaults, and no reviewer of them sets gate_output or is test_parsimony.
func TestReviewersHaveNoRepository_ProjectWithoutReviewersMergesNoGateOutputReviewer(t *testing.T) {
	t.Parallel()
	const invented = "[gates.synthetic]\nargv = [\"/opt/synthetic/check\"]\nlimit = 60\n"
	project, err := ParseProject("synthetic/.orrery/project.toml", []byte(invented))
	if err != nil {
		t.Fatalf("ParseProject: %v", err)
	}
	merged, err := Merge(Defaults(), project)
	if err != nil {
		t.Fatalf("Merge(Defaults(), project): %v", err)
	}
	names := make([]string, 0, len(merged))
	for _, rev := range merged {
		names = append(names, rev.Name)
		if rev.GateOutput {
			t.Errorf("reviewer %s sets gate_output, want none to", rev.Name)
		}
		if rev.Name == "test_parsimony" {
			t.Errorf("a repository with no [[reviewers]] merges a test_parsimony reviewer")
		}
	}
	want := []string{"floor", "conformance", "integration", "security", "release"}
	if !slices.Equal(names, want) {
		t.Errorf("merged reviewers = %v, want %v", names, want)
	}
}

// TestReviewersHaveNoRepository_NoEngineFileHoldsBudgetLines: no non-test Go file under internal/ or cmd/ holds a
// test-budget line prefix, the check-changed line or the Test cost heading, which only a project's own reviewer reads
// from the gate output. A failure names each file that holds one.
func TestReviewersHaveNoRepository_NoEngineFileHoldsBudgetLines(t *testing.T) {
	t.Parallel()
	needles := []string{"test-budget: ", "check-changed: OK after ", `"Test cost`}
	root := filepath.Join("..", "..")
	scanned := 0
	var held []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			for _, needle := range needles {
				if strings.Contains(string(data), needle) {
					held = append(held, path+" holds "+needle)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", dir, err)
		}
	}
	if scanned == 0 {
		t.Fatalf("scanned no non-test Go file under internal/ or cmd/")
	}
	for _, h := range held {
		t.Errorf("%s", h)
	}
}

func TestIndependentScopeReview(t *testing.T) {
	t.Parallel()
	for _, r := range mergedDefaults(t) {
		if r.Name == "conformance" || r.Name == "release" {
			if !strings.Contains(strings.Join(r.MustNot, " "), "owner agreement") {
				t.Errorf("%s lacks scope refusal", r.Name)
			}
		}
		if r.Name == "conformance" && r.Model != "claude-fable-5-2[1m]" ||
			r.Name == "security" && r.Model != "claude-opus-5-6[1m]" {
			t.Errorf("%s uses %s", r.Name, r.Model)
		}
	}
}

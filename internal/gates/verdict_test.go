package gates

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// verdictGate is a synthetic agent gate: two musts, then one must not, with a 90 second limit.
func verdictGate() Gate {
	return Gate{
		Name:  "alpha",
		Agent: "reviewer",
		Limit: 90 * time.Second,
		Assertions: []Assertion{
			{Text: "first", Kind: KindMust},
			{Text: "second", Kind: KindMust},
			{Text: "third", Kind: KindMustNot},
		},
	}
}

// inOrder fails the test unless each part appears in s after the part before it.
func inOrder(t *testing.T, s string, parts ...string) {
	t.Helper()
	at := 0
	for _, part := range parts {
		i := strings.Index(s[at:], part)
		if i < 0 {
			t.Fatalf("prompt lacks %q after offset %d:\n%s", part, at, s)
		}
		at += i + len(part)
	}
}

// TestVerdictSchemaResultsRequireResultAndEvidenceOnly: a result is read as the assertion at its position, so it needs
// only its result and evidence. Its assertion text and kind are allowed but not required, and the kind is any string.
func TestVerdictSchemaResultsRequireResultAndEvidenceOnly(t *testing.T) {
	var schema struct {
		Properties struct {
			Results struct {
				Items struct {
					Required   []string `json:"required"`
					Properties map[string]struct {
						Enum []string `json:"enum"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"results"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(VerdictSchema), &schema); err != nil {
		t.Fatalf("VerdictSchema is not JSON: %v", err)
	}
	items := schema.Properties.Results.Items
	required := slices.Clone(items.Required)
	slices.Sort(required)
	if want := []string{"evidence", "result"}; !slices.Equal(required, want) {
		t.Errorf("results items require %v, want %v", items.Required, want)
	}
	for _, field := range []string{"assertion", "kind"} {
		property, ok := items.Properties[field]
		if !ok {
			t.Errorf("results items do not admit %q", field)
		}
		if len(property.Enum) != 0 {
			t.Errorf("results item %q is held to %v, want any string", field, property.Enum)
		}
	}
}

// TestVerdictInstructionLetsTheEngineFillAssertions: the instruction tells the agent that each result is read by its
// position and that the engine fills in the assertion's text and kind, and no longer tells it to copy them.
func TestVerdictInstructionLetsTheEngineFillAssertions(t *testing.T) {
	for _, term := range []string{"read as the assertion at its position", "the engine fills in its assertion text and kind"} {
		if !strings.Contains(verdictInstruction, term) {
			t.Errorf("instruction does not say %q", term)
		}
	}
	if strings.Contains(verdictInstruction, "Copy the assertion's text exactly") {
		t.Errorf("instruction still tells the agent to copy the assertion's text:\n%s", verdictInstruction)
	}
}

func TestPromptShowsInstructionGateLimitAssertionsThenCaller(t *testing.T) {
	got := Prompt(verdictGate(), "CALLER PROMPT")
	if !strings.HasPrefix(got, verdictInstruction) {
		t.Errorf("prompt does not open with the instruction:\n%s", got)
	}
	inOrder(t, got,
		verdictInstruction,
		"Gate: alpha",
		"Limit: 90 seconds",
		"1. must: first",
		"2. must: second",
		"3. must not: third",
		"CALLER PROMPT",
	)
	if !strings.HasSuffix(got, "CALLER PROMPT") {
		t.Errorf("prompt does not end with the caller's prompt:\n%s", got)
	}
}

func TestPromptWithEmptyCallerEndsWithAssertions(t *testing.T) {
	got := Prompt(verdictGate(), "")
	if !strings.HasSuffix(got, "3. must not: third") {
		t.Errorf("prompt does not end with the last assertion:\n%q", got)
	}
}

// TestJudgeCarryAgentGateInstructionNoStrictReading: every agent gate's prompt opens with the verdict instruction, which
// no longer tells the agent to take an assertion at its strictest reading.
func TestJudgeCarryAgentGateInstructionNoStrictReading(t *testing.T) {
	got := Prompt(verdictGate(), "")
	if !strings.HasPrefix(got, verdictInstruction) {
		t.Errorf("prompt does not open with the verdict instruction:\n%s", got)
	}
	for _, term := range []string{"strictly", "strict meaning", "looser reading"} {
		if strings.Contains(got, term) {
			t.Errorf("prompt contains %q:\n%s", term, got)
		}
	}
}

// TestVerdictInstructionSaysHowTestRunsAreCarriedOut: the instruction tells the agent that the engine runs its test
// runner requests and sends their output back to judge again, and that a request made again reruns it until two of its
// runs show the same output.
func TestVerdictInstructionSaysHowTestRunsAreCarriedOut(t *testing.T) {
	for _, term := range []string{
		"The engine runs each request with sh -c at the root of a fresh worktree at that revision",
		"sends you each one's exit and output", "Judge again with them",
		"make the same request again: it runs again, until two of its runs at the same revision show the same output",
	} {
		if !strings.Contains(verdictInstruction, term) {
			t.Errorf("instruction does not say %q", term)
		}
	}
}

func TestVerdictInstructionCarriesJudgingRules(t *testing.T) {
	for _, term := range []string{"holds", "fails", "undetermined", "citation", "observations", "missing_evidence", "edit", "blocked", "test_runner_requests"} {
		if !strings.Contains(verdictInstruction, term) {
			t.Errorf("instruction does not mention %q", term)
		}
	}
}

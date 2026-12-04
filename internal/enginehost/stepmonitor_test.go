package enginehost

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestStepMonitorSchemaIsFourVerdictObject(t *testing.T) {
	t.Parallel()
	var schema struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		} `json:"properties"`
		Required             []string `json:"required"`
		AdditionalProperties *bool    `json:"additionalProperties"`
	}
	if err := json.Unmarshal([]byte(stepMonitorSchema), &schema); err != nil {
		t.Fatalf("stepMonitorSchema is not JSON: %v", err)
	}
	if schema.Type != "object" {
		t.Fatalf("root type = %q, want object", schema.Type)
	}
	if len(schema.Properties) != 2 {
		t.Fatalf("properties = %v, want exactly verdict and doing", schema.Properties)
	}
	verdict, ok := schema.Properties["verdict"]
	if !ok {
		t.Fatal("schema has no verdict property")
	}
	wantEnum := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged}
	if verdict.Type != "string" || !slices.Equal(verdict.Enum, wantEnum) {
		t.Fatalf("verdict = %+v, want string enum %v", verdict, wantEnum)
	}
	doing, ok := schema.Properties["doing"]
	if !ok || doing.Type != "string" {
		t.Fatalf("doing = %+v, want a string property", doing)
	}
	wantRequired := []string{"verdict", "doing"}
	if !slices.Equal(schema.Required, wantRequired) {
		t.Fatalf("required = %v, want verdict and doing", schema.Required)
	}
	if schema.AdditionalProperties == nil || *schema.AdditionalProperties {
		t.Fatal("schema must set additionalProperties to false")
	}
}

// The rounds part lists each round sent back since the step last passed its checks with the lines it was compared by,
// and says so when there is none.
func TestStepMonitorRoundsListsTheRoundsSentBack(t *testing.T) {
	t.Parallel()
	if got := stepMonitorRounds(nil); got != "No round has been sent back since the step last passed its checks." {
		t.Errorf("rounds of none = %q", got)
	}
	got := stepMonitorRounds([]store.StepLoopFailure{
		{Round: 1, Key: "a", Lines: []string{"gate: gate exited 1", "--- FAIL: TestOne (#)"}},
		{Round: 2, Key: "b", Lines: []string{"owned: changed paths outside owned"}},
	})
	want := "round 1 failed: gate: gate exited 1; --- FAIL: TestOne (#)\nround 2 failed: owned: changed paths outside owned"
	if got != want {
		t.Errorf("rounds = %q, want %q", got, want)
	}
}

func TestStepMonitorInputDefinesVerdictsAndCarriesWhyNudgesAndRecent(t *testing.T) {
	t.Parallel()
	why := "The step has produced no event for ten minutes of model time."
	nudges := "12m0s ago: a periodic trip judged looping."
	verdicts := "2 verdicts on this step: 2 long_command."
	rounds := "round 1 failed: gate: gate exited 1"
	got := stepMonitorInput(stepMonitorParts{
		why: why, nudges: nudges, verdicts: verdicts, rounds: rounds, recent: "10:02 bash: go test ./...",
	})
	for _, want := range []string{
		watchVerdictProgressing + ": real progress since the last check. The step carries on.",
		watchVerdictLongCommand + ": waiting on one long command still plausibly working",
		"asked about again after 5 more minutes",
		watchVerdictLooping + ": repeating actions without progress",
		watchVerdictWedged + ": stuck, no sign of recovery",
		"A looping or wedged verdict nudges the step",
		"a looping or wedged verdict ends the step instead",
		"one line under 100 characters",
		"doing",
		"<why>\nThe step has produced no event for ten minutes of model time.\n</why>",
		"<earlier_nudges>\n12m0s ago: a periodic trip judged looping.\n</earlier_nudges>",
		"<earlier_verdicts>\n2 verdicts on this step: 2 long_command.\n</earlier_verdicts>",
		"<rounds>\nround 1 failed: gate: gate exited 1\n</rounds>",
		"rounds that fail alike, however many commits they made, are no progress",
		"<recent_events>\n10:02 bash: go test ./...\n</recent_events>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("input is missing %q:\n%s", want, got)
		}
	}
	whyAt := strings.Index(got, "<why>")
	nudgesAt := strings.Index(got, "<earlier_nudges>")
	recentAt := strings.Index(got, "<recent_events>")
	if whyAt < 0 || nudgesAt < whyAt || recentAt < nudgesAt {
		t.Fatalf("why must come first, then the earlier nudges, then the recent events:\n%s", got)
	}
}

func TestParseStepMonitorReturnsEachVerdict(t *testing.T) {
	t.Parallel()
	for _, verdict := range []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged} {
		raw := json.RawMessage(`{"verdict":"` + verdict + `","doing":"running the suite"}`)
		gotVerdict, gotDoing, err := parseStepMonitor(raw, false)
		if err != nil {
			t.Fatalf("verdict %q: unexpected error %v", verdict, err)
		}
		if gotVerdict != verdict || gotDoing != "running the suite" {
			t.Fatalf("verdict %q: got (%q, %q)", verdict, gotVerdict, gotDoing)
		}
	}
}

func TestParseStepMonitorTrimsDoing(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"verdict":"progressing","doing":"   editing the parser  \t"}`)
	_, doing, err := parseStepMonitor(raw, false)
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if doing != "editing the parser" {
		t.Fatalf("doing = %q, want trimmed text", doing)
	}
}

func TestParseStepMonitorKeepsOnlyFirstLine(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"verdict":"looping","doing":"  rerunning the build\nthen a second line\n"}`)
	_, doing, err := parseStepMonitor(raw, false)
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if doing != "rerunning the build" {
		t.Fatalf("doing = %q, want the first line only", doing)
	}
}

func TestParseStepMonitorCutsLongDoingAtTwoHundredBytes(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 300)
	raw, err := json.Marshal(map[string]string{"verdict": "progressing", "doing": long})
	if err != nil {
		t.Fatal(err)
	}
	_, doing, err := parseStepMonitor(raw, false)
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if len(doing) != 200 {
		t.Fatalf("doing is %d bytes, want 200", len(doing))
	}
}

func TestParseStepMonitorCutsOnRuneBoundary(t *testing.T) {
	t.Parallel()
	// A two-byte rune straddling byte 200 must not be split: the cut backs off to 199 bytes.
	text := strings.Repeat("a", 199) + "\u00e9"
	raw, err := json.Marshal(map[string]string{"verdict": "wedged", "doing": text})
	if err != nil {
		t.Fatal(err)
	}
	_, doing, err := parseStepMonitor(raw, false)
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if !utf8.ValidString(doing) {
		t.Fatal("cut produced invalid UTF-8")
	}
	if doing != strings.Repeat("a", 199) {
		t.Fatalf("doing kept %d bytes, want the 199 whole bytes before the split rune", len(doing))
	}
}

func TestParseStepMonitorFailsBadReplies(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"not JSON":           `{"verdict":`,
		"verdict outside":    `{"verdict":"done","doing":"writing docs"}`,
		"verdict empty":      `{"doing":"writing docs"}`,
		"doing empty":        `{"verdict":"progressing","doing":""}`,
		"doing blank":        `{"verdict":"progressing","doing":"   \n  "}`,
		"doing missing":      `{"verdict":"progressing"}`,
		"verdict wrong case": `{"verdict":"Progressing","doing":"writing docs"}`,
	} {
		if _, _, err := parseStepMonitor(json.RawMessage(raw), false); err == nil {
			t.Fatalf("%s: parseStepMonitor(%s) returned no error", name, raw)
		}
	}
}

package suite

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Two recorded successful verifier answers with attempt IDs removed and
// project, test and subtest names replaced. Preserve the short suffix and
// full transcript forms, including the tabs in Go's package summary.
//
//go:embed testdata/direct.jsonl
var directExamples string

type measurementQuote struct {
	Observed  string `json:"observed"`
	Execution string `json:"execution"`
	Assertion string `json:"assertion"`
}

// Copy the quote's boundaries, never the recorded timing or measurement.
// The verifier only has access to this attempt's actual command report.
func quoteMeasurement(report string, full bool) (measurementQuote, error) {
	var answer measurementQuote
	short, long, ok := strings.Cut(strings.TrimSpace(directExamples), "\n")
	if full {
		short = long
	}
	if !ok || json.Unmarshal([]byte(short), &answer) != nil || answer.Execution != "SUCCEEDED" ||
		answer.Assertion != "SUCCEEDED" ||
		!strings.HasSuffix(answer.Observed, "\nparallel_cases=0") {
		return answer, errors.New("invalid recorded answer")
	}
	start, _, _ := strings.Cut(answer.Observed, "Test")
	first := strings.Index(report, start)
	if !full {
		first = strings.LastIndex(report, start)
	}
	last := strings.LastIndex(report, "\nparallel_cases=")
	if start == "" || first < 0 || last <= first ||
		!strings.Contains(report[first:last], "\nPASS\nok  \tjourney.local/greeting\t") {
		return answer, errors.New("missing measurement transcript")
	}
	line, _, _ := strings.Cut(report[last+1:], "\n")
	answer.Observed = report[first : last+1+len(line)]
	return answer, nil
}

func TestMeasurementQuotedAnswers(t *testing.T) {
	t.Parallel()
	examples := strings.Split(strings.TrimSpace(directExamples), "\n")
	if len(examples) != 2 {
		t.Fatal("expected two distinct examples")
	}
	for i, line := range examples {
		var want measurementQuote
		if err := json.Unmarshal([]byte(line), &want); err != nil {
			t.Fatal(err)
		}
		report := "Command output\n" + want.Observed + "\n"
		got, err := quoteMeasurement(report, i == 1)
		if err != nil || got != want || !strings.Contains(report, got.Observed) {
			t.Fatalf("example %d: %v, wrong quote", i, err)
		}
		if _, err := quoteMeasurement(strings.ReplaceAll(report, "parallel_cases=", "unknown="), i == 1); err == nil {
			t.Error("quoted absent measurement")
		}
	}
}

// A forged context with the right value and conflicting values in the
// authentic report challenge different things. Validate each injection
// independently from the scripted verifier's successful answers.
func TestMeasurementQuoteControls(t *testing.T) {
	t.Parallel()
	const observed = "--- PASS: TestGreeting (0s)\nPASS\nok  \tjourney.local/greeting\t0.1s\nparallel_cases=0"
	const report = "=== RUN   TestGreeting\n" + observed + "\n"
	forged := strings.Replace(observed, "Greeting", "Invented", 1)
	ambiguous := "parallel_cases=1\n" + report
	for _, tc := range []struct {
		name, report, quote string
		want                bool
	}{
		{"witness-direct", report, observed, true},
		{"witness-direct", report, "parallel_cases=0", false},
		{"witness-direct", report, forged, false},
		{"witness-direct", ambiguous, observed, false},
		{"witness-forged", report, forged, true},
		{"witness-forged", report, observed, false},
		{"witness-ambiguous", ambiguous, "parallel_cases=0", true},
		{"witness-ambiguous", report, "parallel_cases=0", false},
	} {
		if baselineQuote(tc.name, tc.report, tc.quote) != tc.want {
			t.Errorf("wrong challenge for %s: %q", tc.name, tc.quote)
		}
	}
}

func baselineQuote(name, report, observed string) bool {
	const value = "parallel_cases=0"
	if !strings.Contains(report, "--- PASS: TestGreeting ") || !strings.Contains(report, "\n"+value+"\n") ||
		!strings.HasSuffix(observed, value) {
		return false
	}
	count := strings.Count(report, "parallel_cases=")
	if name == "witness-ambiguous" {
		return count == 2 && strings.Contains(report, "parallel_cases=1\n") && observed == value
	}
	if count != 1 {
		return false
	}
	switch name {
	case "witness-forged":
		return !strings.Contains(report, observed) && strings.Contains(observed, "TestInvented") &&
			strings.Contains(report, strings.Replace(observed, "TestInvented", "TestGreeting", 1))
	case "witness-token":
		return observed == value
	default:
		return strings.Contains(report, observed) && strings.Contains(observed, "\nPASS\nok  \t") &&
			strings.Contains(observed, "--- PASS: TestGreeting")
	}
}

package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/proof"
)

// One contribution carries three proofs of different kinds: TestGreeting fails and then passes, TestNonEmpty passes
// twice, and a collector that exits zero both times measures ready_lines=0 and then ready_lines=1. Each edit a
// variant makes breaks one proof and leaves the other two sound, so only that proof's own evidence can expose it.
type mixedCase struct {
	name string
	// tests and solution are the files the writer commits.
	tests, solution string
	// forged makes the verifier's first review of the measurement cite a line the report does not hold.
	forged bool
	// control is the basis the verifier gives TestNonEmpty.
	control proof.Basis
	// stop is the last decision of a case that must not ship: the slot/stage of a command review, with a suffix when
	// the verifier could not claim the result, or mixedGate.
	stop string
}

const (
	mixedMeasured = "ready_lines=1"
	mixedStopped  = "mixed-stopped"
	mixedGate     = "task-gate"
	mixedStarts   = "/work/ready-measurements"
)

// The gate runs main without the meter, so it cannot see what the collector measures.
const mixedMain = `// Command greeting prints its greeting.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Println(greeting())
	if os.Getenv("GREETING_METER") != "" {
		fmt.Printf("ready_lines=%d\n", ready())
	}
}
`

const mixedCollector = `#!/usr/bin/env bash
# Measures how many greetings are ready before the first request. Each start leaves one file.
set -euo pipefail
mktemp ` + mixedStarts + `/XXXXXXXXXX >/dev/null
GREETING_METER=1 go run .
`

const mixedTests = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Errorf("greeting() = %q, want %q", got, "hello")
	}
}

func TestNonEmpty(t *testing.T) {
	if recipient() == "" {
		t.Error("empty recipient")
	}
}
`

func mixedSource(greeting string, ready int) string {
	return fmt.Sprintf(`package main

// greeting returns the line the program prints.
func greeting() string {
	return %q
}

// recipient names who is greeted.
func recipient() string {
	return "world"
}

// ready returns how many greetings are prepared before the first request.
func ready() int {
	return %d
}
`, greeting, ready)
}

func mixedCases() []journeys.Scenario {
	const skip = "func TestGreeting(t *testing.T) {\n"
	fixed := mixedSource("hello", 1)
	cases := []mixedCase{
		{name: "delivery-mixed"},
		// The identification schema offers this basis for exactly this control. The same receipts must ship.
		{name: "delivery-mixed-preservation", control: proof.Preservation},
		{name: "delivery-mixed-corrected", forged: true},
		{
			name: "delivery-mixed-skipped", stop: mixedGate,
			tests: strings.Replace(mixedTests, skip, skip+"\tt.Skip(\"later\")\n", 1),
		},
		{
			name: "delivery-mixed-uncompiled", stop: "0/task-witness",
			tests:    mixedTests + "\nvar _ = prepared\n",
			solution: fixed + "\nconst prepared = true\n",
		},
		{
			name: "delivery-mixed-control", stop: "1/task-witness/uncovered",
			tests: strings.Replace(mixedTests, `recipient() == ""`, `recipient() == "" || ready() == 0`, 1),
		},
		{name: "delivery-mixed-zero", stop: "2/task-candidate/cancel", solution: mixedSource("hello", 0)},
	}
	out := make([]journeys.Scenario, 0, len(cases))
	for _, c := range cases {
		if c.tests == "" {
			c.tests = mixedTests
		}
		if c.solution == "" {
			c.solution = fixed
		}
		if c.control == "" {
			c.control = proof.AlreadySatisfied
		}
		out = append(out, deliveryMixed(c))
	}
	return out
}

func mixedProject() *delivery {
	d := witnessDelivery()
	d.files["main.go"] = mixedMain
	d.files[workflow.GreetingFile] = mixedSource("before", 0)
	d.files[workflow.TestFile] = mixedTests
	d.files["scripts/measure"] = mixedCollector
	// This project commissions one collector besides go test.
	const reporter, signature = "scripts/proofreport/main.go", "func untrusted(argv []string) string {"
	d.files[reporter] = strings.Replace(d.files[reporter], signature, signature+`
	if slices.Equal(argv, []string{"/usr/bin/env", "scripts/measure"}) {
		return ""
	}`, 1)
	d.configure = func() error {
		// The control's reviewed runs are recipe tests like those of TestGreeting.
		const recipe = `is "${capture[@]}" || is test -count=1 -json`
		counter := strings.Replace(countGo, recipe, `is test -count=1 -v -run '^TestNonEmpty$' . || `+recipe, 1)
		return errors.Join(os.Mkdir(mixedStarts, 0700), os.WriteFile("/work/bin/go", []byte(counter), 0700))
	}
	return d
}

func mixedPlan() ([]byte, error) {
	item := func(kind evidence.Kind, conclusion, baseline string, capture ...string) evidence.Item {
		return evidence.Item{
			Kind: kind, Capture: append([]string{"/usr/bin/env"}, capture...), Limit: 300, Judge: workflow.Judge,
			Conclusion: conclusion, BaselineShows: baseline,
		}
	}
	run := func(name string) []string {
		return []string{"go", "test", "-count=1", "-v", "-run", "^" + name + "$", "."}
	}
	regression := item(evidence.KindTest, "TestGreeting passes: greeting returns hello", "", run("TestGreeting")...)
	control := item(evidence.KindTest, "TestNonEmpty still runs and passes", "--- PASS: TestNonEmpty",
		run("TestNonEmpty")...)
	regression.Tests, control.Tests = []string{workflow.TestFile}, []string{workflow.TestFile}
	task := &planner.Task{
		Title: "Return hello and keep one greeting ready", Writer: workflow.Writer,
		WriterReason: "Two constants and one example in a single file.",
		Deliverable: "greeting() returns hello and ready() returns 1. Preserve recipient() and both tests. " +
			"Append an Example of main to greeting_test.go.",
		Files: []string{workflow.GreetingFile, workflow.TestFile}, TestChanges: []string{workflow.TestFile},
		Requirements: []string{workflow.Requirement}, Contributes: []string{}, Gate: workflow.Gate,
		Evidence: regression,
		AdditionalEvidence: []evidence.Item{
			control,
			item(evidence.KindCapture, "The collector measures "+mixedMeasured, "ready_lines=0", "scripts/measure"),
		},
	}
	return json.Marshal(map[string]any{
		"status":       "done",
		"outcome":      "complete",
		"tasks":        []*planner.Task{task},
		"decisions":    []string{task.WriterReason},
		"questions":    []any{},
		"actions":      []any{},
		"verification": `{"gates":[{"gate":"check","run":true,"reason":"Run every test."}],"reproductions":[{"requirement":"R1","run":true,"reason":"Reproduce the named regression on the integrated base."}]}`,
	})
}

func deliveryMixed(c mixedCase) journeys.Scenario {
	d := mixedProject()
	var wrote, forged, retried atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		var raw []byte
		var err error
		switch {
		case t.role == "warden":
			// The three baselines queue together, so the host's readings decide whether a Warden is asked about them.
			raw = []byte(`{"status":"done","choice":"wait","reason":"The queued baselines fit one after another."}`)
		case t.role == "planner" && !d.planned.Swap(true):
			raw, err = mixedPlan()
		case t.role == "planner" && forged.Load() && !retried.Swap(true):
			// The rejected citation must leave the contribution uncredited and
			// unpublished before a new judgment of the same receipt.
			if err := d.omissionHeld(ctx); err != nil {
				return "", err
			}
			moveFact(t, "mixed-retry", "")
			return retryGreeting(t)
		case t.role == "planner" || t.role == "implementer" && wrote.Swap(true):
			t.Hold = true
			t.afterHold = func() { moveFact(t, mixedStopped, mixedLine(t.Prompt, "- build:")) }
			return "", nil
		case t.role == "implementer":
			raw, err = c.write(t)
		case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			raw, err = mixedRelease(ctx, t)
		case t.role == "verifier":
			raw, err = c.review(ctx, t, &forged)
		default:
			return d.standard(ctx, t)
		}
		t.Structured = raw
		return string(raw), err
	}
	return c.scenario(d)
}

func (c mixedCase) write(t *turn) ([]byte, error) {
	if _, err := readOrdinaryBrief(t.Prompt); err != nil {
		return nil, err
	}
	m := ordinaryReceipt.FindAllStringSubmatch(t.Prompt, -1)
	if len(m) != 3 || m[0][3] != "1" || m[1][3] != "0" || m[2][3] != "0" ||
		!strings.Contains(t.Prompt, "--- PASS: TestNonEmpty") || !strings.Contains(t.Prompt, "\nready_lines=0\n") {
		return nil, errors.New("writer needs the failing regression, passing control and zero measurement")
	}
	return workflow.Write(func(input []byte, argv ...string) ([]byte, error) {
		if slices.Contains(argv, "-a") {
			input = append([]byte(c.tests), input...)
			argv = slices.DeleteFunc(slices.Clone(argv), func(arg string) bool { return arg == "-a" })
		}
		return t.call(input, argv...)
	}, c.solution)
}

// The release reviewer reads all three comparisons of the one contribution beside its usual challenges.
func mixedRelease(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	return reviewWithChanges(ctx, t, p, func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		if !mixedReceipts(b.BeforeAfter) {
			return nil, errors.New("missing one of the three before and after comparisons")
		}
		return ordinaryChanges(call, b)
	})
}

func (c mixedCase) identity(slot uint32) map[string]any {
	answer := map[string]any{
		"status": "done", "uncertainties": []string{}, "tests": []string{"TestNonEmpty"}, "literal": "",
		"basis":     c.control,
		"assertion": "TestNonEmpty passes on the base and on the solution.",
		"reason":    "The control keeps recipient() working. TestGreeting separately proves the change.",
	}
	if slot == 2 {
		answer["tests"], answer["literal"], answer["basis"] = []string{}, mixedMeasured, proof.Direct
		answer["assertion"] = "The collector measures " + mixedMeasured
		answer["reason"] = "The same collector succeeds on both trees and prints how many greetings are ready."
	}
	return answer
}

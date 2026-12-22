package suite

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
)

func directCase(name string) journeys.Scenario {
	d := measurementProject(name == "witness-ambiguous")
	var wrote, retried atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		var raw []byte
		var err error
		switch t.role {
		case "director":
			if name == "witness-pause" && strings.Contains(t.Prompt, "paused the epic") {
				moveFact(t, "measurement-paused", "")
				return "Paused while the direct proof was being reviewed.", nil
			}
			return d.standard(ctx, t)
		case "planner":
			switch {
			case !d.planned.Swap(true):
				raw, err = measurementPlan()
			case !wrote.Load() && satisfiedNote.MatchString(t.Prompt) && !retried.Swap(true):
				moveFact(t, "baseline-reassessed", "")
				return retryMeasurement(t)
			case measurementChallenge(name) && wrote.Load():
				t.Hold = true
				t.afterHold = func() { moveFact(t, "measurement-blocked", "") }
				return "", nil
			case wrote.Load() && name != "witness-pause":
				t.Hold = true
				t.afterHold = func() { moveFact(t, "unexpected-replan", "") }
				return "", nil
			default:
				moveFact(t, "unexpected-replan", "")
				return "", errors.New("unexpected replanning")
			}
		case "implementer":
			if wrote.Swap(true) {
				moveFact(t, "writer-repeated", "")
				return "", errors.New("extra writer")
			}
			raw, err = measurementWrite(t)
		case "verifier":
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			switch {
			case ordinaryReviewPrompt(t.Prompt):
				p, parseErr := parseOrdinaryReview(t.Prompt)
				if parseErr != nil {
					return "", parseErr
				}
				raw, err = reviewWithChanges(ctx, t, p, measurementChanges)
			case strings.Contains(t.Prompt, witnessAsk):
				moveFact(t, "identify-direct", "")
				raw, err = json.Marshal(
					map[string]any{
						"status":        "done",
						"reason":        "Measure the number of paused subtests on each unchanged tree.",
						"uncertainties": []string{},
						"assertion":     "Both TestGreeting cases opt into parallel scheduling.",
						"tests":         []string{"TestGreeting"},
						"literal":       "parallel_cases=2",
						"basis":         "direct",
					},
				)
			case strings.Contains(t.Prompt, commandReport):
				raw, err = directAnswer(ctx, t, name)
			default:
				raw, err = taskReview(ctx, t)
			}
		default:
			return "", errors.New("unexpected participant")
		}
		if err != nil {
			moveFact(t, "measurement-"+t.role+"-error", "")
			return "", err
		}
		t.Structured = raw
		return string(raw), nil
	}
	return measurementScenario(d, name)
}

func retryMeasurement(t *turn) (string, error) {
	const why = "A passing command measured zero parallel cases. Keep the baseline and implement the requested two."
	var err error
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "decisions": []string{why}, "tasks": []any{},
		"questions": []any{},
		"actions":   []map[string]string{{"kind": "retry_task", "args": `{"task":1}`, "reason": why}},
	})
	return string(t.Structured), err
}

func directAnswer(ctx context.Context, t *turn, name string) ([]byte, error) {
	_, data, _ := strings.Cut(t.Prompt, "\nEvidence ")
	var w struct {
		Path, Basis, Report, Instructions string
		Current, Complete                 bool
	}
	if err := json.Unmarshal([]byte(data), &w); err != nil {
		return nil, err
	}
	if !w.Current || !w.Complete || w.Basis != "direct" || !strings.Contains(w.Instructions, "Inner command exit 0.") {
		moveFact(t, "invalid-direct", "")
		return nil, errors.New("incomplete direct evidence")
	}
	if w.Path != "task-witness" && w.Path != "task-candidate" {
		return nil, errors.New("unexpected direct proof stage")
	}
	value := "parallel_cases=0"
	if w.Path == "task-candidate" {
		if measurementChallenge(name) {
			t.Hold = true
			t.afterHold = func() { moveFact(t, "unsafe-candidate", "") }
			return nil, nil
		}
		value = "parallel_cases=2"
	}
	report := strings.TrimSpace(w.Report)
	if !strings.Contains(report, "--- PASS: TestGreeting ") || !strings.Contains(report, value) {
		moveFact(t, "missing-measurement", "")
		return nil, errors.New("incorrect scheduling measurement")
	}
	quote, err := quoteMeasurement(report, w.Path == "task-candidate")
	if err != nil {
		moveFact(t, "quote-error", "")
		return nil, err
	}
	switch name {
	case "witness-token":
		quote.Observed = value
	case "witness-forged":
		quote.Observed = strings.Replace(quote.Observed, "PASS: TestGreeting", "PASS: TestInvented", 1)
	case "witness-ambiguous":
		if !strings.Contains(report, "parallel_cases=1") {
			return nil, errors.New("missing second measurement")
		}
		quote.Observed = value
	}
	ruling, err := json.Marshal(
		map[string]any{
			"status":          "done",
			"uncertainties":   []string{},
			"execution":       quote.Execution,
			"assertion":       quote.Assertion,
			"executionReason": "The command exited zero.",
			"assertionReason": "The scheduler measured " + value,
			"observed":        quote.Observed,
			"relevant":        true,
			"unweakened":      true,
		},
	)
	if err != nil {
		return nil, err
	}
	answer, err := witness.Command(ctx, t.call, t.Prompt, ruling)
	if err != nil {
		return nil, err
	}
	if name == "witness-pause" {
		// The verifier has read its evidence and holds the answer.
		t.Hold = true
		t.afterHold = func() { moveFact(t, "measurement-held", quote.Observed) }
		return nil, nil
	}
	moveFact(t, w.Path, quote.Observed)
	return answer, nil
}

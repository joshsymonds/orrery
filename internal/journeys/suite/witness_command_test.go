package suite

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Replay the provider setup ambiguity at the peer boundary. The scripted
// verifier already knows the convention. Check the schema the real harness
// received before allowing its answer to carry the task forward.
func witnessCommand(inject bool) journeys.Scenario {
	d := witnessDelivery()
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role != "verifier" || ordinaryReviewPrompt(t.Prompt) {
			return d.standard(ctx, t)
		}
		if inject {
			for _, e := range t.rec.Snapshot() {
				if e.Source == "observer" && e.Name == "bad-execution" && e.Attempt == t.Attempt {
					if !strings.Contains(t.Prompt, `$.execution: value "SUCCEEDED" is not in enum`) {
						return "", errors.New("correction did not identify execution")
					}
					moveFact(t, "correction", "")
					t.Structured = e.Data
					return string(e.Data), nil
				}
			}
		}
		raw, err := taskReview(ctx, t)
		if err != nil {
			return "", err
		}
		if strings.Contains(t.Prompt, commandReport) {
			if err := checkCommandSchema(t, raw); err != nil {
				return "", err
			}
		}
		if inject && strings.Contains(t.Prompt, "Inner command exit 1.") {
			// Keep the actual judgment for the same peer to return after
			// the controller rejects the live verifier's mistaken convention.
			moveFact(t, "bad-execution", string(raw))
			var answer map[string]any
			if err := json.Unmarshal(raw, &answer); err != nil {
				return "", err
			}
			answer["execution"] = "SUCCEEDED"
			answer["executionReason"] = "The collector completed and the test ran as intended."
			raw, err = json.Marshal(answer)
			if err != nil {
				return "", err
			}
		}
		t.Structured = raw
		return string(raw), nil
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "witness-command", false, []string{"proof", "delivery"}
	if inject {
		sc.Name, sc.Sad = "witness-correction", true
	}
	sc.Required = append(sc.Required, "command-verdicts", "command-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		var verdicts []string
		var described bool
		counts := map[string]int{}
		for _, e := range events {
			if e.Source == "gate-observer" || e.Kind == journeys.Intervention || e.Kind == journeys.Recovery ||
				e.Kind == journeys.Ruling ||
				e.Source == "peer" && e.Phase == "start" && (e.Kind == journeys.Process || e.Kind == journeys.Prompt) {
				counts[commissionKey(e)]++
			}
			if e.Source == "reviewer" && e.Name == "claim" && e.Outcome == "-" {
				var claim struct{ Assertion, Literal string }
				described = json.Unmarshal(e.Data, &claim) == nil && claim.Literal == "" &&
					slices.Contains(strings.Fields(claim.Assertion), "-count=1")
			}
			if e.Source == "observer" && e.Name == "command-verdict" {
				verdicts = append(verdicts, string(e.Data))
			}
		}
		// One baseline, two gate assessments, an identification, one
		// assessment per Task side and the integrated release review.
		prompts := 7
		if inject {
			prompts++
		}
		return append(
			check(events),
			journeys.Check{Name: "command-verdicts", Pass: described && slices.Equal(verdicts,
				[]string{"FAILED-SUCCEEDED", "SUCCEEDED-SUCCEEDED"})},
			journeys.Check{
				Name: "command-work",
				Pass: commandAttempts(events, inject) && commissionAttribution(events) &&
					maps.Equal(counts, map[string]int{
						"gate/recipe-discovery": 46, "gate/recipe-run": 9,
						"gate/package-gate": 1, "gate/gate-observation": 1,
						"start/director": 1, "prompt/director": 2,
						"start/planner": 1, "prompt/planner": 1,
						"start/implementer": 1, "prompt/implementer": 1,
						"start/verifier": 7, "prompt/verifier": prompts,
					}),
			},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 9, "gate": 1, "checkout": 1})
}

func checkCommandSchema(t *turn, raw []byte) error {
	var answer struct{ Execution, Assertion string }
	var schema struct {
		Properties map[string]struct{ Enum []string }
	}
	if t.Policy == nil || json.Unmarshal(t.Policy.Schema, &schema) != nil || json.Unmarshal(raw, &answer) != nil {
		return errors.New("missing witness return protocol")
	}
	execution := schema.Properties["execution"].Enum
	if len(execution) != 3 || !slices.Contains(execution, answer.Execution) ||
		!slices.Contains(execution, "MISSING") || !slices.Contains(execution, "CONTRADICTORY") {
		return errors.New("verifier could confuse collector success with the measured command result")
	}
	moveFact(t, "command-verdict", answer.Execution+"-"+answer.Assertion)
	return nil
}

// Only the peer that issued the invalid verdict may receive a correction.
// Remove just that prompt when checking the one-prompt-per-process invariant.
func commandAttempts(events []journeys.Event, inject bool) bool {
	var pending string
	var corrected bool
	kept := make([]journeys.Event, 0, len(events))
	for _, e := range events {
		if e.Source == "observer" && e.Name == "bad-execution" {
			if pending != "" || corrected || e.Attempt == "" {
				return false
			}
			pending = e.Attempt
		}
		if pending != "" && e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" {
			if e.Attempt != pending || e.Role != "verifier" {
				return false
			}
			corrected, pending = true, ""
			continue
		}
		kept = append(kept, e)
	}
	return pending == "" && corrected == inject && repairAttempts(kept)
}

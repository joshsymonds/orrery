package suite

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// Stop on the first assignment. The writer must see both real receipts
// without an extra turn or a second execution of either baseline.
func ordinaryControls() journeys.Scenario {
	const handoff = "controls-handoff"
	d := newDelivery()
	d.files[workflow.TestFile] = `package main

import "testing"

func TestNonEmpty(t *testing.T) {
	if greeting() == "" {
		t.Fatal("empty greeting")
	}
}
`
	var resumed atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "director" && strings.Contains(t.Prompt, d.prompt):
			return d.direct(ctx, t)
		case t.role == "planner" && !d.planned.Swap(true):
			plan, err := workflow.ControlsPlan()
			t.Structured = plan
			return string(plan), err
		// Let the former controller resume once to expose a repeated
		// control. The verdict still rejects any extra Planner start.
		case t.role == "planner" && !resumed.Swap(true):
			return retryGreeting(t)
		case t.role == "implementer":
			if !controlReceipts(t.Prompt) {
				return "", errors.New("writer needs the absent-test and passing control receipts at the task base")
			}
			return satisfiedHold(t, handoff, nil)
		default:
			return "", errors.New("unexpected turn before controls handoff: " + t.role)
		}
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		e, err := rec.Await(ctx, func(e journeys.Event) bool {
			return e.Source == satisfiedSource && e.Name == handoff ||
				e.Kind == journeys.Prompt && e.Phase == "end" && e.Outcome != "ok"
		})
		if err != nil {
			return err
		}
		if e.Name != handoff {
			return errors.New("no writer handoff after measuring the two controls")
		}
		return d.noPublication(ctx)
	}
	sc := d.scenario()
	sc.Name = "ordinary-controls"
	sc.Smoke = false
	ended := append(inspectionRequired(), "publication")
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(ended, s) })
	sc.Required = append(sc.Required, handoff)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(check(events), func(c journeys.Check) bool { return slices.Contains(ended, c.Name) })
		var writers, plans, receipts int
		for _, e := range events {
			switch {
			case e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "implementer":
				writers++
			case e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "planner":
				plans++
			case e.Source == satisfiedSource && e.Name == handoff && e.Outcome == "ok":
				receipts++
			}
		}
		return append(kept, journeys.Check{Name: handoff, Pass: writers == 1 && plans == 1 && receipts == 1})
	}
	return countGoWork(sc, map[string]int{"direct": 1, "control": 1})
}

func controlReceipts(prompt string) bool {
	base := ordinaryTaskBase.FindStringSubmatch(prompt)
	m := ordinaryReceipt.FindAllStringSubmatch(prompt, -1)
	return base != nil && len(m) == 2 && m[0][1] != m[1][1] &&
		m[0][2] == base[1] && m[1][2] == base[1] && m[0][3] == "0" && m[1][3] == "0" &&
		strings.Contains(prompt, "no tests to run") && strings.Contains(prompt, "--- PASS: TestNonEmpty")
}

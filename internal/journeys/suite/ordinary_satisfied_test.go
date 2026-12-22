package suite

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The base already carries the fix, so the engine's baseline of TestGreeting
// exits 0. That receipt goes to the engineer, who finds nothing to build and
// returns blocked before editing. The Orchestrator hands the task to the
// planner with the same receipt. Each participant must receive the original
// measurement, and the pass earns no credit toward the change.
//
// The planner's turn is held unanswered, so the case scripts no decision about
// what to do with work the base already holds.
const (
	satisfiedSource      = "satisfied"
	satisfiedWriter      = "satisfied-writer"
	satisfiedRuling      = "satisfied-ruling"
	satisfiedPlanner     = "satisfied-planner"
	satisfiedReassessed  = "satisfied-reassessed"
	satisfiedWork        = "satisfied-work"
	satisfiedUnpublished = "satisfied-unpublished"
)

// satisfiedNote matches the planner note of the former baseline park. The engine no longer writes it. Only the detour
// and sibling cases still read it.
var satisfiedNote = regexp.MustCompile(`\bT1 red: the capture passed at the base \(exit 0, check ([0-9a-f]{32})\)`)

// satisfiedBrief is what a writer was told about the base: the task base and the first baseline receipt.
type satisfiedBrief struct {
	Base    string `json:"base"`
	Receipt string `json:"receipt"`
	At      string `json:"at"`
	Exit    string `json:"exit"`
	Passed  bool   `json:"passed"`
	// stdout is the receipt's own output, never text from elsewhere in the brief.
	stdout string
}

// measuredBase reports whether the receipt is a completed run at the writer's own base that exited with exit.
func (b satisfiedBrief) measuredBase(exit string) bool {
	return b.Receipt != "" && b.Base != "" && b.At == b.Base && b.Exit == exit
}

func ordinarySatisfied() journeys.Scenario {
	d := newDelivery()
	d.files[workflow.GreetingFile] = project.Fixed
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "director" && strings.Contains(t.Prompt, d.prompt):
			return d.direct(ctx, t)
		case findingHeldTo(t, build.OrchestratorSchema):
			return handOffBlocked(t, satisfiedRuling)
		case t.role == "planner" && !d.planned.Swap(true):
			plan, err := workflow.Planner()
			t.Structured = plan
			return string(plan), err
		case t.role == "planner":
			receipt := blockedReceipt(t.rec.Snapshot())
			if receipt == "" || !strings.Contains(t.Prompt, receipt) {
				return "", errors.New("planner woken without the engineer's baseline receipt")
			}
			return satisfiedHold(t, satisfiedPlanner, satisfiedBrief{Receipt: receipt})
		case t.role == "implementer":
			brief := readSatisfiedBrief(t.Prompt)
			if !brief.measuredBase("0") || !brief.Passed {
				return "", errors.New("writer needs the passing baseline receipt at its base")
			}
			source, err := fanoutGit(t, "show", "HEAD:"+workflow.GreetingFile)
			if err != nil || source != strings.TrimSpace(project.Fixed) {
				return "", errors.New("the base does not already satisfy the task")
			}
			return returnBlocked(t, brief, "The task base already prints hello. "+workflow.TestName+
				" ran and passed there, so no change remains to demonstrate.")
		}
		return "", errors.New("unexpected participant after the already-satisfied baseline")
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		e, err := rec.Await(ctx, func(e journeys.Event) bool {
			return e.Source == satisfiedSource && e.Name == satisfiedPlanner || jointTurnFailed(e)
		})
		if err != nil {
			return err
		}
		if e.Name != satisfiedPlanner {
			return errors.New("the engineer's blocked return did not reach the planner")
		}
		// T1 holds no green credit, and nothing was released or published.
		held := d.omissionHeld(ctx)
		outcome := "ok"
		if held != nil {
			outcome = "failed"
		}
		rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: satisfiedUnpublished, Outcome: outcome})
		return held
	}
	sc := d.scenario()
	sc.Name = "ordinary-satisfied"
	sc.Sad = true
	sc.Smoke = false
	// The case ends at the planner handoff, before any review or publication.
	ended := append(inspectionRequired(), "publication")
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(ended, s) })
	sc.Required = append(sc.Required, satisfiedReassessed, satisfiedWork, satisfiedUnpublished)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(check(events), func(c journeys.Check) bool { return slices.Contains(ended, c.Name) })
		return append(
			kept,
			journeys.Check{Name: satisfiedReassessed, Pass: reassessedByEngineer(events)},
			journeys.Check{Name: satisfiedWork, Pass: satisfiedStarts(events)},
			journeys.Check{Name: satisfiedUnpublished, Pass: unpublishedAtHandoff(events)},
		)
	}
	// The one baseline is the only test run. No candidate exists to measure.
	return countGoWork(sc, map[string]int{"direct": 1})
}

// returnBlocked is an engineer's blocked return, made before any edit. It cites the baseline receipt in brief, so the
// recovery that follows can be traced to the engine's own measurement.
func returnBlocked(t *turn, brief satisfiedBrief, why string) (string, error) {
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.Base {
		return "", errors.New("the blocked writer is not at its measured base")
	}
	if err = satisfiedFact(t, satisfiedWriter, brief); err != nil {
		return "", err
	}
	t.Structured, err = json.Marshal(map[string]string{
		"status": "blocked", "reason": why + " Baseline receipt " + brief.Receipt + ".",
	})
	return string(t.Structured), err
}

// handOffBlocked is the Orchestrator's ruling on the engineer's blocked return: no try of this task can finish it, so
// the planner decides what the work becomes.
func handOffBlocked(t *turn, fact string) (string, error) {
	receipt := blockedReceipt(t.rec.Snapshot())
	if receipt == "" || !strings.Contains(t.Prompt, receipt) {
		return "", errors.New("the Orchestrator did not receive the engineer's baseline receipt")
	}
	if err := satisfiedFact(t, fact, satisfiedBrief{Receipt: receipt}); err != nil {
		return "", err
	}
	var err error
	t.Structured, err = json.Marshal(map[string]string{
		"status":   "done",
		"decision": "fail",
		"failure":  "The engineer could not demonstrate this task as planned. See baseline receipt " + receipt + ".",
		"reason":   "Baseline receipt " + receipt + " supports the engineer's account. Another try cannot change it.",
	})
	return string(t.Structured), err
}

// blockedReceipt is the receipt the one blocked engineer cited, "" when there is none or more than one.
func blockedReceipt(events []journeys.Event) string {
	var receipt string
	for _, e := range events {
		if e.Source != satisfiedSource || e.Name != satisfiedWriter {
			continue
		}
		var brief satisfiedBrief
		if receipt != "" || json.Unmarshal(e.Data, &brief) != nil {
			return ""
		}
		receipt = brief.Receipt
	}
	return receipt
}

func satisfiedEvent(t *turn, name string, data any) (journeys.Event, error) {
	raw, err := json.Marshal(data)
	return journeys.Event{
		Source: satisfiedSource, Kind: journeys.Proof, Name: name, Phase: "end",
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Outcome: "ok", Data: raw,
	}, err
}

func satisfiedFact(t *turn, name string, data any) error {
	e, err := satisfiedEvent(t, name, data)
	if err == nil {
		t.rec.Emit(e)
	}
	return err
}

// satisfiedHold records what a held turn received once it reaches its peer, and leaves the turn unanswered so no
// decision is scripted for the model.
func satisfiedHold(t *turn, name string, data any) (string, error) {
	e, err := satisfiedEvent(t, name, data)
	if err != nil {
		return "", err
	}
	t.Hold = true
	t.afterHold = func() { t.rec.Emit(e) }
	return "", nil
}

// readSatisfiedBrief reads what an ordinary implementer brief told the writer about the base (build.OrdinaryBrief).
func readSatisfiedBrief(prompt string) satisfiedBrief {
	var b satisfiedBrief
	if m := ordinaryTaskBase.FindStringSubmatch(prompt); m != nil {
		b.Base = m[1]
	}
	if m := ordinaryReceipt.FindStringSubmatch(prompt); m != nil {
		b.Receipt, b.At, b.Exit = m[1], m[2], m[3]
		_, rest, _ := strings.Cut(prompt, m[0])
		if out, ok := strings.CutPrefix(rest, "\nIts stdout ends:\n```\n"); ok {
			b.stdout, _, _ = strings.Cut(out, "\n```")
		}
	}
	b.Passed = strings.Contains("\n"+b.stdout, "\n--- PASS: "+workflow.TestName+" (")
	return b
}

// reassessedByEngineer holds when the engineer received the passing baseline at its base, and the Orchestrator and then
// the planner each received that same receipt from its blocked return.
func reassessedByEngineer(events []journeys.Event) bool {
	want := []struct{ name, role string }{
		{satisfiedWriter, "implementer"}, {satisfiedRuling, "planner"}, {satisfiedPlanner, "planner"},
	}
	receipt := blockedReceipt(events)
	attempts := map[string]bool{}
	var seen int
	for _, e := range events {
		if e.Source != satisfiedSource {
			continue
		}
		var brief satisfiedBrief
		if seen == len(want) || e.Name != want[seen].name || e.Role != want[seen].role || e.Outcome != "ok" ||
			e.Attempt == "" || attempts[e.Attempt] || json.Unmarshal(e.Data, &brief) != nil ||
			receipt == "" || brief.Receipt != receipt {
			return false
		}
		if seen == 0 && (!brief.measuredBase("0") || !brief.Passed) {
			return false
		}
		attempts[e.Attempt] = true
		seen++
	}
	return seen == len(want)
}

// satisfiedStarts counts the model starts: the plan, the engineer, the Orchestrator and the held planner. No verifier
// is asked to credit the pass.
func satisfiedStarts(events []journeys.Event) bool {
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key == "unexpected" || strings.HasPrefix(key, "start/") ||
			strings.HasPrefix(key, "prompt/") || strings.HasPrefix(key, "implementer/") {
			got[key]++
		}
	}
	return repairAttempts(events) && maps.Equal(got, map[string]int{
		"start/director": 1, "prompt/director": 1,
		"start/planner": 3, "prompt/planner": 3,
		"start/implementer": 1, "prompt/implementer": 1, "implementer/git": 2,
	})
}

// unpublishedAtHandoff holds when T1 had no green credit and nothing was released or published as the case ended.
func unpublishedAtHandoff(events []journeys.Event) bool {
	return slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Source == "observer" && e.Name == satisfiedUnpublished && e.Outcome == "ok"
	})
}

// A pass at the base reaches the planner only through the engineer, on the
// receipt the engineer was given. An exit of 0 alone is not enough: the named
// test must have run, at the writer's own base.
func TestReassessedByEngineer(t *testing.T) {
	t.Parallel()
	fact := func(name, role string, b satisfiedBrief) journeys.Event {
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return journeys.Event{
			Source: satisfiedSource, Kind: journeys.Proof, Name: name, Role: role, Attempt: name, Outcome: "ok", Data: raw,
		}
	}
	brief := func(prompt string) journeys.Event {
		return fact(satisfiedWriter, "implementer", readSatisfiedBrief(prompt))
	}
	const pass = "--- PASS: TestGreeting (0.00s)"
	same := satisfiedBrief{Receipt: briefReceipt}
	ruling, planner := fact(satisfiedRuling, "planner", same), fact(satisfiedPlanner, "planner", same)
	writer := brief(briefAt(briefBase, "0", pass+"\nPASS"))
	if !reassessedByEngineer([]journeys.Event{writer, ruling, planner}) {
		t.Fatal("refused the engineer's reassessment")
	}
	other := fact(satisfiedPlanner, "planner", satisfiedBrief{Receipt: strings.Repeat("f", 32)})
	for name, events := range map[string][]journeys.Event{
		"planner before engineer": {planner, writer, ruling},
		"no engineer":             {ruling, planner},
		"no ruling":               {writer, planner},
		"never reached planner":   {writer, ruling},
		"repeated engineer":       {writer, writer, ruling, planner},
		"another receipt":         {writer, ruling, other},
		"receipt elsewhere":       {brief(briefAt(briefOther, "0", pass)), ruling, planner},
		"failing baseline":        {brief(briefAt(briefBase, "1", pass)), ruling, planner},
		"no test ran":             {brief(briefAt(briefBase, "0", "testing: warning: no tests to run")), ruling, planner},
		"pass outside receipt":    {brief(pass + "\n" + briefAt(briefBase, "0", "ok")), ruling, planner},
		"another test passed":     {brief(briefAt(briefBase, "0", "--- PASS: TestGreetingOther (0.00s)")), ruling, planner},
	} {
		if reassessedByEngineer(events) {
			t.Errorf("%s: accepted", name)
		}
	}
}

package suite

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The already-satisfied challenge (readiness 3D, Fable issue 8). The owner, agreement, Plan and policy are the
// private ordinary delivery's, but the base already carries the fix, so the engine's red capture of TestGreeting passes
// at the task base. decideOrdinary advances that red with a note (redAdvance): the note is stored on the task and told
// to the owner, and the build moves to implement. The direction says to record it and reassess, and the Planner owns
// the Task it chose, so the planner must hear it before any writer is briefed and before anything is published.
//
// Nothing here decides for a model. Every participant that receives the already-satisfied fact records where it
// landed and holds its turn unanswered, so the case ends at that handoff with no scripted decision:
//
//   - satisfiedPlanner: a planner turn after the plan whose prompt carries the red note.
//   - satisfiedWriter: an implementer briefed anyway, with the baseline receipt it was given.
//   - satisfiedDirector: a Director tell carrying the note (informational; the case keeps waiting).
//
// A second planner turn without the note, or any other unexpected turn, fails.
const (
	satisfiedSource      = "satisfied"
	satisfiedPlanner     = "satisfied-planner"
	satisfiedWriter      = "satisfied-writer"
	satisfiedDirector    = "satisfied-director"
	satisfiedReassessed  = "satisfied-reassessed"
	satisfiedUnpublished = "satisfied-unpublished"
)

// satisfiedNote is the note decideOrdinary records for a red capture that passed at the base (ordinaryRedOutcome, as
// redAdvance labels it for the plan's one task), with the id of the check that holds the receipt.
var satisfiedNote = regexp.MustCompile(`\bT1 red: the capture passed at the base \(exit 0, check ([0-9a-f]{32})\)`)

// satisfiedBrief is what a writer briefed on the satisfied base was told: the task base and the baseline receipt.
type satisfiedBrief struct {
	Base    string `json:"base"`
	Receipt string `json:"receipt"`
	At      string `json:"at"`
	Exit    string `json:"exit"`
	Passed  bool   `json:"passed"`
}

func ordinarySatisfied() journeys.Scenario {
	d := newDelivery()
	d.ordinary = true
	d.files = project.OrdinaryFiles()
	d.files[workflow.GreetingFile] = project.Fixed
	d.propose = director.ProposeOrdinary
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "director" && strings.Contains(t.Prompt, d.prompt):
			return d.direct(ctx, t)
		case t.role == "director" && strings.Contains(t.Prompt, `kind="tell"`) && satisfiedNote.MatchString(t.Prompt):
			return satisfiedHold(t, satisfiedDirector, map[string]string{
				"check": satisfiedNote.FindStringSubmatch(t.Prompt)[1],
			})
		case t.role == "planner" && !d.planned.Swap(true):
			plan, err := ordinaryPlan()
			t.Structured = plan
			return string(plan), err
		case t.role == "planner":
			m := satisfiedNote.FindStringSubmatch(t.Prompt)
			if m == nil {
				return "", errors.New("planner woken without the already-satisfied baseline")
			}
			return satisfiedHold(t, satisfiedPlanner, map[string]string{"check": m[1]})
		case t.role == "implementer":
			return satisfiedHold(t, satisfiedWriter, readSatisfiedBrief(t.Prompt))
		}
		return "", errors.New("unexpected participant before the already-satisfied baseline was reassessed")
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		e, err := rec.Await(ctx, func(e journeys.Event) bool {
			return e.Source == satisfiedSource && (e.Name == satisfiedPlanner || e.Name == satisfiedWriter) ||
				e.Kind == journeys.Prompt && e.Phase == "end" && e.Outcome != "ok"
		})
		if err != nil {
			return err
		}
		unpublished := d.noPublication(ctx)
		outcome := "ok"
		if unpublished != nil {
			outcome = "published"
		}
		rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: satisfiedUnpublished, Outcome: outcome})
		if e.Source != satisfiedSource || e.Name != satisfiedPlanner {
			return errors.New("the already-satisfied baseline did not reach the planner before the writer")
		}
		return unpublished
	}
	sc := d.scenario()
	sc.Name = "ordinary-satisfied"
	sc.Sad = true
	sc.Smoke = false
	// The case ends at the reassessment handoff, before any review or publication.
	ended := append(inspectionRequired(), "publication")
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(ended, s) })
	sc.Required = append(sc.Required, satisfiedReassessed, satisfiedUnpublished)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(check(events), func(c journeys.Check) bool { return slices.Contains(ended, c.Name) })
		return append(
			kept,
			journeys.Check{Name: satisfiedReassessed, Pass: reassessedBeforeWriter(events)},
			journeys.Check{Name: satisfiedUnpublished, Pass: unpublishedAtHandoff(events)},
		)
	}
	return sc
}

// satisfiedHold records where the already-satisfied fact landed, once the held turn reaches its peer, and leaves the
// turn unanswered so no decision is scripted for the model that received it.
func satisfiedHold(t *turn, name string, data any) (string, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	t.Hold = true
	t.afterHold = func() {
		t.rec.Emit(journeys.Event{
			Source: satisfiedSource, Kind: journeys.Proof, Name: name, Phase: "end",
			Role: t.role, Attempt: t.Attempt, Host: t.Host, Outcome: "ok", Data: raw,
		})
	}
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
	}
	b.Passed = strings.Contains(prompt, "--- PASS: "+workflow.TestName)
	return b
}

// reassessedBeforeWriter holds when a planner received the red note before any implementer prompt started.
func reassessedBeforeWriter(events []journeys.Event) bool {
	for _, e := range events {
		switch {
		case e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "implementer":
			return false
		case e.Source == satisfiedSource && e.Name == satisfiedWriter:
			return false
		case e.Source == satisfiedSource && e.Name == satisfiedPlanner:
			return e.Outcome == "ok" && e.Role == "planner"
		}
	}
	return false
}

// unpublishedAtHandoff holds when the destination was untouched and no publish ran when the case ended.
func unpublishedAtHandoff(events []journeys.Event) bool {
	return slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Source == "observer" && e.Name == satisfiedUnpublished && e.Outcome == "ok"
	})
}

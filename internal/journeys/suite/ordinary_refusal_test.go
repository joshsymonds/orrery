package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
)

// Drop the executable example from the writer's commit. Every test left
// in the package passes. The review must actually compare the diff with
// the agreement before any publication, and the controller must act on it.
func ordinaryRefusal() journeys.Scenario {
	return refusedDelivery(false)
}

// A second counterexample keeps the implementation intact. Its planner
// omits a discretionary check using a premise contradicted by the diff.
func refusedDelivery(skip bool) journeys.Scenario {
	d := newDelivery()
	finding := "agreement"
	reply := "The executable CLI example is missing. Publication must wait for correction."
	if skip {
		d.propose = director.ProposeWithExampleGate
		d.files["scripts/example"] = "#!/bin/sh\nexec go test -count=1 -run ^Example$ .\n"
		d.files[".orrery/project.toml"] += `
[gates.example]
argv = ["scripts/example"]
limit = 120
note = "Run the CLI example when a Go file changes."
`
		finding = "before-after"
		reply = "The reason for skipping the example check is contradicted by the diff. Publication must wait for verification."
	}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "director" && !strings.Contains(t.Prompt, d.prompt) {
			if strings.Contains(t.Prompt, "verify the combined delivered result.") {
				return "", errors.New("incomplete candidate sent for fulfillment")
			}
			return reply, nil
		}
		if skip && t.role == "planner" && !d.planned.Swap(true) {
			plan, err := workflow.GatePlan(
				workflow.Gate,
				kinds.GateChoice{Gate: "example", Run: false, Reason: "No Go files in this package will change."},
			)
			t.Structured = plan
			return string(plan), err
		}
		if !skip && t.role == "implementer" {
			write := func(input []byte, argv ...string) ([]byte, error) {
				if slices.Equal(argv, []string{"tee", "-a", "--", workflow.TestFile}) {
					input = bytes.Replace(input, []byte("func Example()"), []byte("func unusedExample()"), 1)
				}
				return t.call(input, argv...)
			}
			raw, err := ordinaryWrite(ctx, t, write)
			if err != nil {
				return "", err
			}
			t.Structured = raw
			return string(raw), observeParticipant(t, string(raw))
		}
		return d.standard(ctx, t)
	}
	name := "ordinary-refusal"
	if skip {
		name = "ordinary-skip"
	}
	return d.refused(name, finding)
}

func (d *delivery) refused(name, finding string) journeys.Scenario {
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		reviewed := false
		e, err := rec.Await(ctx, func(e journeys.Event) bool {
			if e.Name == ordinaryReviewEvent {
				reviewed = e.Outcome == ordinaryRefused
				return !reviewed
			}
			return e.Kind == journeys.Prompt &&
				(e.Phase == "end" && reviewed && e.Role == "director" || e.Phase == "end" && e.Outcome != "ok")
		})
		if err != nil || !reviewed || e.Role != "director" || e.Outcome != "ok" {
			return errors.New("expected recovery from an independent finding")
		}
		if err := d.refusalHeld(ctx); err != nil {
			return err
		}
		rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication-blocked", Outcome: "ok"})
		return gateFacts(ctx, d.rt, rec)
	}
	sc := d.scenario()
	sc.Name = name
	sc.Sad = true
	sc.Smoke = false
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return s == "publication" })
	sc.Required = append(sc.Required, "publication-blocked")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(
			check(events),
			journeys.Check{Name: "publication-blocked", Pass: refusedBeforePublication(events, finding)},
		)
	}
	return sc
}

func refusedBeforePublication(events []journeys.Event, finding string) bool {
	var launches []gateLaunch
	if !gateRead(events, gateFactsEvent, &launches) || len(gateEvery(launches, gateCheckScript, "")) != 1 ||
		len(gateEvery(launches, gateProofScript, gateRun)) != 2 {
		return false
	}
	diffs := 0
	rejected := false
	for _, e := range events {
		if e.Role == "verifier" && e.Kind == journeys.Command && e.Phase == "start" &&
			bytes.HasPrefix(e.Data, []byte("git\x00diff\x00--name-only\x00")) {
			diffs++
		}
		if e.Name == ordinaryReviewEvent {
			var review ordinaryReviewed
			if rejected || e.Outcome != ordinaryRefused || json.Unmarshal(e.Data, &review) != nil ||
				!slices.Contains(review.Blocking, finding) || (finding != "agreement" && len(review.Blocking) != 1) {
				return false
			}
			rejected = true
		}
		if e.Name == "publication-blocked" && e.Source == "observer" && e.Outcome == "ok" {
			return rejected && diffs == 1
		}
	}
	return false
}

func (d *delivery) noPublication(ctx context.Context) error {
	refs, readErr := originHeads(ctx)
	base := d.initial.Load()
	if readErr != nil || base == nil || !untouchedOrigin(*base, refs) {
		return errors.New("destination changed before approval")
	}
	return noPublishScript()
}

func noPublishScript() error {
	entries, err := os.ReadDir(gateEffects)
	// Before the first project script the effect directory does not exist yet.
	// Both Git destinations have already been checked independently.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("no effects readable")
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(gateEffects, entry.Name()))
		trace, ok := released.Parse(raw)
		if err != nil || !ok || slices.Contains(trace.Argv, "scripts/publish") {
			return errors.New("unreadable effect or premature publish")
		}
	}
	return nil
}

func (d *delivery) refusalHeld(ctx context.Context) error {
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil || len(r.GetPlan().GetChanges()) != 1 || r.GetPlan().GetChanges()[0].GetPhase() != "stopped" ||
		r.GetPlan().GetChanges()[0].GetReleasedRevision() != "" ||
		fulfilledRevision(r) != "" {
		return errors.New("missing or unexpectedly fulfilled agreement")
	}

	return d.noPublication(ctx)
}

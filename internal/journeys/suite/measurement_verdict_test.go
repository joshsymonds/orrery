package suite

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

func measurementChallenge(name string) bool {
	return name == "witness-forged" || name == "witness-ambiguous"
}

// Use public task, plan and Git state to check that no verdict enabled a
// second task, an unapproved publication or a lost witness.
func (d *delivery) measurementFinish(name string) {
	finish := d.finish
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		if name != "witness-pause" {
			if err := d.measurementBarrier(ctx, r); err != nil {
				return err
			}
		}
		switch {
		case name == "witness-pause":
			if err := d.pauseMeasurement(ctx, r); err != nil {
				return err
			}
		case measurementChallenge(name):
			resp, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
			if err != nil {
				return err
			}
			tasks := resp.Msg.GetBuildTasks()
			if len(tasks) != 1 || tasks[0].GetStatus() != "open" || tasks[0].GetPlace() == "integrated" ||
				tasks[0].GetPlace() == "integrate" {
				return errors.New("rejected witness advanced the task")
			}
			if err := d.omissionHeld(ctx); err != nil {
				return err
			}
		default:
			if err := finish(ctx, r); err != nil {
				return err
			}
			resp, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
			if err != nil {
				return err
			}
			tasks := resp.Msg.GetBuildTasks()
			if len(tasks) != 1 || tasks[0].GetId() != "T1" || tasks[0].GetPlace() != "integrated" ||
				tasks[0].GetStatus() != "done" ||
				tasks[0].GetTone() != "ok" {
				return errors.New("expected a single integrated green task")
			}
			r.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "measurement-integrated"})
			return d.measurementHistory(ctx, r)
		}
		if err := d.measurementHistory(ctx, r); err != nil {
			return err
		}
		return gateFacts(ctx, d.rt, r)
	}
}

// Hold an unexpected request unanswered. Collect the same history and
// command counts on regressions before the private controller shuts down.
func (d *delivery) measurementBarrier(ctx context.Context, r journeys.Recorder) error {
	e, err := r.Await(ctx, func(e journeys.Event) bool {
		return jointTurnFailed(e) || e.Source == "director" && e.Name == "combined" ||
			e.Source == "observer" && (e.Name == "measurement-blocked" ||
				e.Name == "unexpected-replan" || e.Name == "unsafe-candidate")
	})
	if err != nil || jointTurnFailed(e) {
		return errors.New("participant failed before measurement decision")
	}
	if e.Name == "unexpected-replan" || e.Name == "unsafe-candidate" {
		err = errors.Join(d.measurementHistory(ctx, r), gateFacts(ctx, d.rt, r), d.noPublication(ctx))
		r.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: e.Name, Outcome: "failed"})
		return errors.Join(err, errors.New(e.Name))
	}
	return nil
}

// The stopped cases finish before integrated release review. Keep all
// owner checks and reject even an attempted review or publication.
func measurementScenario(d *delivery, name string) journeys.Scenario {
	d.measurementFinish(name)
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = name, false, name != "witness-direct" &&
		name != "witness-token", []string{
		"proof",
	}
	want := map[string]int{"direct": 3, "recipe": 11, "gate": 1, "checkout": 1}
	var absent []string
	if sc.Sad {
		absent = append(inspectionRequired(), "publication")
		sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(absent, s) })
		want = map[string]int{"direct": 2, "recipe": 4}
	}
	sc.Required = append(sc.Required, "measurement-evidence", "measurement-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(
			check(events),
			func(c journeys.Check) bool { return slices.Contains(absent, c.Name) },
		)
		return append(checks,
			journeys.Check{Name: "measurement-evidence", Pass: measurementEvidence(name, events)},
			journeys.Check{Name: "measurement-work", Pass: measurementWork(name, events)})
	}
	return countGoWork(sc, want)
}

func measurementEvidence(name string, events []journeys.Event) bool {
	var seen []string
	reports := map[string]string{}
	for _, e := range events {
		if e.Kind == journeys.Prompt && e.Role == "verifier" && e.Phase == "start" {
			_, data, ok := strings.Cut(string(e.Data), "\nEvidence ")
			var w struct{ Report string }
			if ok && json.Unmarshal([]byte(data), &w) == nil && w.Report != "" {
				reports[e.Attempt] = w.Report
			}
		}
		switch e.Name {
		case "task-witness", "measurement-held":
			if e.Role != "verifier" || !baselineQuote(name, reports[e.Attempt]+"\n", string(e.Data)) {
				return false
			}
		case "task-candidate":
			report, observed := reports[e.Attempt], string(e.Data)
			if e.Role != "verifier" || !strings.Contains(report, observed) ||
				!strings.HasSuffix(observed, "parallel_cases=2") ||
				strings.Count(report, "=== PAUSE TestGreeting/") != 2 ||
				strings.Count(report, "parallel_cases=") != 1 {
				return false
			}
			if name == "witness-direct" && !strings.HasPrefix(observed, "=== RUN   TestGreeting\n") {
				return false
			}
		}
		switch e.Name {
		case "measurement-baseline",
			"measurement-commit",
			"identify-direct",
			"task-witness",
			"task-candidate",
			"measurement-held",
			"measurement-paused",
			"measurement-stopped",
			"measurement-blocked",
			"measurement-integrated",
			ordinaryReviewEvent,
			"combined",
			"publication":
			seen = append(seen, e.Name)
		}
	}
	want := []string{"measurement-baseline", "measurement-commit", "identify-direct"}
	switch {
	case name == "witness-pause":
		want = append(want, "measurement-held", "measurement-paused", "measurement-stopped")
	case measurementChallenge(name):
		want = append(want, "task-witness", "measurement-blocked")
	default:
		want = append(
			want,
			"task-witness",
			"task-candidate",
			ordinaryReviewEvent,
			"combined",
			"publication",
			"measurement-integrated",
		)
		if !ordinaryAssessmentWork(events) {
			return false
		}
	}
	return movedHead(events, "measurement-commit") != "" && slices.Equal(seen, want)
}

func measurementWork(name string, events []journeys.Event) bool {
	got := map[string]int{}
	var decisions, actions int
	for _, e := range events {
		if e.Source == "owner" && e.Name == "planner-decision" {
			decisions++
		}
		if e.Source == "owner" && e.Name == "change-decision" && e.Outcome == "orreryd" {
			actions++
		}
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	// Only the split needs a second plan. The engine records the
	// Orchestrator's ruling on the blocked engineer and then the split.
	planned, acted := 1, 0
	if name == "witness-split" {
		planned, acted = 2, 2
	}
	if decisions != planned || actions != acted || !repairAttempts(events) {
		return false
	}
	if name == "witness-split" {
		if !splitGateCount(events, got["gate/package-gate"]) {
			return false
		}
		delete(got, "gate/package-gate")
		return maps.Equal(got, map[string]int{
			"start/director": 1, "prompt/director": 1, "director/orrery": 4, "director/tee": 1,
			"start/planner": 3, "prompt/planner": 3,
			"start/implementer": 4, "prompt/implementer": 4, "implementer/git": 12, "implementer/tee": 2,
			"gate/gate-observation": 1,
		})
	}
	want := ordinaryCommands(events)
	want["implementer/git"], want["implementer/tee"] = 3, 1
	want["gate/gate-observation"] = 1
	if measurementChallenge(name) || name == "witness-pause" {
		delete(want, "event/director/combined")
		delete(want, "verifier/git")
		want["director/orrery"] = 4
		want["start/verifier"], want["prompt/verifier"] = 5, 5
		want["verifier/orrery"] = 22
		want["reviewer/assessment"] = 3
		want["gate/recipe-discovery"], want["gate/recipe-run"] = 8, 4
		if name == "witness-pause" {
			want["gate/recipe-discovery"] = 7
		} else {
			want["prompt/director"] = 1
			want["start/planner"], want["prompt/planner"] = 2, 2
		}
	} else {
		want["gate/recipe-discovery"], want["gate/recipe-run"], want["gate/package-gate"] = 22, 9, 1
		want["reviewer/assessment"], want["reviewer/ordinary-review"] = 3, 1
		want["start/verifier"], want["prompt/verifier"] = 7, 7
		want["verifier/git"], want["verifier/orrery"] = 4, 46
		want["director/orrery"] += 6
	}
	return maps.Equal(got, want)
}

// Count persisted planner decisions via the public history in addition to
// observing the individual launches. An interrupted turn never counts as
// an authorization. Every successful planner turn must be attributable.
func (d *delivery) measurementHistory(ctx context.Context, r journeys.Recorder) error {
	h, err := d.rt.client.Epics.History(
		ctx,
		connect.NewRequest(&v1.EpicsHistoryRequest{Id: director.ChangeID, Limit: 200}),
	)
	if err != nil {
		return err
	}
	if h.Msg.GetNext() != "" {
		return errors.New("incomplete measurement history")
	}
	for _, entry := range h.Msg.GetEntries() {
		if turn := entry.GetTurn(); turn != nil && turn.GetState() == "succeeded" {
			for _, decision := range turn.GetDecisions() {
				if decision == "" {
					return errors.New("empty planner decision")
				}
				r.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "planner-decision"})
			}
		}
		if decision := entry.GetDecision(); decision != nil {
			r.Emit(
				journeys.Event{
					Source:  "owner",
					Kind:    journeys.Protocol,
					Name:    "change-decision",
					Outcome: decision.GetBy(),
				},
			)
		}
	}
	return nil
}

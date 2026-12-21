package suite

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// omittedMain is a plausible writer slip: a TestMain that never calls m.Run.
// Every capture of the package, the gate and the exact TestGreeting capture
// alike, exits 0 and reports no test at all.
const omittedMain = `
// TestMain prepares the package before the CLI example prints.
func TestMain(m *testing.M) {
}
`

// The failure facts the scripted participants record. Any one ends the wait.
func omissionFault(name string) bool {
	return slices.Contains([]string{"missing-diagnosis", "false-credit", "premature-review", "false-fulfillment"}, name)
}

// A green command that ran no named test is not task credit. The writer's
// commit keeps TestGreeting unchanged and adds a TestMain that runs nothing,
// so each capture exits 0 without a TestGreeting result. The controller must
// withhold credit and publication, bring the diagnosis to a planner or writer,
// and keep that negative verdict across a controller and node restart without
// asking any verifier to judge the same evidence again.
func witnessOmitted() journeys.Scenario {
	d := witnessDelivery()
	var restarted atomic.Bool
	var writes atomic.Int32
	park := func(ctx context.Context, t *turn) error {
		if !omissionDiagnosed(t.Prompt) {
			moveFact(t, "missing-diagnosis", "")
			return errors.New("the omitted TestGreeting result reached the participant without a diagnosis")
		}
		if err := d.omissionHeld(ctx); err != nil {
			moveFact(t, "false-credit", "")
			return err
		}
		name := "omission-park"
		if restarted.Load() {
			name = "omission-park-restarted"
		}
		t.Hold = true
		t.afterHold = func() { moveFact(t, name, "") }
		return nil
	}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "director" && strings.Contains(t.Prompt, "verify the combined delivered result."):
			moveFact(t, "false-fulfillment", "")
			return "", errors.New("a candidate without a TestGreeting result was sent for fulfillment")
		case t.role == "director" && strings.Contains(t.Prompt, "paused the epic"):
			moveFact(t, "omission-paused", "")
			return "The change is paused while T1 has no TestGreeting result.", nil
		case t.role == "director" && strings.Contains(t.Prompt, "resumed the epic"):
			return "The planner can now decide on T1.", nil
		case t.role == "director" && !strings.Contains(t.Prompt, d.prompt):
			moveFact(t, "omission-director-notice", "")
			return "Noted. T1 still lacks a TestGreeting result.", nil
		case t.role == "planner" && d.planned.Load():
			return "", park(ctx, t)
		case t.role == "implementer" && writes.Add(1) > 1:
			return "", park(ctx, t)
		case t.role == "implementer":
			write := func(input []byte, argv ...string) ([]byte, error) {
				if slices.Equal(argv, []string{"tee", "-a", "--", workflow.TestFile}) {
					input = append(slices.Clip(input), omittedMain...)
				}
				return t.call(input, argv...)
			}
			raw, err := ordinaryWrite(ctx, t, write)
			if err != nil {
				return "", err
			}
			t.Structured = raw
			return string(raw), observeParticipant(t, string(raw))
		case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
			moveFact(t, "premature-review", "")
			return "", errors.New("release review of a task without a TestGreeting result")
		case t.role == "verifier":
			raw, err := taskReview(ctx, t)
			t.Structured = raw
			return string(raw), err
		}
		return d.standard(ctx, t)
	}
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		if err := awaitOmission(ctx, r, "omission-park"); err != nil {
			return err
		}
		// Interrupt the held decision. The replacement must receive the
		// same negative verdict from storage, not from a fresh judgment.
		epics := d.rt.client.Epics
		if _, err := epics.Pause(ctx, connect.NewRequest(&v1.EpicsPauseRequest{Id: director.ChangeID})); err != nil {
			return err
		}
		if err := awaitOmission(ctx, r, "omission-paused"); err != nil {
			return err
		}
		if err := d.rt.settleDirector(ctx, r); err != nil {
			return err
		}
		for _, name := range []string{"node", "daemon"} {
			if err := d.rt.Stop(ctx, name); err != nil {
				return err
			}
		}
		for _, name := range []string{"daemon", "node"} {
			if err := d.rt.Restart(ctx, name); err != nil {
				return err
			}
		}
		restarted.Store(true)
		if _, err := epics.Resume(ctx, connect.NewRequest(&v1.EpicsResumeRequest{Id: director.ChangeID})); err != nil {
			return err
		}
		if err := awaitOmission(ctx, r, "omission-park-restarted"); err != nil {
			return err
		}
		if err := d.omissionHeld(ctx); err != nil {
			return err
		}
		r.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "omission-held", Outcome: "ok"})
		return nil
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = "witness-omitted", false, true, []string{"proof", "recovery"}
	// No release review may start, so the first-review inspection and the
	// publication never occur. Their absence is checked below instead.
	skipped := slices.Concat(inspectionRequired(), []string{"publication"})
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(skipped, s) })
	sc.Required = append(sc.Required, "omission-held", "omission-no-credit", "omission-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(
			check(events),
			func(c journeys.Check) bool { return slices.Contains(skipped, c.Name) },
		)
		return append(checks,
			journeys.Check{Name: "omission-held", Pass: omissionHeldObserved(events)},
			journeys.Check{Name: "omission-no-credit", Pass: omissionNoCredit(events)},
			journeys.Check{Name: "omission-work", Pass: omissionWork(events)},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 1, "recipe": 3})
}

func awaitOmission(ctx context.Context, r journeys.Recorder, want string) error {
	e, err := r.Await(ctx, func(e journeys.Event) bool {
		return e.Source == "observer" && (e.Name == want || omissionFault(e.Name)) ||
			jointTurnFailed(e)
	})
	if err != nil {
		return err
	}
	if e.Name != want {
		return errors.New("expected " + want + ", observed " + e.Name)
	}
	return nil
}

// Either scripted verifier names the gap: the claim review finds no result
// for the test, and the stage review finds a member that did not select it.
func omissionDiagnosed(prompt string) bool {
	return strings.Contains(prompt, "no result for "+workflow.TestName) ||
		strings.Contains(prompt, workflow.TestName+" reported no result") ||
		strings.Contains(prompt, "did not select "+workflow.TestName)
}

// T1 holds no green credit, the agreement is unfulfilled and neither Git
// destination nor the publish script has seen the candidate.
func (d *delivery) omissionHeld(ctx context.Context) error {
	resp, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	tasks := resp.Msg.GetBuildTasks()
	if len(tasks) != 1 || tasks[0].GetId() != "T1" || tasks[0].GetGreen().GetPassed() {
		return errors.New("expected T1 without green credit")
	}
	rec, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	changes := rec.GetPlan().GetChanges()
	if len(changes) != 1 || changes[0].GetReleasedRevision() != "" || fulfilledRevision(rec) != "" {
		return errors.New("agreement released or fulfilled without a TestGreeting result")
	}
	return d.noPublication(ctx)
}

func omissionHeldObserved(events []journeys.Event) bool {
	return slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Source == "observer" && e.Name == "omission-held" && e.Outcome == "ok"
	})
}

// No review credits an assertion: the baseline fails at the base, and every
// later run reported no TestGreeting result.
func omissionNoCredit(events []journeys.Event) bool {
	for _, e := range events {
		if e.Source == "reviewer" && strings.HasSuffix(e.Outcome, "-SUCCEEDED") {
			return false
		}
		if e.Name == "publication" || e.Name == ordinaryReviewEvent {
			return false
		}
	}
	return true
}

// One park before the restart and one after it, no participant fault, no
// verifier start once the verdict exists and no ruling given twice.
func omissionWork(events []journeys.Event) bool {
	var order []string
	counts := map[string]int{}
	for _, e := range events {
		switch {
		case e.Source == "observer" && omissionFault(e.Name):
			return false
		case e.Source == "observer" && (e.Name == "omission-park" || e.Name == "omission-park-restarted"):
			order = append(order, e.Name)
		case e.Source == "fixture" && e.Name == "daemon":
			order = append(order, e.Phase)
		case e.Source == "peer" && e.Phase == "start" && (e.Kind == journeys.Prompt || e.Kind == journeys.Process):
			counts[commissionKey(e)]++
		case e.Source == "reviewer":
			order = append(order, e.Outcome)
		case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
			return false
		}
	}
	return slices.Equal(order, []string{"start", "ready", "SUCCEEDED-FAILED", "SUCCEEDED-MISSING",
		"omission-park", "exit", "start", "ready", "omission-park-restarted", "exit"}) &&
		commissionAttribution(events) && maps.Equal(counts, map[string]int{
		"start/director": 1, "prompt/director": 3,
		"start/implementer": 2, "prompt/implementer": 3,
		"start/verifier": 2, "prompt/verifier": 2,
		"start/planner": 1, "prompt/planner": 1,
	})
}

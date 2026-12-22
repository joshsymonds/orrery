package suite

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/claimjudge"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

const (
	witnessAsk   = "Before running the capture, identify the specific assertion"
	witnessDoubt = "Is the plain output Example required alongside TestGreeting?"
	witnessNote  = "The Example also checks plain output outside this named capture."
)

// Keep the greeting's mandatory gate and release checks. Bind its accepted
// claim to the task assessments as in the commissioning project.
func witnessDelivery() *delivery {
	d := newDelivery()
	const decl = ".orrery/proofs.toml"
	d.files[decl] = strings.Replace(d.files[decl], `phases=["claim"]`, `phases=["claim","red","green"]`, 1)
	d.files[".orrery/proof-stages.toml"] += `
[[bindings]]
stage = "task-gate"
gate = "check"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage = "task-baseline"
scope = {required=true, phases=["red"]}

[[bindings]]
stage = "task-witness"
scope = {required=true, phases=["red"]}

[[bindings]]
stage = "task-candidate"
scope = {required=true, phases=["green"]}
`
	return d
}

func witnessRetry() journeys.Scenario {
	d := witnessDelivery()
	var asked, restarted, retried atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "director" && strings.Contains(t.Prompt, "paused the epic"):
			moveFact(t, "witness-paused", "")
			return "The change is paused with T1 awaiting clarification.", nil
		case t.role == "director" && strings.Contains(t.Prompt, "resumed the epic"):
			return "The planner can now clarify the witness.", nil
		case t.role == "planner" && d.planned.Load():
			if !strings.Contains(t.Prompt, witnessDoubt) {
				moveFact(t, "missing-ambiguity", "")
				return "", errors.New("planner did not receive the verifier's doubt")
			}
			if err := d.unresolvedWitness(ctx); err != nil {
				moveFact(t, "unexpected-task-state", "")
				return "", err
			}
			if !restarted.Load() {
				t.Hold = true
				t.afterHold = func() { moveFact(t, "witness-park", witnessDoubt) }
				return "", nil
			}
			if retried.Swap(true) {
				return "", errors.New("repeated planner retry")
			}
			moveFact(t, "witness-retry", witnessDoubt)
			return retryGreeting(t)
		case t.role == "verifier" && strings.Contains(t.Prompt, witnessAsk):
			if asked.Swap(true) && !retried.Load() {
				moveFact(t, "repeated-identification", "")
				return "", errors.New("second identification without a planner retry")
			}
			return identifyGreeting(ctx, t, retried.Load())
		case t.role == "verifier" && !ordinaryReviewPrompt(t.Prompt):
			raw, err := taskReview(ctx, t)
			t.Structured = raw
			return string(raw), err
		}
		return d.standard(ctx, t)
	}
	finish := d.finish
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		e, err := r.Await(ctx, func(e journeys.Event) bool { return e.Name == "witness-park" || jointTurnFailed(e) })
		if err != nil || e.Name != "witness-park" {
			return errors.New("missing held planner")
		}
		// Interrupt only the pending planner decision. Restore the same
		// Change and its pending trigger on a fresh controller.
		epics := d.rt.client.Epics
		if _, err = epics.Pause(ctx, connect.NewRequest(&v1.EpicsPauseRequest{Id: director.ChangeID})); err != nil {
			return err
		}
		if e, err = r.Await(
			ctx,
			func(e journeys.Event) bool { return e.Name == "witness-paused" || jointTurnFailed(e) },
		); err != nil || e.Name != "witness-paused" {
			return errors.New("missing pause notice before restart")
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
		if _, err = epics.Resume(ctx, connect.NewRequest(&v1.EpicsResumeRequest{Id: director.ChangeID})); err != nil {
			return err
		}
		return finish(ctx, r)
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = "witness-retry", false, true, []string{"proof", "recovery"}
	sc.Required = append(sc.Required, "witness-recovery", "witness-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(check(events),
			journeys.Check{Name: "witness-recovery", Pass: witnessRecovered(events)},
			journeys.Check{Name: "witness-work", Pass: witnessWork(events)},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 9, "gate": 1, "checkout": 1})
}

func identifyGreeting(ctx context.Context, t *turn, retry bool) (string, error) {
	_, tail, _ := strings.Cut(t.Prompt, "\nRequest ")
	request, _, _ := strings.Cut(tail, "\n")
	var record v1.ProofRecord
	if err := prototext.Unmarshal([]byte(request), &record); err != nil {
		return "", err
	}
	receiver := record.GetRequest().GetReceiver()
	if receiver.GetTask() != "T1" || receiver.Slot == nil || receiver.GetSlot() != 0 ||
		receiver.GetRequirement() != "R1" || receiver.GetPhase() != "red" {
		return "", errors.New("wrong greeting witness")
	}
	raw, err := claimjudge.Judge(ctx, t.call, t.Prompt)
	if err != nil {
		return "", err
	}
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		return "", err
	}
	outcome := "ambiguous"
	if retry {
		outcome = "advisory"
		answer["reason"] = witnessNote
	} else {
		answer["uncertainties"] = []string{witnessDoubt}
	}
	t.Structured, err = json.Marshal(answer)
	t.rec.Emit(
		journeys.Event{
			Source:  "reviewer",
			Name:    "identification",
			Kind:    journeys.Proof,
			Attempt: t.Attempt,
			Outcome: outcome,
			Data:    t.Structured,
		},
	)
	return string(t.Structured), err
}

// A successful candidate command is not task credit. Check the public
// projection and private destination before either planner can act.
func (d *delivery) unresolvedWitness(ctx context.Context) error {
	resp, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	tasks := resp.Msg.GetBuildTasks()
	if len(tasks) != 1 || tasks[0].GetId() != "T1" || tasks[0].GetStatus() != "open" ||
		tasks[0].GetStage() != "green" || tasks[0].GetTone() != "mine" || tasks[0].GetGreen().GetPassed() {
		return errors.New("expected T1 to be held without green credit")
	}
	return d.noPublication(ctx)
}

func retryGreeting(t *turn) (string, error) {
	const why = "The agreed capture selects TestGreeting alone. Retry T1 with that exact witness."
	var err error
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "decisions": []string{why}, "tasks": []any{},
		"questions": []any{},
		"actions":   []map[string]string{{"kind": "retry_task", "args": `{"task":1}`, "reason": why}},
	})
	return string(t.Structured), err
}

// A second identification needs a planner decision, but keeps the original
// green capture. Both planner prompts must carry the original doubt.
func witnessRecovered(events []journeys.Event) bool {
	var order []string
	for _, e := range events {
		switch {
		case e.Source == "reviewer" && e.Name == "assessment" && e.Outcome != "-":
			order = append(order, e.Outcome)
		case e.Source == "reviewer" && (e.Name == "identification" || e.Name == "claim"):
			order = append(order, e.Outcome)
		case e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "planner" &&
			strings.Contains(string(e.Data), witnessDoubt):
			order = append(order, "planner")
		case e.Source == "fixture" && e.Name == "daemon" && (e.Phase == "ready" || e.Phase == "exit"):
			order = append(order, e.Phase)
		case e.Source == "observer" && (e.Name == "witness-retry" || e.Name == "publication"):
			order = append(order, e.Name)
		}
	}
	return slices.Equal(order, []string{
		"ready", "SUCCEEDED-FAILED", "SUCCEEDED-SUCCEEDED", "SUCCEEDED-SUCCEEDED",
		"ambiguous", "planner", "exit", "ready", "planner", "witness-retry",
		"advisory", "FAILED-SUCCEEDED", "SUCCEEDED-SUCCEEDED", "publication", "exit",
	})
}

// Count actual starts, including interrupted work. One planner creates T1,
// one sees the park, and its replacement chooses the retry.
func witnessWork(events []journeys.Event) bool {
	counts := map[string]int{}
	for _, e := range events {
		if e.Source == "gate-observer" || e.Kind == journeys.Intervention || e.Kind == journeys.Recovery ||
			e.Kind == journeys.Ruling ||
			e.Source == "peer" && e.Phase == "start" && (e.Kind == journeys.Process || e.Kind == journeys.Prompt) {
			counts[commissionKey(e)]++
		}
	}
	// One baseline, two gate assessments, two identifications, two
	// selections, two command reviews and the integrated release review.
	return repairAttempts(events) && commissionAttribution(events) && maps.Equal(counts, map[string]int{
		"gate/recipe-discovery": 46, "gate/recipe-run": 9,
		"gate/package-gate": 1, "gate/gate-observation": 1,
		"start/director": 1, "prompt/director": 4,
		"start/planner": 3, "prompt/planner": 3,
		"start/implementer": 1, "prompt/implementer": 1,
		"start/verifier": 10, "prompt/verifier": 10,
	})
}

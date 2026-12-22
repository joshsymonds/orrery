package suite

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

// Mutate each dimension independently. Unexpected roles cannot hide behind
// a matching total, and an extra wake costs work even on a reused process.
func TestDeliveryWorkRejectsExtraCalls(t *testing.T) {
	t.Parallel()
	for _, e := range []journeys.Event{
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "step-judge", Phase: "start"},
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "purpose", Phase: "start"},
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "warden", Phase: "start"},
		{Source: "peer", Kind: journeys.Prompt, Name: "turn", Role: "director", Phase: "start"},
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "verifier", Phase: "start"},
		{Source: "peer", Kind: journeys.Command, Name: "orrery", Role: "verifier", Phase: "start"},
		{Source: "owner", Kind: journeys.Intervention, Name: "ask"},
		{Source: "owner", Kind: journeys.Recovery, Name: "retry"},
		{Source: "warden", Kind: journeys.Ruling, Name: "grant"},
		{Source: "director", Kind: journeys.Protocol, Name: "stale-wake"},
	} {
		if withinDeliveryBudget([]journeys.Event{e}, map[string]int{}) {
			t.Errorf("missed extra %s %s", e.Role, e.Name)
		}
	}
	if withinDeliveryBudget(nil, map[string]int{"start/verifier": 1}) {
		t.Fatal("missed absent work")
	}
	if !withinDeliveryBudget(nil, map[string]int{}) {
		t.Fatal("empty budget")
	}
	c := released.Counts{Published: 1, Checked: 2, Discover: 12, Run: 4, Gates: 1}
	measured := func() bool {
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return ordinaryProofWork(
			[]journeys.Event{
				{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data},
			},
		)
	}
	if !measured() {
		t.Fatal("lost planned work")
	}
	for _, n := range []*int{&c.Published, &c.Checked, &c.Discover, &c.Run, &c.Gates} {
		*n++
		if measured() {
			t.Fatal("extra proof work")
		}
		*n--
	}
}

func TestDeliveryRejectsSubstitutedVerifierPrompts(t *testing.T) {
	t.Parallel()
	review := journeys.Event{
		Kind:   journeys.Prompt,
		Phase:  "start",
		Source: "peer",
		Role:   "verifier",
		Data:   []byte(ordinaryTestPrompt(t, ordinaryTestBrief, ordinaryObligations()...)),
	}
	for _, prompt := range []string{string(review.Data), "", "Judge execution separately.\nReview expectation \"exp\"\nEvidence null"} {
		got := review
		got.Data = []byte(prompt)
		if withinDeliveryBudget(
			[]journeys.Event{got},
			map[string]int{"prompt/verifier": 1},
		) != (prompt == string(review.Data)) {
			t.Errorf("wrong verdict for %q", prompt)
		}
	}
}

// Compare the actual input and command output sizes independently of the work verdict.
func TestDeliveryWorkMeasuresStepBytes(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{"check greeting", strings.Repeat("你好", 1<<16)} {
		rec := observe.New()
		rt := runtime{}
		play := rt.instrument(rec, func(_ context.Context, step *turn) (string, error) {
			finish := step.command([]string{"git", "status"})
			finish(false, len("clean\n"))
			return "done", nil
		})
		step := &turn{}
		step.Attempt, step.Args, step.Prompt = "writer", []string{"--agent", "implementer"}, prompt
		for _, start := range []bool{true, false} {
			step.Start = start
			if _, err := play(t.Context(), step); err != nil {
				t.Fatal(err)
			}
		}
		events := rec.Snapshot()
		work := map[string]int{"start/implementer": 1, "prompt/implementer": 1, "implementer/git": 1}
		if !withinDeliveryBudget(events, work) {
			t.Error("input size changed the work verdict")
		}
		sum, err := timeline.Summarize(events)
		if err != nil || sum.PromptBytes != len(prompt) || sum.Attempts["implementer"] != 1 {
			t.Fatalf("step measured %d prompt bytes, attempts %v, error %v", sum.PromptBytes, sum.Attempts, err)
		}
		var output, reply int
		for _, e := range events {
			if e.Kind == journeys.Prompt && e.Phase == "end" && e.Attempt == step.Attempt {
				reply += e.Bytes
				if len(e.Data) != 0 {
					t.Error("reply content should stay private")
				}
			}
			if e.Kind == journeys.Command && e.Phase == "end" && e.Attempt == step.Attempt {
				output += e.Bytes
			}
		}
		if reply != len("done") || sum.ReplyBytes != reply {
			t.Errorf("step measured %d reply bytes", reply)
		}
		if output != len("clean\n") {
			t.Errorf("step measured %d command output bytes", output)
		}
	}
}

func TestDeliveryWorkSeparatesDirectorEventsFromCommands(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"orrery", "tee", "combined"} {
		event := journeys.Event{Source: "director", Kind: journeys.Protocol, Name: name}
		command := journeys.Event{Source: "peer", Role: "director", Kind: journeys.Command, Phase: "start", Name: name}
		if withinDeliveryBudget([]journeys.Event{event}, map[string]int{"director/" + name: 1}) {
			t.Errorf("Director event replaced %s command", name)
		}
		if withinDeliveryBudget([]journeys.Event{command}, map[string]int{"event/director/" + name: 1}) {
			t.Errorf("Director command replaced %s event", name)
		}
		if !withinDeliveryBudget([]journeys.Event{event, command}, map[string]int{
			"event/director/" + name: 1, "director/" + name: 1,
		}) {
			t.Errorf("lost distinct %s event and command", name)
		}
	}
	if ordinaryBudget()["event/director/combined"] != 1 || moveCommands(nil, true, 1)["event/director/combined"] != 0 {
		t.Error("only a successful delivery owes the combined event")
	}
}

func withinDeliveryBudget(events []journeys.Event, remaining map[string]int) bool {
	for _, e := range events {
		if e.Source == "peer" && e.Phase == "start" && e.Kind == journeys.Prompt && e.Role == "verifier" {
			if _, err := parseOrdinaryReview(string(e.Data)); err != nil {
				return false
			}
		}
	}
	return exactPeerWork(events, remaining)
}

// Scenarios with several verifier duties check each assignment against its
// own schema. Count actual starts, prompts and commands for all of them.
func exactPeerWork(events []journeys.Event, remaining map[string]int) bool {
	for _, e := range events {
		var key string
		switch {
		case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
			return false
		case e.Source == "director":
			key = "event/director/" + e.Name
		case e.Source != "peer" || e.Phase != "start":
			continue
		case e.Kind == journeys.Process && e.Name == "model":
			key = "start/" + e.Role
		case e.Kind == journeys.Prompt:
			key = "prompt/" + e.Role
		case e.Kind == journeys.Command:
			key = e.Role + "/" + e.Name
		default:
			continue
		}
		if remaining[key] <= 0 {
			return false
		}
		remaining[key]--
	}
	for _, n := range remaining {
		if n != 0 {
			return false
		}
	}
	return true
}

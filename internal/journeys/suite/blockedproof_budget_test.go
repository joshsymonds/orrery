package suite

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Some repairs require decisions outside the integrated release review.
// Charge those prompts and rulings by purpose. The shared delivery budget
// counts the remaining work, including all model starts.
func repairWork(events []journeys.Event, budget map[string]int) bool {
	if !repairAttempts(events) {
		return false
	}
	common := make([]journeys.Event, 0, len(events))
	special := map[string]string{}
	for _, e := range events {
		var key string
		switch {
		case e.Kind == journeys.Ruling && e.Phase == "end":
			switch {
			case e.Source == blockedSource && e.Name == blockedJudgment && e.Role == "verifier" &&
				special[e.Attempt] == "recovery":
				key = "ruling/recovery/" + e.Outcome
			case e.Source == "reviewer" && e.Name == findingReview && e.Role == findingReviewer:
				key = "ruling/finding/" + e.Outcome
			default:
				return false
			}
		case e.Source == "peer" && e.Kind == journeys.Command && e.Phase == "start" && special[e.Attempt] != "":
			key = special[e.Attempt] + "/" + e.Name
		case e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" &&
			e.Role == "verifier" && !ordinaryReviewPrompt(string(e.Data)):
			switch prompt := string(e.Data); {
			case strings.Contains(prompt, blockedAsk):
				special[e.Attempt] = "recovery"
			case findingVerifying.MatchString(prompt) && strings.Contains(prompt, "\nFinding "+findingPrintsBefore+": "):
				special[e.Attempt] = "finding"
			case fanoutDesignRange.MatchString(prompt) && strings.Contains(prompt, "read-only design judge"):
				special[e.Attempt] = "design"
			default:
				return false
			}
			key = "prompt/" + special[e.Attempt]
		default:
			common = append(common, e)
			continue
		}
		if budget[key] == 0 {
			return false
		}
		budget[key]--
	}
	return withinDeliveryBudget(common, budget)
}

// A resumed Director owns more than one turn. Each other model is
// commissioned for a single decision, including an interrupted one.
func repairAttempts(events []journeys.Event) bool {
	started := map[string]string{}
	prompted := map[string]bool{}
	for _, e := range events {
		if e.Source != "peer" || e.Phase != "start" {
			continue
		}
		switch e.Kind {
		case journeys.Tool,
			journeys.Protocol,
			journeys.Proof,
			journeys.Ruling,
			journeys.Intervention,
			journeys.Recovery,
			journeys.Barrier,
			journeys.Cleanup:
			continue
		case journeys.Process:
			if e.Name != "model" || e.Attempt == "" || e.Role == "" || started[e.Attempt] != "" {
				return false
			}
			started[e.Attempt] = e.Role
		case journeys.Prompt:
			if e.Name != "turn" || started[e.Attempt] != e.Role || (e.Role != "director" && prompted[e.Attempt]) {
				return false
			}
			prompted[e.Attempt] = true
		case journeys.Command:
			if !prompted[e.Attempt] || started[e.Attempt] != e.Role {
				return false
			}
		}
	}
	return len(started) == len(prompted)
}

// Bind each prompt and command to the process that ran it. A role-wide
// total alone cannot distinguish a second turn from an unprompted launch.
func TestBlockedproofRepairAttempts(t *testing.T) {
	t.Parallel()
	launch := journeys.Event{
		Source:  "peer",
		Kind:    journeys.Process,
		Name:    "model",
		Role:    "verifier",
		Phase:   "start",
		Attempt: "first",
	}
	prompt := launch
	prompt.Kind, prompt.Name = journeys.Prompt, "turn"
	prompt.Data = []byte(ordinaryTestPrompt(t, ordinaryTestBrief, ordinaryObligations()...))
	command := launch
	command.Kind, command.Name = journeys.Command, "git"
	trace := []journeys.Event{launch, prompt, command, launch, prompt, command}
	for i := 3; i < len(trace); i++ {
		trace[i].Attempt = "second"
	}
	paid := func(events []journeys.Event) bool {
		return repairWork(events, map[string]int{"start/verifier": 2, "prompt/verifier": 2, "verifier/git": 2})
	}
	if !paid(trace) {
		t.Fatal("rejected separate reviews")
	}
	for i, event := range trace {
		if paid(slices.Delete(slices.Clone(trace), i, i+1)) || paid(append(slices.Clone(trace), event)) {
			t.Errorf("accepted missing or repeated %s", event.Kind)
		}
		changed := slices.Clone(trace)
		changed[i].Attempt = "unrelated"
		if paid(changed) {
			t.Errorf("accepted misattributed %s", event.Kind)
		}
	}
	changed := slices.Clone(trace)
	changed[4].Attempt = "first"
	if paid(changed) {
		t.Error("accepted a repeated wake and an idle launch")
	}
	// A held recovery only reads its prompt. It cannot spend the release
	// reviewer's command budget even though both processes are verifiers.
	recovery := []journeys.Event{launch, prompt, trace[3], trace[4], trace[5], trace[5]}
	recovery[1].Data = []byte(blockedAsk)
	charged := func() bool {
		return repairWork(
			recovery,
			map[string]int{"start/verifier": 2, "prompt/recovery": 1, "prompt/verifier": 1, "verifier/git": 2},
		)
	}
	if !charged() {
		t.Fatal("rejected a held recovery followed by release review")
	}
	recovery[4].Attempt = "first"
	if charged() {
		t.Fatal("charged a recovery command to the release review")
	}
}

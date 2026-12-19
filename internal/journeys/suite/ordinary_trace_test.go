package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestOrdinaryDecisions(t *testing.T) {
	t.Parallel()
	var path []journeys.Event
	for i, role := range []string{"director", "planner", "implementer", "verifier", "director"} {
		id := string(rune('a' + i))
		e := journeys.Event{
			Kind:    journeys.Process,
			Name:    "model",
			Phase:   "start",
			Source:  "peer",
			Attempt: role,
			Role:    role,
		}
		if i < 4 {
			path = append(path, e)
		}
		e.Kind, e.Name, e.ID = journeys.Prompt, "turn", id
		path = append(path, e)
		e.Phase, e.Cause, e.Outcome = "end", id, "ok"
		path = append(path, e)
	}
	if !ordinaryDecisions(path) {
		t.Fatal("refused ordinary sequence")
	}
	for label, edit := range map[string]func([]journeys.Event){
		"unknown process":    func(es []journeys.Event) { es[0].Role = "unknown" },
		"failed":             func(es []journeys.Event) { es[5].Outcome = "failed" },
		"no reply":           func(es []journeys.Event) { es[8].Kind = journeys.Command },
		"unrelated reply":    func(es []journeys.Event) { es[11].Cause = "a" },
		"early handoff":      func(es []journeys.Event) { es[4], es[2] = es[2], es[4] },
		"restarted director": func(es []journeys.Event) { es[12].Attempt = "resume" },
		"substitution":       func(es []journeys.Event) { es[7].Role = "verifier" },
		"metadata":           func(es []journeys.Event) { es[1].Name = "metadata" },
	} {
		mutated := slices.Clone(path)
		edit(mutated)
		if ordinaryDecisions(mutated) {
			t.Errorf("accepted %s", label)
		}
	}
	for _, extra := range []journeys.Event{path[0], path[1], {Kind: journeys.Ruling}, {Kind: journeys.Intervention}, {Kind: journeys.Recovery}} {
		if ordinaryDecisions(append(slices.Clone(path), extra)) {
			t.Errorf("accepted extra %s", extra.Kind)
		}
	}
}

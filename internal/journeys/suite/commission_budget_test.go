package suite

import (
	"maps"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestCommissionRejectsUnexpectedWork(t *testing.T) {
	t.Parallel()
	for _, name := range []string{commissionCLI, "commission-query"} {
		candidates := commissionBudget(name, nil)
		if candidates["start/verifier"] < 1 {
			t.Fatal("missing verifier")
		}
		const discovery = "gate/recipe-discovery"
		events := []journeys.Event{budgetExample(discovery)}
		candidates[discovery]--
		for key, n := range candidates {
			for range n {
				events = append(events, budgetExample(key))
			}
		}
		if !commissionWork(name, events) {
			t.Fatalf("rejected %s budget", name)
		}
		if commissionWork(name, events[1:]) || commissionWork(name, append(events, events[0])) {
			t.Fatalf("%s accepted a missing or extra discovery", name)
		}
		for _, e := range []journeys.Event{{Source: "peer", Kind: journeys.Process, Name: "model", Role: "verifier", Phase: "start"}, {Source: "peer", Kind: journeys.Command, Name: "git", Role: "verifier", Phase: "start"}, {Source: "warden", Kind: journeys.Ruling}, {Source: "owner", Kind: journeys.Intervention}} {
			if commissionWork(name, append(events, e)) {
				t.Fatalf("%s accepted extra %v", name, e)
			}
		}
	}
}

// Start and command counts are independent of prompt size, timing and cost.
// The CLI's task has separate assessment and claim calls before final review.
func commissionBudget(name string, events []journeys.Event) map[string]int {
	b := ordinaryCommands(events)
	b["reviewer/ordinary-review"] = 1
	b["gate/gate-observation"] = 1
	if name == commissionCLI {
		// The baseline and both task-gate obligations reserve directly
		// from their inventories, saving one discovery each. All eleven
		// recipes still run, including the witness and candidate.
		b["gate/recipe-discovery"], b["gate/recipe-run"] = 68, 11
		b["gate/package-gate"], b["gate/changed-package-gate"] = 2, 1
		b["implementer/git"] = 5
		b["verifier/git"], b["verifier/orrery"] = 24, 56
		// The witness and the candidate each take one claim call, which also
		// rules on coverage.
		b["reviewer/assessment"], b["reviewer/claim"] = 5, 3
		b["start/verifier"], b["prompt/verifier"] = 9, 9
		b["start/"+parsimonyRole], b["prompt/"+parsimonyRole] = 1, 1
		b[parsimonyRole+"/git"], b["reviewer/specialist-step"] = 5, 1
	} else {
		b["gate/recipe-discovery"], b["gate/recipe-run"], b["gate/package-gate"] = 12, 4, 1
		b["implementer/git"], b["implementer/psql"] = 3, 5
		b["verifier/git"], b["verifier/psql"] = 4, 1
	}
	return b
}

func commissionKey(e journeys.Event) string {
	switch {
	case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
		return "unexpected"
	case e.Source == "gate-observer":
		return "gate/" + e.Name
	case e.Source == "reviewer":
		return "reviewer/" + e.Name
	case e.Source == "director":
		return "event/director/" + e.Name
	case e.Source != "peer" || e.Phase != "start":
		return ""
	case e.Kind == journeys.Process && e.Name == "model":
		return "start/" + e.Role
	case e.Kind == journeys.Prompt:
		return "prompt/" + e.Role
	case e.Kind == journeys.Command:
		return e.Role + "/" + e.Name
	}
	return ""
}

func commissionWork(name string, events []journeys.Event) bool {
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	return maps.Equal(got, commissionBudget(name, events))
}

// Each reviewer observation must come from a distinct launched attempt.
func commissionAttribution(events []journeys.Event) bool {
	pending := map[string]string{}
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Process && e.Phase == "start" &&
			(e.Role == "verifier" || e.Role == parsimonyRole) {
			if _, exists := pending[e.Attempt]; exists || e.Attempt == "" {
				return false
			}
			pending[e.Attempt] = e.Role
		}
		if e.Source == "reviewer" {
			role := "verifier"
			if e.Name == "specialist-step" {
				role = parsimonyRole
			}
			if pending[e.Attempt] != role {
				return false
			}
			pending[e.Attempt] = ""
		}
	}
	for _, role := range pending {
		if role != "" {
			return false
		}
	}
	return true
}

func budgetExample(key string) journeys.Event {
	a, b, _ := strings.Cut(key, "/")
	e := journeys.Event{Source: "peer", Phase: "start", Name: b, Role: a, Kind: journeys.Command}
	switch a {
	case "gate":
		e.Source = "gate-observer"
	case "reviewer":
		e.Source = a
	case "event":
		e.Source, e.Name, _ = strings.Cut(b, "/")
	case "start":
		e.Kind, e.Name, e.Role = journeys.Process, "model", b
	case "prompt":
		e.Kind, e.Name, e.Role = journeys.Prompt, "turn", b
	}
	return e
}

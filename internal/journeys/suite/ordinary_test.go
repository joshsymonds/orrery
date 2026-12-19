package suite

import (
	"github.com/joshsymonds/orrery/internal/journeys"
)

// ordinaryDelivery compares the same owner request against a separate, explicit decision trace.
func ordinaryDelivery() journeys.Scenario {
	sc := proposal()
	sc.Name = "ordinary-delivery"
	sc.Smoke = false
	sc.Required = append(sc.Required, "ordinary-decisions")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(check(events), journeys.Check{Name: "ordinary-decisions", Pass: ordinaryDecisions(events)})
	}
	return sc
}

func ordinaryDecisions(events []journeys.Event) bool {
	roles := []string{"director", "planner", "implementer", "verifier", "director"}
	started := map[string]string{}
	attempts := map[string]string{}
	var count int
	for _, e := range events {
		switch {
		case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
			return false
		case e.Phase != "start":
			continue
		case e.Kind == journeys.Process && e.Name == "model":
			if e.Source != "peer" || e.Attempt == "" || e.Role == "" || started[e.Attempt] != "" || attempts[e.Role] != "" {
				return false
			}
			started[e.Attempt], attempts[e.Role] = e.Role, e.Attempt
		case e.Kind == journeys.Prompt:
			if e.Source != "peer" || count >= len(roles) || e.Role != roles[count] || started[e.Attempt] != e.Role {
				return false
			}
			count++
		}
	}
	return count == len(roles) && len(started) == len(roles)-1
}

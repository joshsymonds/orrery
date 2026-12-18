package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestFleetRejectsUnexpectedWardenWork(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("fleet", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range cases {
		if !slices.Contains(sc.Required, "warden-work") {
			t.Errorf("%s missing Warden budget", sc.Name)
			continue
		}
		var events []journeys.Event
		add := func(kind journeys.Kind, name string) {
			events = append(
				events,
				journeys.Event{Source: "peer", Role: "warden", Kind: kind, Name: name, Phase: "start"},
			)
		}
		switch sc.Name {
		case "fleet-stall":
			add(journeys.Process, "model")
			add(journeys.Prompt, "turn")
			for range 3 {
				add(journeys.Command, "orrery")
			}
		case "fleet-contention", "fleet-remote-only":
			for range 2 {
				add(journeys.Process, "model")
				add(journeys.Prompt, "turn")
			}
			add(journeys.Command, "orrery")
			if sc.Name == "fleet-contention" {
				add(journeys.Command, "orrery")
			}
		}
		check := func(want bool) {
			t.Helper()
			checks := sc.Verdict(events)
			i := slices.IndexFunc(checks, func(c journeys.Check) bool { return c.Name == "warden-work" })
			if i < 0 || checks[i].Pass != want {
				t.Errorf("%s Warden work with %d events, want pass=%v", sc.Name, len(events), want)
			}
		}
		check(true)
		for _, e := range []journeys.Event{
			{Kind: journeys.Process, Name: "model"},
			{Kind: journeys.Prompt, Name: "turn"},
			{Kind: journeys.Command, Name: "orrery"},
		} {
			add(e.Kind, e.Name)
			check(false)
			events = events[:len(events)-1]
		}
		if len(events) > 0 {
			events = events[1:]
			check(false)
		}
	}
}

// Count starts, including attempts that never return. The case verdicts separately
// check board contents, decisions and effects. A grant alone is not a Warden wake.
func requireWardenWork(sc *journeys.Scenario) {
	type counts struct{ processes, prompts, commands int }
	var want counts
	switch sc.Name {
	case "fleet-stall": // One host Warden reads the board and both commands.
		want = counts{1, 1, 3}
	case "fleet-contention": // Decide which work waits, then release it after capacity returns.
		want = counts{2, 2, 2}
	case "fleet-remote-only": // The fleet Warden reads the board. The host Warden waits.
		want = counts{2, 2, 1}
	}
	sc.Required = append(slices.Clone(sc.Required), "warden-work")
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		var got counts
		for _, e := range events {
			if e.Source != "peer" || e.Role != "warden" || e.Phase != "start" {
				continue
			}
			switch {
			case e.Kind == journeys.Process && e.Name == "model":
				got.processes++
			case e.Kind == journeys.Prompt:
				got.prompts++
			case e.Kind == journeys.Command:
				got.commands++
			}
		}
		return append(verdict(events), journeys.Check{Name: "warden-work", Pass: got == want})
	}
}

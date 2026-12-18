package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestFleetWorkRegistration(t *testing.T) {
	t.Parallel()
	sc := fleetWork()
	want := []string{"director-dispatch", "remote-placement", "overlap", "completion", "prerequisite"}
	if sc.Name != "fleet-work" || !slices.Equal(sc.Groups, []string{"fleet"}) || sc.Smoke || sc.Sad ||
		!slices.Equal(sc.Required, want) {
		t.Fatalf("unexpected registration %s %v %v", sc.Name, sc.Groups, sc.Required)
	}
	if sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil || sc.Cleanup == nil {
		t.Fatal("incomplete scenario")
	}
}

// One complete run. worker-b finishes first: independent completion order is
// not promised, only that neither ends before release.
func fleetWorkTrace() []journeys.Event {
	dispatch := func(id, name, host, step string) journeys.Event {
		return journeys.Event{ID: id, Source: "peer", Kind: journeys.Tool, Name: name, Phase: "end",
			Outcome: "ok", Role: "director", Attempt: "process-1", Host: host, Data: []byte(step)}
	}
	hold := func(id, host, step string) journeys.Event {
		return journeys.Event{ID: id, Source: "peer", Kind: journeys.Barrier, Name: fleetStart, Phase: "hold",
			Attempt: "process-" + host, Host: host, Data: []byte(step)}
	}
	done := func(id, cause, name, data string) journeys.Event {
		return journeys.Event{ID: id, Cause: cause, Source: "peer", Kind: journeys.Command, Name: name,
			Phase: "end", Outcome: "ok", Data: []byte(data)}
	}
	return []journeys.Event{
		dispatch("dispatch-a", fleetDispatch, "worker-a", "step-a"),
		hold("hold-a", "worker-a", "step-a"),
		dispatch("dispatch-b", fleetDispatch, "worker-b", "step-b"),
		hold("hold-b", "worker-b", "step-b"),
		{ID: "release", Source: "owner", Kind: journeys.Barrier, Name: fleetStart, Phase: "release"},
		done("end-b", "hold-b", fleetWorkDone, "worker-b"),
		done("end-a", "hold-a", fleetWorkDone, "worker-a"),
		dispatch("dispatch-c", fleetDependent, "worker-a", "step-c"),
		{ID: "start-c", Source: "peer", Kind: journeys.Command, Name: fleetDependentWork, Phase: "start",
			Attempt: "process-c", Host: "worker-a", Data: []byte("step-c")},
		done("end-c", "start-c", fleetDependentWork, "worker-a\nworker-b"),
	}
}

type fleetEdit func([]journeys.Event) []journeys.Event

func fleetIndex(events []journeys.Event, id string) int {
	i := slices.IndexFunc(events, func(e journeys.Event) bool { return e.ID == id })
	if i < 0 {
		panic("no event " + id)
	}
	return i
}

func fleetChange(id string, f func(*journeys.Event)) fleetEdit {
	return func(events []journeys.Event) []journeys.Event {
		f(&events[fleetIndex(events, id)])
		return events
	}
}

func fleetMove(id, other string, after bool) fleetEdit {
	return func(events []journeys.Event) []journeys.Event {
		i := fleetIndex(events, id)
		e := events[i]
		events = slices.Delete(events, i, i+1)
		j := fleetIndex(events, other)
		if after {
			j++
		}
		return slices.Insert(events, j, e)
	}
}

func fleetDrop(id string) fleetEdit {
	return func(events []journeys.Event) []journeys.Event {
		i := fleetIndex(events, id)
		return slices.Delete(events, i, i+1)
	}
}

func fleetRepeat(id string) fleetEdit {
	return func(events []journeys.Event) []journeys.Event {
		e := events[fleetIndex(events, id)]
		e.ID += "-again"
		return append(events, e)
	}
}

func fleetEdited(edits ...fleetEdit) []journeys.Event {
	events := fleetWorkTrace()
	for _, edit := range edits {
		events = edit(events)
	}
	return events
}

func TestFleetWorkVerdictAccepts(t *testing.T) {
	t.Parallel()
	sc := fleetWork()
	for name, events := range map[string][]journeys.Event{
		"complete": fleetEdited(),
		// A dispatched execution can report before the Director's tool returns.
		"started before tool returned": fleetEdited(
			fleetMove("hold-a", "dispatch-a", false),
			fleetMove("start-c", "dispatch-c", false),
		),
	} {
		if err := journeys.Verify(sc.Required, sc.Verdict(events)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFleetWorkVerdictRejects(t *testing.T) {
	t.Parallel()
	sc := fleetWork()
	host := func(h string) func(*journeys.Event) { return func(e *journeys.Event) { e.Host = h } }
	attempt := func(a string) func(*journeys.Event) { return func(e *journeys.Event) { e.Attempt = a } }
	data := func(d string) func(*journeys.Event) { return func(e *journeys.Event) { e.Data = []byte(d) } }
	failed := func(e *journeys.Event) { e.Outcome = "failed" }
	for _, tc := range []struct {
		name, fails string
		edits       []fleetEdit
	}{
		{"owner shortcut", "director-dispatch", []fleetEdit{
			fleetChange("dispatch-b", func(e *journeys.Event) { e.Source = "owner" }),
		}},
		{"refused dispatch", "director-dispatch", []fleetEdit{fleetChange("dispatch-b", failed)}},
		{"one host requested twice", "director-dispatch", []fleetEdit{
			fleetChange("dispatch-b", host("worker-a")), fleetChange("hold-b", host("worker-a")),
		}},
		{"no dependent dispatch", "director-dispatch", []fleetEdit{fleetDrop("dispatch-c")}},
		{"local fallback", "remote-placement", []fleetEdit{fleetChange("hold-b", host("controller"))}},
		{"wrong node", "remote-placement", []fleetEdit{fleetChange("hold-b", host("worker-a"))}},
		{"ran in the Director", "remote-placement", []fleetEdit{fleetChange("hold-a", attempt("process-1"))}},
		{"unattributed execution", "remote-placement", []fleetEdit{fleetChange("hold-b", data("step-x"))}},
		{"duplicate execution", "remote-placement", []fleetEdit{fleetRepeat("hold-b")}},
		{"dependent ran locally", "remote-placement", []fleetEdit{fleetChange("start-c", host("controller"))}},
		{"started after release", "overlap", []fleetEdit{fleetMove("hold-b", "release", true)}},
		{"ended before release", "overlap", []fleetEdit{fleetMove("end-a", "release", false)}},
		{"never released", "overlap", []fleetEdit{fleetDrop("release")}},
		{"released twice", "overlap", []fleetEdit{fleetRepeat("release")}},
		{"one process held twice", "overlap", []fleetEdit{fleetChange("hold-b", attempt("process-worker-a"))}},
		{"failed work", "completion", []fleetEdit{fleetChange("end-b", failed)}},
		{"lost work", "completion", []fleetEdit{fleetDrop("end-b")}},
		{"duplicate result", "completion", []fleetEdit{fleetRepeat("end-a")}},
		{"dependent before input", "prerequisite", []fleetEdit{fleetMove("start-c", "end-a", false)}},
		{"dispatched before input", "prerequisite", []fleetEdit{fleetMove("dispatch-c", "end-a", false)}},
		{"stale input", "prerequisite", []fleetEdit{fleetChange("end-c", data("worker-a"))}},
		{"failed dependent", "prerequisite", []fleetEdit{fleetChange("end-c", failed)}},
	} {
		var seen bool
		for _, c := range sc.Verdict(fleetEdited(tc.edits...)) {
			if c.Name != tc.fails {
				continue
			}
			if seen || c.Pass {
				t.Errorf("%s: %s passed or repeated", tc.name, tc.fails)
			}
			seen = true
		}
		if !seen {
			t.Errorf("%s: no %s check", tc.name, tc.fails)
		}
	}
}

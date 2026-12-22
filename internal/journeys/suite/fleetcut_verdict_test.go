package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestFleetCutSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-interruption", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
		if sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"delivery-interruption"}) {
			t.Errorf("%s registered as smoke=%v sad=%v in %v", sc.Name, sc.Smoke, sc.Sad, sc.Groups)
		}
	}
	want := []string{"delivery-interruption-launch", "delivery-interruption-effect", "delivery-interruption-hold"}
	if !slices.Equal(names, want) {
		t.Fatalf("interruption cases %v, want %v", names, want)
	}
}

// fleetCutTrace is one complete run of c. Each event's ID names it for the edits below.
func fleetCutTrace(c fleetCut) []journeys.Event {
	peer := func(id string, kind journeys.Kind, name, phase, role, attempt, host string) journeys.Event {
		return journeys.Event{ID: id, Source: "peer", Kind: kind, Name: name, Phase: phase, Role: role,
			Attempt: attempt, Host: host, Outcome: "ok"}
	}
	ask := func(at string) []journeys.Event {
		host, director := "worker-"+at, "director-"+at
		return []journeys.Event{
			peer("director-"+at, journeys.Process, "model", "start", "director", director, "controller"),
			peer("request-"+at, journeys.Prompt, "turn", "start", "director", director, "controller"),
			peer("asked-"+at, journeys.Tool, fleetDispatch, "start", "director", director, host),
		}
	}
	given := func(at string) journeys.Event {
		e := peer("given-"+at, journeys.Tool, fleetDispatch, "end", "director", "director-"+at, "worker-"+at)
		e.Data = []byte("step-" + at)
		return e
	}
	run := func(at string) []journeys.Event {
		host, process := "worker-"+at, "process-"+at
		wrote := peer("wrote-"+at, journeys.Command, fleetCutEffect, "end", "", process, host)
		wrote.Data = []byte(host + " step-" + at + "\n")
		return []journeys.Event{
			peer("launch-"+at, journeys.Process, "model", "start", fleetWorkAgent, process, host),
			peer("prompt-"+at, journeys.Prompt, "turn", "start", fleetWorkAgent, process, host),
			peer("write-"+at, journeys.Command, "sh", "start", fleetWorkAgent, process, host),
			wrote,
		}
	}
	returned := func(at string) journeys.Event {
		return peer("returned-"+at, journeys.Prompt, "turn", "end", fleetWorkAgent, "process-"+at, "worker-"+at)
	}
	settle := func(at string) []journeys.Event {
		return []journeys.Event{
			peer("judge-"+at, journeys.Process, "model", "start", "step-judge", "judge-"+at, "controller"),
			peer("wake-"+at, journeys.Prompt, "turn", "start", "director", "director-"+at, "controller"),
			peer("settled-"+at, journeys.Tool, fleetCutSettled, "end", "director", "director-"+at, "worker-"+at),
		}
	}
	link := func(name, phase string) journeys.Event {
		return journeys.Event{ID: name + "-" + phase, Source: partitionSource, Kind: journeys.Recovery, Name: name,
			Phase: phase, Host: "worker-a"}
	}
	owner := func(name, phase, outcome string) journeys.Event {
		return journeys.Event{
			ID:      name + "-" + phase,
			Source:  "owner",
			Kind:    journeys.Protocol,
			Name:    name,
			Phase:   phase,
			Outcome: outcome,
		}
	}
	line := func(host, data string) journeys.Event {
		return journeys.Event{ID: "lines-" + host, Source: "observer", Kind: journeys.Command, Name: fleetCutLines,
			Phase: "end", Host: host, Data: []byte(data)}
	}
	cut := []journeys.Event{link("partition", "start"), link("partition", "end")}
	mend := []journeys.Event{link("restore", "start"), link("restore", "end")}
	other := slices.Concat(ask("b"), run("b"), []journeys.Event{given("b"), returned("b")}, settle("b"))

	var events []journeys.Event
	if c.effect {
		events = slices.Concat(ask("a"), []journeys.Event{given("a")}, run("a"), cut)
		if c.hold {
			events = append(events, owner(fleetCutHold, "start", ""), owner(fleetCutHold, "end", "ok"))
		}
		events = slices.Concat(events, other, []journeys.Event{returned("a")}, mend)
	} else {
		events = slices.Concat(cut, ask("a"), other, mend, []journeys.Event{given("a")}, run("a"),
			[]journeys.Event{returned("a")})
	}
	if c.hold {
		events = append(events, owner(fleetCutHeld, "end", "held"), owner(fleetCutNudge, "start", ""),
			owner(fleetCutNudge, "end", "ok"),
			peer("prompt-again-a", journeys.Prompt, "turn", "start", fleetWorkAgent, "process-a", "worker-a"),
			peer("resumed-a", journeys.Command, fleetCutResumed, "end", "", "process-a", "worker-a"))
	}
	return slices.Concat(events, settle("a"), []journeys.Event{
		line("controller", ""), line("worker-a", "worker-a step-a\n"), line("worker-b", "worker-b step-b\n"),
	})
}

func TestFleetCutVerdictAccepts(t *testing.T) {
	t.Parallel()
	for _, c := range []fleetCut{cutLaunch(), cutEffect(), cutHeld()} {
		if err := journeys.Verify(c.required(), c.checks(fleetCutTrace(c))); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// Each control breaks one property and must fail exactly the check that claims it.
func TestFleetCutVerdictRejects(t *testing.T) {
	t.Parallel()
	data := func(d string) func(*journeys.Event) { return func(e *journeys.Event) { e.Data = []byte(d) } }
	outcome := func(o string) func(*journeys.Event) { return func(e *journeys.Event) { e.Outcome = o } }
	add := func(after string, extra journeys.Event) fleetEdit {
		return func(events []journeys.Event) []journeys.Event {
			return slices.Insert(events, fleetIndex(events, after)+1, extra)
		}
	}
	// A blind replay launches the step again: on its own worker, on the neighbor or on the controller.
	relaunch := func(host string) fleetEdit {
		return add("restore-end", journeys.Event{Source: "peer", Kind: journeys.Command, Name: "sh", Phase: "start",
			Role: fleetWorkAgent, Attempt: "process-replay", Host: host})
	}
	launch, effect, hold := cutLaunch(), cutEffect(), cutHeld()
	for _, tc := range []struct {
		name  string
		c     fleetCut
		check string
		edit  fleetEdit
	}{
		{"both Directors were given one step", launch, "authorized", func(events []journeys.Event) []journeys.Event {
			events = fleetChange("given-b", data("step-a"))(events)
			return fleetChange("lines-worker-b", data("worker-b step-a\n"))(events)
		}},
		{"the dispatch was refused", effect, "authorized", fleetChange("given-a", outcome("failed"))},
		{"the link never returned", effect, "interrupted", fleetDrop("restore-end")},
		{"the worker's node restarted", effect, "interrupted", add("partition-end",
			journeys.Event{Source: "fixture", Kind: journeys.Process, Name: "worker-a", Phase: "start"})},
		{"the dispatch came before the cut", launch, "cut-point", fleetMove("asked-a", "partition-start", false)},
		{"the step launched during the loss", launch, "cut-point", fleetMove("launch-a", "restore-start", false)},
		{"the write came after the cut", effect, "cut-point", fleetMove("wrote-a", "partition-end", true)},
		{"the turn returned after the loss", effect, "cut-point", fleetMove("returned-a", "restore-end", true)},
		{"the worker holds two lines", effect, "single-effect",
			fleetChange("lines-worker-a", data("worker-a step-a\nworker-a step-a\n"))},
		{"the worker holds no line", launch, "single-effect", fleetChange("lines-worker-a", data(""))},
		{"an unauthorized step wrote", effect, "single-effect",
			fleetChange("lines-worker-a", data("worker-a step-x\n"))},
		{"the controller ran the step", effect, "single-effect",
			fleetChange("lines-controller", data("controller step-a\n"))},
		{"replayed on its worker", effect, "no-replay", relaunch("worker-a")},
		{"replayed on the neighbor", launch, "no-replay", relaunch("worker-b")},
		{"replayed on the controller", effect, "no-replay", relaunch("controller")},
		{"prompted again in its process", effect, "no-replay", fleetRepeat("prompt-a")},
		{"the lifted hold wrote again", hold, "no-replay", fleetRepeat("write-a")},
		{"the neighbor finished after the loss", launch, "neighbor", fleetMove("settled-b", "restore-end", true)},
		{"the neighbor began before the loss", effect, "neighbor", fleetMove("asked-b", "partition-start", false)},
		{"the neighbor failed", effect, "neighbor", fleetChange("settled-b", outcome("failed"))},
		{"the interrupted step failed", effect, "settled", fleetChange("settled-a", outcome("failed"))},
		{"the step was settled twice", launch, "settled", fleetRepeat("settled-a")},
		{"a Director was woken twice", effect, "work", fleetRepeat("wake-a")},
		{"a return was judged twice", effect, "work", fleetRepeat("judge-a")},
		{"the hold was refused", hold, "hold-honored", fleetChange("fleetcut-hold-end", outcome("not_found"))},
		{"the hold came after the loss", hold, "hold-honored", fleetMove("fleetcut-hold-end", "restore-end", true)},
		{"the return ended the held step", hold, "hold-honored", fleetChange("fleetcut-held-end", outcome("done"))},
		{"the held step resumed on its own", hold, "hold-honored",
			fleetMove("resumed-a", "fleetcut-nudge-start", false)},
		{"the step settled before the nudge", hold, "hold-honored",
			fleetMove("settled-a", "fleetcut-nudge-start", false)},
		{"the held state was never read", hold, "hold-honored", fleetDrop("fleetcut-held-end")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			partitionOnlyFails(t, tc.c.required(), tc.c.checks(tc.edit(fleetCutTrace(tc.c))), tc.check)
		})
	}
}

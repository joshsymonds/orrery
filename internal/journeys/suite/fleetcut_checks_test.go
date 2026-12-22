package suite

import (
	"maps"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func (c fleetCut) required() []string {
	checks := []string{
		"authorized",
		"interrupted",
		"cut-point",
		"single-effect",
		"no-replay",
		"neighbor",
		"settled",
		"work",
	}
	if c.hold {
		checks = append(checks, "hold-honored")
	}
	return checks
}

// fleetCutView finds a case's events by position in the recorder's order.
type fleetCutView struct{ partitionView }

// one returns the position of the only event that matches, or -1 when none or several do.
func (v fleetCutView) one(match func(journeys.Event) bool) int {
	found := v.all(match)
	if len(found) != 1 {
		return -1
	}
	return found[0]
}

// ordered reports whether every position was found and each follows the one before it.
func ordered(at ...int) bool {
	last := -1
	for _, i := range at {
		if i <= last {
			return false
		}
		last = i
	}
	return true
}

func (v fleetCutView) ok(i int) bool { return i >= 0 && v.events[i].Outcome == "ok" }

func (v fleetCutView) owner(name, phase string) int {
	return v.one(partitionIs("owner", journeys.Protocol, name, phase))
}

// checks judges one case by event position:
//
//	authorized     each Director dispatched its own worker once and got its own step id
//	interrupted    worker-a's link dropped once and returned once, and no node process started or exited from the cut
//	               to the final read
//	cut-point      launch: the dispatch was asked for during the loss and answered after it, and the step's process
//	               started only after it. effect: the line was written before the cut, and the turn returned during it
//	single-effect  each worker's file holds exactly its own host and authorized step id, once, and the controller's
//	               holds nothing
//	no-replay      each step ran in one process on its worker, was given one prompt and wrote once. A lifted hold is
//	               one more prompt in the same process and no write
//	neighbor       the other worker's step was asked for, ran and was read done within the loss
//	settled        the interrupted step's Director read it done once, after the link returned
//	work           exactly two Directors, each with its request and one wake, and one judgment per step
//	hold-honored   the hold landed during the loss, still held once the return was recorded, and only the owner's
//	               nudge led to another turn and the step's end
func (c fleetCut) checks(events []journeys.Event) []journeys.Check {
	d := cutLink()
	v := fleetCutView{partitionView{d: d, events: events}}
	away, neighbor := d.worker, fleetWorkHosts()[1]
	cutStart, cutEnd := v.fleet(d.cut, "start"), v.fleet(d.cut, "end")
	mendStart := v.fleet(d.mend, "start")
	asked := func(host string) int { return v.one(fleetCutIs(journeys.Tool, fleetDispatch, "start", host)) }
	given := func(host string) int { return v.one(fleetCutIs(journeys.Tool, fleetDispatch, "end", host)) }
	wrote := func(host string) int { return v.one(fleetCutIs(journeys.Command, fleetCutEffect, "end", host)) }
	settled := func(host string) int { return v.one(fleetCutIs(journeys.Tool, fleetCutSettled, "end", host)) }
	launched := v.one(func(e journeys.Event) bool {
		return fleetCutIs(journeys.Process, "model", "start", away)(e) && e.Role == fleetWorkAgent
	})

	point := ordered(cutEnd, asked(away), mendStart, given(away)) && ordered(mendStart, launched, wrote(away))
	if c.effect {
		returned := v.at(fleetCutPartTurn("end", away))
		point = ordered(launched, wrote(away), cutStart, cutEnd, returned, mendStart)
	}
	checks := []journeys.Check{
		{Name: "authorized", Pass: v.authorized(given(away), given(neighbor))},
		{Name: "interrupted", Pass: v.disrupted() && v.nodesKept(cutStart)},
		{Name: "cut-point", Pass: point},
		{Name: "single-effect", Pass: v.singleEffect(given)},
		{Name: "no-replay", Pass: c.once(v)},
		{Name: "neighbor", Pass: ordered(cutEnd, asked(neighbor), wrote(neighbor), settled(neighbor), mendStart) &&
			v.ok(settled(neighbor))},
		{Name: "settled", Pass: ordered(mendStart, settled(away)) && v.ok(settled(away))},
		{Name: "work", Pass: v.work()},
	}
	if c.hold {
		held, resumed := v.owner(fleetCutHeld, "end"), v.one(fleetCutIs(journeys.Command, fleetCutResumed, "end", away))
		checks = append(checks, journeys.Check{Name: "hold-honored", Pass: ordered(
			cutEnd, v.owner(fleetCutHold, "start"), v.owner(fleetCutHold, "end"), mendStart, held,
			v.owner(fleetCutNudge, "start"), resumed, settled(away),
		) && v.ok(v.owner(fleetCutHold, "end")) && v.ok(v.owner(fleetCutNudge, "end")) &&
			v.events[held].Outcome == "held"})
	}
	return checks
}

func (v fleetCutView) authorized(a, b int) bool {
	if !v.ok(a) || !v.ok(b) {
		return false
	}
	first, second := v.events[a], v.events[b]
	return first.Role == "director" && second.Role == "director" && first.Attempt != second.Attempt &&
		len(first.Data) > 0 && len(second.Data) > 0 && string(first.Data) != string(second.Data)
}

func (v fleetCutView) nodesKept(from int) bool {
	read := v.at(partitionIs("observer", journeys.Command, fleetCutLines, "end"))
	if from < 0 || read < from {
		return false
	}
	for _, e := range v.events[from:read] {
		if e.Source == "fixture" && e.Kind == journeys.Process {
			return false
		}
	}
	return true
}

func (v fleetCutView) singleEffect(given func(string) int) bool {
	want := map[string]string{"controller": ""}
	for _, host := range fleetWorkHosts() {
		if given(host) < 0 {
			return false
		}
		want[host] = host + " " + string(v.events[given(host)].Data) + "\n"
	}
	got := map[string]string{}
	reads := v.all(partitionIs("observer", journeys.Command, fleetCutLines, "end"))
	for _, i := range reads {
		got[v.events[i].Host] = string(v.events[i].Data)
	}
	return len(reads) == len(want) && maps.Equal(got, want)
}

// once counts every process, prompt and command start of the steps, by host and process.
func (c fleetCut) once(v fleetCutView) bool {
	got, want := map[string]int{}, map[string]int{}
	processes := map[string]string{}
	for _, e := range v.events {
		if e.Source == "peer" && e.Phase == "start" && e.Role == fleetWorkAgent {
			got[strings.Join([]string{e.Host, string(e.Kind), e.Name, e.Attempt}, " ")]++
			processes[e.Host] = e.Attempt
		}
	}
	for _, host := range fleetWorkHosts() {
		at := processes[host]
		if at == "" {
			return false
		}
		want[strings.Join([]string{host, string(journeys.Process), "model", at}, " ")] = 1
		want[strings.Join([]string{host, string(journeys.Prompt), "turn", at}, " ")] = 1
		want[strings.Join([]string{host, string(journeys.Command), "sh", at}, " ")] = 1
	}
	if c.hold {
		away := cutLink().worker
		want[strings.Join([]string{away, string(journeys.Prompt), "turn", processes[away]}, " ")] = 2
	}
	return maps.Equal(got, want)
}

// work counts the Directors' processes and prompts and the judgments of the steps' returns. A return made under a hold
// is no round, so the hold case takes no extra judgment. Titles, purposes and closure judgments are not counted.
func (v fleetCutView) work() bool {
	judged := v.all(func(e journeys.Event) bool {
		return partitionIs("peer", journeys.Process, "model", "start")(e) && e.Role == "step-judge"
	})
	processes, prompts := 0, map[string]int{}
	for _, e := range v.events {
		if e.Source != "peer" || e.Phase != "start" || e.Role != "director" {
			continue
		}
		if e.Kind == journeys.Process {
			processes++
		}
		if e.Kind == journeys.Prompt {
			prompts[e.Attempt]++
		}
	}
	for _, n := range prompts {
		if n != 2 {
			return false
		}
	}
	steps := len(fleetWorkHosts())
	return processes == steps && len(prompts) == steps && len(judged) == steps
}

package suite

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

// fanoutCase is R9's independent task fan-out after a shared interface, delivered through the successful delivery's
// own entry, authorization, Director judgment, publication and release checks (newDelivery). Its planner returns one
// Change of three tasks: fanoutInterface, a design task that lands fanoutPath with an empty audience table and makes
// greeting() return hello (R1), and fanoutFormal and fanoutBrief, which depend on fanoutInterface alone and each add one
// audience to the table with its own test. Both dependents insert at the same line of fanoutPath, so integrating the
// second conflicts. Setup records a different resolution of that exact conflict in the project's rerere cache, with
// rerere enabled, before the delivery begins, and the task integrator must still meet the original conflict. The owner
// releases the dependents' writers only once both hold, and after publication a fresh clone of the released revision
// must pass every audience's test.
func fanoutCase() journeys.Scenario {
	d := newDelivery()
	fanoutWitnesses(d.files)
	d.prompt, d.propose = director.AudiencePrompt, director.ProposeAudiences
	work := &fanoutWork{d: d}
	d.participant = work.play
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := d.rt.verifyDelivery(ctx, rec); err != nil {
			return err
		}
		return fanoutCombine(ctx, rec, d.rt)
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "repair-fanout", false, []string{"repair"}
	sc.Required = slices.Concat(sc.Required, fanoutRequired(), []string{"delivery-work", "verification-work"})
	setup, actor, delivered := sc.Setup, sc.Actor, sc.Verdict
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return fanoutRecord(ctx, rec, d.rt.Repo)
	}
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) error { return fanoutOwner(ctx, rec, actor) }
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(
			slices.Concat(delivered(events), fanoutChecks(events)),
			journeys.Check{Name: "delivery-work", Pass: fanoutBudget(events)},
			// Check all three task trees, their integrations and the release.
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, 7)},
		)
	}
	return sc
}

// The tasks of the fan-out plan, the file both dependents change and the Go tests a released revision holding all three
// passes in a fresh clone.
const (
	fanoutInterface = "T1"
	fanoutFormal    = "T2"
	fanoutBrief     = "T3"
	fanoutPath      = "audience.go"
	// fanoutStages is git's unmerged index entries for fanoutPath: its merge base, which fanoutInterface added, and
	// each dependent's side.
	fanoutStages = 3
)

func fanoutDependents() []string { return []string{fanoutFormal, fanoutBrief} }

func fanoutTests() []string { return []string{"TestGreeting", "TestFormal", "TestBrief"} }

// The events the case's setup, scripted participants and observer emit, which fanoutChecks reads. Every Data is a
// fanoutFact as JSON. Writers and the task integrator emit from their own turn, with its Role and Attempt.
//
//   - fanoutRecorded end: Command from "observer" in Setup, before any participant runs, once a resolution of the
//     dependents' conflict that keeps only fanoutFormal's line is recorded in the project's rerere cache with
//     rerere.enabled and rerere.autoupdate set. Path and Entries, the rr-cache entries afterwards.
//   - fanoutWritten end: Command from a writer once it has committed. Task and Commit.
//   - fanoutBase end: Proof from a dependent writer before it changes anything. Task and Interface, the
//     fanoutInterface commit when HEAD holds a merge whose second parent it is (its batch integration), else "".
//   - fanoutWriters hold: Barrier from a dependent writer after its base and before it writes. Task. fanoutWriters
//     met: Barrier from "owner" once both dependents hold, or unmet when its context ends first. Holders wait for met.
//   - fanoutConflict end: Command from the task integrator before it changes anything. Task, the task its round
//     merges; Path; Stages, git ls-files -u entries for Path; Markers, whether Path holds conflict markers; Prior,
//     whether Path equals the recorded resolution; Sides, the dependents whose lines Path holds.
//   - fanoutResolved end: Command from the task integrator once it has committed the merge. Task, Commit and Sides,
//     the dependents whose lines the commit's Path holds.
//   - fanoutCombined end: Proof from "observer" after the delivery's publication check. Commit, the released
//     revision, and Passed, the Go tests that pass in a fresh clone of it.
const (
	fanoutRecorded = "fanout-recorded"
	fanoutWritten  = "fanout-written"
	fanoutBase     = "fanout-base"
	fanoutWriters  = "fanout-writers"
	fanoutConflict = "fanout-conflict"
	fanoutResolved = "fanout-resolved"
	fanoutCombined = "fanout-combined"
)

// fanoutFact is the Data of every fan-out event. Each event sets only the fields its description above names.
type fanoutFact struct {
	Task      string   `json:"task,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Interface string   `json:"interface,omitempty"`
	Path      string   `json:"path,omitempty"`
	Entries   int      `json:"entries,omitempty"`
	Stages    int      `json:"stages,omitempty"`
	Markers   bool     `json:"markers,omitempty"`
	Prior     bool     `json:"prior,omitempty"`
	Sides     []string `json:"sides,omitempty"`
	Passed    []string `json:"passed,omitempty"`
}

// The checks fanoutChecks reports, in fanoutRequired's order.
//
//   - fanoutPrerequisiteCheck: one fanoutWritten of fanoutInterface by an implementer with a commit, and for each
//     dependent one fanoutBase by an implementer naming that commit, inside an implementer turn that began after it.
//   - fanoutOverlapCheck: exactly two holds, by implementers in distinct attempts, one for each dependent, each inside
//     its writer's turn and after that writer's base in the same attempt; one met from "owner" after both; each
//     writer's turn ending ok after met, and its fanoutWritten in the same attempt between met and that end.
//   - fanoutConflictCheck: one fanoutRecorded from "observer", ok, for fanoutPath with an entry, before any peer
//     event; one fanoutConflict by an integrator, ok, after both dependents' fanoutWritten, for a dependent, at
//     fanoutPath with fanoutStages stages, markers, both dependents' sides and not the recorded resolution.
//   - fanoutResolutionCheck: one fanoutResolved by an integrator, ok, after the conflict, in its attempt and for its
//     task, with a commit holding both dependents' sides.
//   - fanoutCombinedCheck: one fanoutCombined from "observer", ok, after the delivery's publication event, with a
//     commit matching the one independent approval before publication and every one of fanoutTests passed.
const (
	fanoutPrerequisiteCheck = "fanout-prerequisite"
	fanoutOverlapCheck      = "fanout-overlap"
	fanoutConflictCheck     = "fanout-conflict"
	fanoutResolutionCheck   = "fanout-resolution"
	fanoutCombinedCheck     = "fanout-combined"
)

// fanoutRequired names the checks fanoutChecks reports, each exactly once.
func fanoutRequired() []string {
	return []string{
		fanoutPrerequisiteCheck, fanoutOverlapCheck, fanoutConflictCheck, fanoutResolutionCheck, fanoutCombinedCheck,
	}
}

// fanoutChecks judges the fan-out events among a delivery's events, each check as fanoutRequired's comment states it.
func fanoutChecks(events []journeys.Event) []journeys.Check {
	v := fanoutVerdict{events: events}
	return []journeys.Check{
		{Name: fanoutPrerequisiteCheck, Pass: v.prerequisite()},
		{Name: fanoutOverlapCheck, Pass: v.overlap()},
		{Name: fanoutConflictCheck, Pass: v.conflict()},
		{Name: fanoutResolutionCheck, Pass: v.resolution()},
		{Name: fanoutCombinedCheck, Pass: v.combined()},
	}
}

type fanoutVerdict struct{ events []journeys.Event }

// named returns the indexes of the events of kind called name.
func (v fanoutVerdict) named(kind journeys.Kind, name string) []int {
	var found []int
	for i, e := range v.events {
		if e.Kind == kind && e.Name == name {
			found = append(found, i)
		}
	}
	return found
}

// fact decodes the fact of event i. An event whose data does not decode has no fact.
func (v fanoutVerdict) fact(i int) (fanoutFact, bool) {
	var f fanoutFact
	return f, json.Unmarshal(v.events[i].Data, &f) == nil
}

// task returns the indexes of the events of kind called name whose fact names task.
func (v fanoutVerdict) task(kind journeys.Kind, name, task string) []int {
	return slices.DeleteFunc(v.named(kind, name), func(i int) bool {
		f, ok := v.fact(i)
		return !ok || f.Task != task
	})
}

// ended reports whether event i is an end that source, as role, reported ok.
func (v fanoutVerdict) ended(i int, source, role string) bool {
	e := v.events[i]
	return e.Source == source && e.Role == role && e.Phase == "end" && e.Outcome == "ok"
}

// turn returns the start and the end of the implementer turn event i lies inside: the latest turn event of its attempt
// before it, which must be a start, and the end of its attempt after it. start is -1 when event i is inside no such
// turn, and end is -1 for a turn that never ended.
func (v fanoutVerdict) turn(i int) (start, end int) {
	attempt := v.events[i].Attempt
	start, end = -1, -1
	isTurn := func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Attempt == attempt
	}
	for j := i - 1; j >= 0 && attempt != ""; j-- {
		if e := v.events[j]; isTurn(e) {
			if e.Phase == "start" && e.Role == "implementer" {
				start = j
			}
			break
		}
	}
	for j := i + 1; j < len(v.events) && start >= 0; j++ {
		if e := v.events[j]; isTurn(e) && e.Phase == "end" {
			return start, j
		}
	}
	return start, end
}

// interfaceWritten returns the one fanoutWritten of fanoutInterface and its commit, or -1 when there is not exactly
// one, an implementer did not report it ok or it names no commit.
func (v fanoutVerdict) interfaceWritten() (int, string) {
	written := v.task(journeys.Command, fanoutWritten, fanoutInterface)
	if len(written) != 1 || !v.ended(written[0], "peer", "implementer") {
		return -1, ""
	}
	f, _ := v.fact(written[0])
	if f.Commit == "" {
		return -1, ""
	}
	return written[0], f.Commit
}

func (v fanoutVerdict) prerequisite() bool {
	written, commit := v.interfaceWritten()
	if written < 0 {
		return false
	}
	for _, task := range fanoutDependents() {
		bases := v.task(journeys.Proof, fanoutBase, task)
		if len(bases) != 1 || !v.ended(bases[0], "peer", "implementer") {
			return false
		}
		f, _ := v.fact(bases[0])
		if start, _ := v.turn(bases[0]); f.Interface != commit || start <= written {
			return false
		}
	}
	return true
}

func (v fanoutVerdict) overlap() bool {
	var holds, others []int
	for _, i := range v.named(journeys.Barrier, fanoutWriters) {
		if v.events[i].Phase == "hold" {
			holds = append(holds, i)
		} else {
			others = append(others, i)
		}
	}
	if len(holds) != len(fanoutDependents()) || len(others) != 1 {
		return false
	}
	met := others[0]
	if e := v.events[met]; e.Source != "owner" || e.Phase != "met" {
		return false
	}
	attempts, tasks := map[string]bool{}, make([]string, 0, len(holds))
	for _, h := range holds {
		e := v.events[h]
		f, ok := v.fact(h)
		start, end := v.turn(h)
		if !ok || e.Source != "peer" || e.Role != "implementer" || attempts[e.Attempt] || h > met || start < 0 ||
			end < met || v.events[end].Outcome != "ok" {
			return false
		}
		attempts[e.Attempt], tasks = true, append(tasks, f.Task)
		based := slices.ContainsFunc(v.task(journeys.Proof, fanoutBase, f.Task), func(b int) bool {
			return v.events[b].Attempt == e.Attempt && start < b && b < h
		})
		committed := slices.ContainsFunc(v.task(journeys.Command, fanoutWritten, f.Task), func(w int) bool {
			written, _ := v.fact(w)
			return v.events[w].Attempt == e.Attempt && met < w && w < end && v.ended(w, "peer", "implementer") &&
				written.Commit != ""
		})
		if !based || !committed {
			return false
		}
	}
	slices.Sort(tasks)
	return slices.Equal(tasks, fanoutDependents())
}

// fanoutBoth reports whether sides names both dependents and nothing else.
func fanoutBoth(sides []string) bool {
	sorted := slices.Sorted(slices.Values(sides))
	return slices.Equal(sorted, fanoutDependents())
}

func (v fanoutVerdict) conflict() bool {
	recorded := v.named(journeys.Command, fanoutRecorded)
	if len(recorded) != 1 || !v.ended(recorded[0], "observer", "") {
		return false
	}
	r := recorded[0]
	prior, ok := v.fact(r)
	if !ok || prior.Path != fanoutPath || prior.Entries < 1 ||
		slices.ContainsFunc(v.events[:r], func(e journeys.Event) bool { return e.Source == "peer" }) {
		return false
	}
	conflicts := v.named(journeys.Command, fanoutConflict)
	if len(conflicts) != 1 || !v.ended(conflicts[0], "peer", "integrator") {
		return false
	}
	c := conflicts[0]
	f, ok := v.fact(c)
	if !ok || !slices.Contains(fanoutDependents(), f.Task) || f.Path != fanoutPath || f.Stages != fanoutStages ||
		!f.Markers || f.Prior || !fanoutBoth(f.Sides) {
		return false
	}
	for _, task := range fanoutDependents() {
		written := v.task(journeys.Command, fanoutWritten, task)
		if len(written) == 0 || slices.ContainsFunc(written, func(w int) bool { return w > c }) {
			return false
		}
	}
	return true
}

func (v fanoutVerdict) resolution() bool {
	conflicts, resolved := v.named(journeys.Command, fanoutConflict), v.named(journeys.Command, fanoutResolved)
	if len(conflicts) != 1 || len(resolved) != 1 || !v.ended(resolved[0], "peer", "integrator") {
		return false
	}
	c, r := conflicts[0], resolved[0]
	seen, seenOK := v.fact(c)
	f, ok := v.fact(r)
	attempt := v.events[r].Attempt
	return seenOK && ok && r > c && attempt != "" && attempt == v.events[c].Attempt && f.Task == seen.Task &&
		f.Commit != "" && fanoutBoth(f.Sides)
}

func (v fanoutVerdict) combined() bool {
	combined := v.named(journeys.Proof, fanoutCombined)
	if len(combined) != 1 || !v.ended(combined[0], "observer", "") {
		return false
	}
	c := combined[0]
	f, ok := v.fact(c)
	publication := v.named(journeys.Proof, "publication")
	review := v.named(journeys.Proof, ordinaryReviewEvent)
	if len(publication) != 1 || len(review) != 1 || review[0] >= publication[0] || publication[0] >= c {
		return false
	}
	published := v.events[publication[0]]
	approved, err := approvedCandidate(v.events)
	return ok && published.Source == "observer" && published.Outcome == "ok" && err == nil && approved == f.Commit &&
		len(f.Passed) == len(fanoutTests()) &&
		!slices.ContainsFunc(fanoutTests(), func(test string) bool { return !slices.Contains(f.Passed, test) })
}

// The interface and its two dependents each need a writer. Only the
// interface needs design judgment, and only the conflicting merge needs
// an integrator. Release review checks the five files and the destination.
func fanoutBudget(events []journeys.Event) bool {
	budget := ordinaryCommands(events)
	budget["start/implementer"], budget["prompt/implementer"] = 3, 3
	budget["implementer/git"], budget["implementer/tee"], budget["implementer/cat"] = 21, 7, 1
	budget["start/integrator"], budget["prompt/integrator"] = 1, 1
	budget["integrator/git"], budget["integrator/tee"], budget["integrator/cat"] = 5, 1, 1
	budget["start/verifier"]++
	budget["prompt/design"] = 1
	budget["design/git"], budget["verifier/git"] = 2, 7
	return ordinaryAssessmentWork(events) && repairWork(events, budget)
}

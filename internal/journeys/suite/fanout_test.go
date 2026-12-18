package suite

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// fanoutCase is R9's independent task fan-out after a shared interface, delivered through the successful delivery's
// own entry, authorization, Director judgment, publication and release checks (newDelivery). Its planner returns one
// Change of three tasks: fanoutInterface, a design task that lands fanoutPath with an empty audience table and makes
// greeting() return hello (R1), and fanoutFormal and fanoutBrief, which depend on fanoutInterface alone and each add one
// audience to the table with its own test. Both dependents insert at the same line of fanoutPath, so integrating the
// second conflicts. Setup records a different resolution of that exact conflict in the project's rerere cache, with
// rerere enabled, before the delivery begins, and the task integrator must still meet the original conflict.
func fanoutCase() journeys.Scenario {
	d := newDelivery()
	d.participant = d.standard
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "repair-fanout", false, []string{"repair"}
	sc.Required = slices.Concat(sc.Required, fanoutRequired())
	delivered := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return slices.Concat(delivered(events), fanoutChecks(events))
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
//     commit and every one of fanoutTests passed.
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

// fanoutChecks judges the fan-out events among a delivery's events. Until the case's participants exist it reports
// every check failed, so nothing it has not judged can pass.
func fanoutChecks([]journeys.Event) []journeys.Check {
	required := fanoutRequired()
	checks := make([]journeys.Check, 0, len(required))
	for _, name := range required {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
}

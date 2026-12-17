package kinds

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// kindTakeMain is the kind of the node run that carries out a request that an epic take origin's default branch.
const kindTakeMain = store.TakeMainKind

// takeMainWork is the part of the work of a take main run that its resolver step runs under. The step's id is
// store.NodeWorkID of the run's id, its attempt and this part, so a restart finds the step under that id.
const takeMainWork = "resolve"

// The modes of an ActResolve action, its first item. ResolveStart starts the resolver step of a merge that conflicts,
// and ResolveRecord records what the step returned once it has ended.
const (
	ResolveStart  = "start"
	ResolveRecord = "record"
)

// TakeMain is the kind of a take main run: the run a planner's take_main action or a call of change_take_main asks for,
// which is no node of a workflow. Its run merges origin's default branch into the epic's stored base, has a writing
// step resolve the merge when git's own merge conflicts, checks the merge as an integrate run checks its candidate, and
// then moves the epic to it or ends failed with nothing moved.
type TakeMain struct{}

// TakeMainResult is the Result a take main run records. Base is the stored base it merged origin's commit into, Branch
// origin's default branch and Origin its commit as the run fetched it. Contained is set when Base already holds Origin,
// so there is nothing to merge. Conflicts are the paths git's merge of the two conflicts at, none for a clean merge.
// Migrations is the directory of goose migrations the project declares at origin's commit, "" when it declares none,
// and Collisions the lines that name each new migration of the epic whose version origin's commit uses for another
// file, with the renumber that settles them. Merge is the merge commit, which the engine made for a merge git finished
// with no collision and the resolver step for any other, and Account the resolver's account of its merge. Error is why
// the run could not go on: origin was not read within its limit, the epic has no origin or no branch, or the resolver
// could not finish the merge.
type TakeMainResult struct {
	Base       string   `json:"base"`
	Branch     string   `json:"branch,omitempty"`
	Origin     string   `json:"origin,omitempty"`
	Contained  bool     `json:"contained,omitempty"`
	Conflicts  []string `json:"conflicts,omitempty"`
	Migrations string   `json:"migrations,omitempty"`
	Collisions []string `json:"collisions,omitempty"`
	Merge      string   `json:"merge,omitempty"`
	Account    string   `json:"account,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// ParseTakeMainResult decodes result, the Result of a take main run. A result that is not one is an error.
func ParseTakeMainResult(result string) (TakeMainResult, error) {
	var decoded TakeMainResult
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		return TakeMainResult{}, fmt.Errorf("take main result is not a JSON take main result: %w", err)
	}
	return decoded, nil
}

// TakeMainStepID returns the id of the step the resolver of the take main run run runs under.
func TakeMainStepID(run store.NodeRun) string {
	return store.NodeWorkID(run.ID, run.Attempt, takeMainWork)
}

// TakingMain reports whether a take main run among runs is running. While one runs, nothing else of its epic prepares
// a revision or moves the epic's branch (see interpret.Decide).
func TakingMain(runs []store.NodeRun) bool {
	for _, run := range runs {
		if run.Kind == kindTakeMain && run.State == store.NodeRunning {
			return true
		}
	}
	return false
}

// Decide decides a take main run. A run with no result ends failed when its epic's phase takes no merge
// (store.TakeMainRefusal), as an epic that went into release while its request waited does, and is prepared otherwise:
// the prepare fetches origin's default branch and merges it into the stored base. A result with an error ends the run
// failed with it, and one whose stored base already holds origin's commit ends it passed with nothing merged. A merge
// that conflicts, or whose migrations collide, is the resolver step's (resolve). Once the run has a revision, the merge
// commit, it is checked as an integrate run's candidate is: every Done gate runs there, each triaged when it fails,
// then each Requirement that is green at the stored base is captured there, and the run ends failed on a gate that
// failed or a Requirement that regressed or was not captured, and advances otherwise (settle). No verification step
// chooses among the gates: the merge brings in changes no task of the epic describes, so every gate runs. A paused epic
// starts no work.
func (TakeMain) Decide(node Node, rows Rows) Action {
	run := node.Run
	if run.Result == "" {
		if refusal := store.TakeMainRefusal(rows.Epic.ID, rows.Epic.Phase); refusal != "" {
			return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: refusal}
		}
		if rows.Epic.Paused {
			return Action{Kind: ActNone}
		}
		return Action{Kind: ActPrepare}
	}
	result, err := ParseTakeMainResult(run.Result)
	switch {
	case err != nil:
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: err.Error()}
	case result.Error != "":
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: takeMainFailure(result)}
	case result.Contained:
		return Action{Kind: ActEnd, Outcome: outcomePassed, Output: fmt.Sprintf(
			"origin's %s at %s is already in the stored base %s, so there was nothing to merge and nothing moved",
			result.Branch, result.Origin, result.Base,
		)}
	case run.Revision == "":
		return resolve(run, rows)
	}
	gate, act, settled := doneGates(run, rows, Verification{}, kindTakeMain)
	if !settled {
		return pausable(act, rows)
	}
	if gate.name != "" {
		return settle(run, []string{gate.cause(rows.Triages)}, nil, nil)
	}
	captured, act, settled := captures(run, rows, takeMainRequirements(rows, result.Base))
	if !settled {
		return pausable(act, rows)
	}
	lines := append([]string{takeMainLine(result)}, requirementLines(run, rows, captured)...)
	return settle(run, captureCauses(run, rows, captured), lines, nil)
}

// pausable returns act, the action a check of a take main run asks for, or none in its place while the epic is paused:
// a paused epic starts no work, and the checks already running go on to their ends.
func pausable(act Action, rows Rows) Action {
	if rows.Epic.Paused {
		return Action{Kind: ActNone}
	}
	return act
}

// resolve decides the resolver step of a take main run whose merge git did not finish, or whose migrations collide with
// origin's, and which has no commit yet. A step that is stored is recorded once it has ended, and waited for while it
// runs. With no step, the step starts, unless the epic is paused.
func resolve(run store.NodeRun, rows Rows) Action {
	id := TakeMainStepID(run)
	row, started := firstMatch(rows.Steps, func(step store.StepRow) bool { return step.ID == id })
	switch {
	case started && row.End == "":
		return Action{Kind: ActNone}
	case started:
		return Action{Kind: ActResolve, IDs: []string{id}, Items: []string{ResolveRecord}}
	case rows.Epic.Paused:
		return Action{Kind: ActNone}
	}
	return Action{Kind: ActResolve, IDs: []string{id}, Items: []string{ResolveStart}}
}

// takeMainRequirements returns the Requirements a take main run captures at its merge, in contract order: each that
// names an evidence item, is not marked read after release, and is green at base, the stored base the run merged
// origin's commit into. The merge brings in changes no task describes, so any of them may have changed. A Requirement
// that was not green at the stored base is not green at the merge either, and the batch of the task that builds it
// captures it.
func takeMainRequirements(rows Rows, base string) []store.ChangeRequirement {
	green := GreenAt(rows, base)
	var requirements []store.ChangeRequirement
	for _, requirement := range preReleaseItems(rows.Epic.Requirements) {
		if green[requirement.ID] {
			requirements = append(requirements, requirement)
		}
	}
	return requirements
}

// takeMainLine is the first line of the output of a take main run that advances: what it merged into what, the paths
// its resolver resolved, when the merge conflicted, and that its resolver renumbered the epic's migrations, when they
// collided with origin's.
func takeMainLine(result TakeMainResult) string {
	line := fmt.Sprintf("merged origin's %s at %s into the stored base %s as %s", result.Branch, result.Origin,
		result.Base, result.Merge)
	if len(result.Conflicts) > 0 {
		line += "; its resolver resolved the conflicts at " + strings.Join(result.Conflicts, ", ")
	}
	if len(result.Collisions) > 0 {
		line += "; its resolver renumbered the epic's new migrations after origin's"
	}
	return line
}

// takeMainFailure is the output of a take main run that could not go on: the result's error, then the paths the merge
// conflicts at, when it conflicts.
func takeMainFailure(result TakeMainResult) string {
	if len(result.Conflicts) == 0 {
		return result.Error
	}
	return result.Error + "; the merge conflicts at " + strings.Join(result.Conflicts, ", ")
}

package build

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// seen is one entry of a key set a build stores: the key a no-progress backstop compares, and the name of what gave
// it, a step, an evidence run or a decision, which the text of a repeat names.
type seen struct {
	Assessment *enginehost.TaskAssessmentError `json:"assessment,omitempty"`
	Name       string                          `json:"name"`
	Key        string                          `json:"key"`
	Remeasure  bool                            `json:"remeasure,omitempty"` // The try still owes a requested sample.
}

// seenOf returns the entries of set, a key set as a build stores it: a JSON list, oldest first, or "" for none. A set
// that does not decode holds none.
func seenOf(set string) []seen {
	if set == "" {
		return nil
	}
	var entries []seen
	if err := json.Unmarshal([]byte(set), &entries); err != nil {
		return nil
	}
	return entries
}

// repeatOf returns the name of the entry of set whose key is key, and whether one is.
func repeatOf(set, key string) (string, bool) {
	for _, entry := range seenOf(set) {
		if entry.Key == key {
			return entry.Name, true
		}
	}
	return "", false
}

// withSeen returns set with an entry of name and key added last.
func withSeen(set, name, key string) string {
	return remember(set, seen{Name: name, Key: key})
}

func remember(set string, entry seen) string {
	entries := seenOf(set)
	if entry.Assessment != nil {
		// Only the current assessment is pending. Keep unrelated backstops.
		entries = slices.DeleteFunc(entries, func(previous seen) bool { return previous.Assessment != nil })
	}
	raw, err := json.Marshal(append(entries, entry))
	if err != nil {
		return set
	}
	return string(raw)
}

// noVerdictKey returns the key of a no verdict the current unit of view's build gave: the sha256, in hex, of the unit,
// its gate and finding positions, the attempt and the task's spec version it ran under, what it judged (input) and how
// it ended (end). Each is a fact the engine stored: input names what the unit read and end is the end kind of its
// step, never the wording of a model, which differs on every try and would make every no verdict look new.
func noVerdictKey(view View, unit string, input any, end string) string {
	build := view.Task.Build
	return keyOf(struct {
		Unit       string `json:"unit"`
		Attempt    int64  `json:"attempt"`
		Version    int64  `json:"version"`
		GatePos    int64  `json:"gatePos"`
		FindingPos int64  `json:"findingPos"`
		Input      any    `json:"input"`
		End        string `json:"end"`
	}{
		Unit: unit, Attempt: build.Attempt, Version: view.Task.Version, GatePos: build.GatePos,
		FindingPos: build.FindingPos, Input: input, End: end,
	})
}

// noVerdictRerun returns the action for a no verdict that name, the current unit's step or evidence run, gave with key
// (noVerdictKey), and whether the unit runs again. No no verdict is counted: it is compared with each no verdict the
// build's current unit gave since the build moved onto it or onto new input for it (TaskBuild.NoVerdicts). One whose key
// is none of theirs ended otherwise or judged something new, so the unit reruns under its next rerun with its key added.
// One whose key is one of theirs repeats that no verdict on the same input, which is no progress, so it reports false
// with the name of the earlier one, and the unit hands on as its no verdict does, saying so.
func noVerdictRerun(view View, name, key string) (Action, string, bool) {
	if earlier, repeated := repeatOf(view.Task.Build.NoVerdicts, key); repeated {
		return Action{}, earlier, false
	}
	next := view.Task.Build
	next.Rerun++
	next.NoVerdicts = withSeen(next.NoVerdicts, name, key)
	return Action{Kind: ActMove, Next: next}, "", true
}

// stepNoVerdictKey returns the key of the no verdict step gave as the current unit of view's build, unit, on input: its
// end kind is the step's end.
func stepNoVerdictKey(view View, unit string, input any, step *store.StepRow) string {
	return noVerdictKey(view, unit, input, step.End)
}

// revisionOf is what a review, a verifier and a design judge judged: the build's revision.
type revisionOf struct {
	Revision string `json:"revision"`
}

// reviewNoVerdictKey returns the key of the no verdict step gave as the review of gate: what it judged is the gate and
// the build's revision.
func reviewNoVerdictKey(view View, gate string, step *store.StepRow) string {
	return stepNoVerdictKey(view, StageReview, struct {
		Gate     string `json:"gate"`
		Revision string `json:"revision"`
	}{Gate: gate, Revision: view.Task.Build.Revision}, step)
}

// verifyNoVerdictKey returns the key of the no verdict step gave as the verifier of the build's finding: what it judged
// is the finding, which the build's gate and finding positions name, at the build's revision.
func verifyNoVerdictKey(view View, step *store.StepRow) string {
	return stepNoVerdictKey(view, StageVerify, revisionOf{Revision: view.Task.Build.Revision}, step)
}

// designNoVerdictKey returns the key of the no verdict step gave as the design judge: what it judged is the build's
// revision.
func designNoVerdictKey(view View, step *store.StepRow) string {
	return stepNoVerdictKey(view, StageDesign, revisionOf{Revision: view.Task.Build.Revision}, step)
}

// runNoVerdictKey returns the key of the no verdict run, an evidence run of view's red or green unit, gave. What its
// judge judged is the capture as the engine stored it: the revision, the exit, whether it timed out and each artifact's
// path and state. The capture's log and the artifacts' contents are left out, since two captures of one result differ
// in their times and their order. How it ended is the end of the judge step the run names (View.RunJudge), or none when
// no judge started.
func runNoVerdictKey(view View, run *store.EvidenceRun) string {
	artifacts := make([]string, 0, len(run.Artifacts))
	for _, artifact := range run.Artifacts {
		artifacts = append(artifacts, artifact.Path+" "+artifact.State)
	}
	end := ""
	if view.RunJudge != nil {
		end = view.RunJudge.End
	}
	return noVerdictKey(view, run.Phase, struct {
		Revision  string   `json:"revision"`
		Exit      int      `json:"exit"`
		TimedOut  bool     `json:"timedOut"`
		Artifacts []string `json:"artifacts"`
	}{Revision: run.Revision, Exit: run.Exit, TimedOut: run.TimedOut, Artifacts: artifacts}, end)
}

// runRepeated returns the outcome a red or green unit records for run's no verdict when it repeats the no verdict of
// earlier, an evidence run of the unit: the judge ended as earlier's did on a capture like its, then the judge's reason.
func runRepeated(earlier string, run *store.EvidenceRun) string {
	return fmt.Sprintf(
		"the judge gave no verdict, ending as the judge of run %s did on a capture like its: %s",
		earlier,
		run.JudgeReason,
	)
}

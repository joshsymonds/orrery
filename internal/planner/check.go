package planner

import (
	"fmt"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The reasons a refusal gives after its field. Each says what the field must be.
const (
	reasonFileForm    = "not a normalized repository-relative file path"
	reasonGitDir      = "inside a .git directory"
	reasonRequirement = "not a Requirement of the epic"
	reasonNotTaskFile = "not one of the task's files"
	reasonEmpty       = "empty"
	reasonNoFiles     = "no files"
)

// The reasons a refusal of a task's depends_on gives after the entry or the field.
const (
	reasonNoEpicTask     = "names no task of the epic"
	reasonNoName         = "names neither a T<n> nor the exact title of a task of the return"
	reasonSharedTitle    = "names a title two tasks of the return share"
	reasonFailedTask     = "names a failed task"
	reasonGapTask        = "names a gap task"
	reasonSplitTask      = "names a split task; name its descendants"
	reasonCycle          = "is part of a cycle of depends_on"
	reasonNotStringArray = "not a JSON array of strings"
)

// Check returns one refusal per bad task field of ret, in plan order, then one per broken rule of each question, in
// question order, then one per broken rule of each action, in action order, then one per wait the return's outcome or
// count breaks (checkWaits), then one for an unresolvable list that is not a JSON array of objects, or else one per
// broken rule of each unresolvable entry, in entry order, or nil when the return passes. Each task refusal names the
// task by index and title, then the field, then the reason. Each question refusal names the question by index and
// label, then the field and reason that store.QuestionRefusals gives. Each action refusal names the action by index and
// kind, then the field and the reason. Each unresolvable refusal names the entry by index, then the field and the reason.
// requirements are the epic's Requirement ids, and tasks are the epic's tasks:
// the depends_on entries of the return name tasks of the epic or of the return (taskGraph). gate and judge resolve a
// task's gate name and judge name, and a name they refuse gives the refusal its error text. Check does not test whether
// an action's target is valid; the engine does that.
func Check(ret Return, requirements []string, tasks []store.EpicTask, gate, judge func(name string) error) []string {
	known := stringSet(requirements)
	graph := newTaskGraph(ret, tasks)
	refusals := make([]string, 0, len(ret.Tasks)+len(ret.Questions)+len(ret.Actions)+len(ret.Unresolvable))
	for i, task := range ret.Tasks {
		refusals = append(refusals, checkTask(i, task, known, graph, gate, judge)...)
	}
	for i, question := range ret.Questions {
		refusals = append(refusals, checkQuestion(i, question)...)
	}
	for i, action := range ret.Actions {
		refusals = append(refusals, checkAction(i, action)...)
		refusals = append(refusals, checkAmendAction(i, action, known, judge)...)
		refusals = append(refusals, checkApproachAction(i, action, judge)...)
		refusals = append(refusals, checkApproachFiles(i, action)...)
		refusals = append(refusals, checkSplitAction(i, action, known, gate, judge)...)
	}
	refusals = append(refusals, checkWaits(ret)...)
	refusals = append(refusals, checkUnresolvable(ret)...)
	if len(refusals) == 0 {
		return nil
	}
	return refusals
}

// checkAmendKeeps returns one refusal for each amend_evidence action of ret whose item changes the conclusion of the
// Requirement it names, and one for each whose item changes its kind. Only the owner or the epic's steering
// conversation may change a conclusion or kind: the planner amends how a Requirement is shown, never what it claims or
// what its kind checks. requirements are the epic's Requirements. An action that names no Requirement of the epic is
// refused by Check, so it gets no line here.
func checkAmendKeeps(ret Return, requirements []store.EpicRequirement) []string {
	var refusals []string
	for i, action := range ret.Actions {
		if action.Kind != store.ActionAmendEvidence {
			continue
		}
		j := slices.IndexFunc(requirements, func(requirement store.EpicRequirement) bool {
			return requirement.ID == action.Requirement
		})
		if j < 0 {
			continue
		}
		prefix := fmt.Sprintf(`actions[%d] "%s" %s`, i, action.Kind, argItem)
		if requirements[j].Item.Conclusion != action.Item.Conclusion {
			refusals = append(refusals, fmt.Sprintf(
				"%s.conclusion: differs from the conclusion of %s; only the owner amends a conclusion", prefix,
				action.Requirement))
		}
		if requirements[j].Item.Kind != action.Item.Kind {
			refusals = append(
				refusals,
				fmt.Sprintf("%s.kind: differs from the kind of %s; only the owner amends a kind",
					prefix, action.Requirement),
			)
		}
	}
	return refusals
}

// phaseCorrecting is the phase store.EndReview sets while a review's ledger is corrected, the only phase in which a
// closure-kind task may be planned.
const phaseCorrecting = "correcting"

// checkClosureTasks returns the refusals of the tasks of ret whose evidence is of kind closure, for an epic in phase. A
// closure task is planned only in a correction round, so each such task gets one line outside phaseCorrecting. It names
// only test files, so each file it names that is not a test file gets one line, named by its index in files.
func checkClosureTasks(ret Return, phase string) []string {
	var refusals []string
	for i, task := range ret.Tasks {
		if task.Evidence.Kind != evidence.KindClosure {
			continue
		}
		if phase != phaseCorrecting {
			refusals = append(refusals, fmt.Sprintf(
				`tasks[%d] "%s" evidence.kind: closure is only for a task planned in a correction round; `+
					`this epic is in phase %s`,
				i, task.Title, phase))
		}
		for j, file := range task.Files {
			if !evidence.TestFile(file) {
				refusals = append(refusals, fmt.Sprintf(
					`tasks[%d] "%s" files[%d]: not a test file; a closure-kind task names only test files `+
						`(Go _test.go, web .test.ts or .test.tsx, Kotlin under android/app/src/test/)`,
					i, task.Title, j))
			}
		}
	}
	return refusals
}

// checkCloses returns the refusals of the findings the choices of ret's questions close, for an epic in phase whose
// next closure round checks the findings open. A choice closes findings only in a correction round, so outside
// phaseCorrecting each choice that closes any gets one line. In it, each id that is not an open finding gets one line,
// which lists the open findings, so a choice never names a finding that no closure round would close.
func checkCloses(ret Return, phase string, open []string) []string {
	var refusals []string
	for i, question := range ret.Questions {
		for j, choice := range question.Choices {
			closes := closesOf(choice.Closes)
			if len(closes) == 0 {
				continue
			}
			prefix := fmt.Sprintf(`questions[%d] "%s" choices[%d].closes`, i, question.Label, j)
			if phase != phaseCorrecting {
				refusals = append(refusals, fmt.Sprintf(
					"%s: a choice closes findings only in a correction round; this epic is in phase %s", prefix, phase))
				continue
			}
			listed := "no finding is open"
			if len(open) > 0 {
				listed = "open: " + strings.Join(open, ", ")
			}
			for k, finding := range closes {
				if finding != "" && !slices.Contains(open, finding) {
					refusals = append(refusals, fmt.Sprintf("%s[%d]: %s is not an open finding of the ledger (%s)",
						prefix, k, finding, listed))
				}
			}
		}
	}
	return refusals
}

// checkPark returns the refusal of a return that answers no park: one with no action and no question. park is the
// reason of the planner-class park the epic holds, or "" when it holds none, and then every return passes. waiting
// reports that a standing wait holds the epic, which keeps its park, so a return with no action and no question passes
// then too. The line names the actions field and the reason, so the planner sees which park its return must answer.
func checkPark(ret Return, park string, waiting bool) []string {
	if park == "" || waiting || len(ret.Actions) > 0 || len(ret.Questions) > 0 {
		return nil
	}
	return []string{
		"actions: the epic is parked (" + park + "); return an action for the park, a wait, or a catastrophe question",
	}
}

// The refusals of a return's call on a park at the bound of its chain (checkCall).
const (
	refusalNoCall = "actions: the park is at the bound of its chain and waits on your call; return park_recurs as " +
		"the only action, or park_new first and then the actions that answer the park"
	refusalRecursAlone = "actions: park_recurs sends the park to the owner, so it is the only action of the return"
	refusalNewAlone    = "actions: park_new answers nothing on its own; return the actions that answer the park after it"
	reasonSecondCall   = "a second call on the park; return one of park_recurs and park_new"
	reasonCallFirst    = "the call comes first, before the actions that answer the park"
	reasonNoBound      = "the epic holds no park at the bound of its chain; only such a park is called"
)

// checkCall returns the refusals of ret's call on the park the epic holds, by bound, whether that park is at the bound
// of its chain and waits on the planner's call. Off the bound, each park_recurs and park_new is refused. At the bound, a
// return with no action and a question passes, since the owner answers the question. Any other return makes exactly one
// call: park_recurs as its only action, or park_new as its first action with at least one action after it that answers
// the park. A return at the bound with neither an action nor a question is refused here for making no call, in place of
// checkPark's refusal.
func checkCall(ret Return, bound bool) []string {
	calls := callPositions(ret.Actions)
	if !bound {
		return callRefusals(ret.Actions, calls, reasonNoBound)
	}
	switch {
	case len(ret.Actions) == 0 && len(ret.Questions) > 0:
		return nil
	case len(calls) == 0:
		return []string{refusalNoCall}
	case len(calls) > 1:
		return callRefusals(ret.Actions, calls[1:], reasonSecondCall)
	}
	first := calls[0]
	switch {
	case ret.Actions[first].Kind == store.ActionParkRecurs && len(ret.Actions) > 1:
		return []string{refusalRecursAlone}
	case ret.Actions[first].Kind == store.ActionParkRecurs:
		return nil
	case first != 0:
		return callRefusals(ret.Actions, calls, reasonCallFirst)
	case len(ret.Actions) == 1:
		return []string{refusalNewAlone}
	}
	return nil
}

// callPositions returns the positions in actions of each park_recurs and park_new, in order.
func callPositions(actions []EngineAction) []int {
	var calls []int
	for i, action := range actions {
		if store.ActionParkRecurs == action.Kind || store.ActionParkNew == action.Kind {
			calls = append(calls, i)
		}
	}
	return calls
}

// callRefusals returns one refusal for the action at each of positions in actions, named as checkAction names its lines,
// with reason, or nil when positions is empty.
func callRefusals(actions []EngineAction, positions []int, reason string) []string {
	if len(positions) == 0 {
		return nil
	}
	refusals := make([]string, 0, len(positions))
	for _, i := range positions {
		refusals = append(refusals, fmt.Sprintf(`actions[%d] "%s": %s`, i, actions[i].Kind, reason))
	}
	return refusals
}

// checkUnresolvable returns the refusals of ret's unresolvable list. When the string it was read from was not a JSON array
// of objects, the list is refused as a whole with one line and no entry is checked. Otherwise an entry with an empty gap or
// an empty reason gets one line for it, and an entry whose recommendation is not release or correct gets one. An entry
// whose gap an earlier entry already names gets one line for the repeat. Each line names the entry by index, then the field.
func checkUnresolvable(ret Return) []string {
	if ret.UnresolvableError != "" {
		return []string{"unresolvable: " + reasonNotArray}
	}
	var refusals []string
	named := make(map[string]bool, len(ret.Unresolvable))
	for i, entry := range ret.Unresolvable {
		prefix := fmt.Sprintf("unresolvable[%d]", i)
		switch {
		case strings.TrimSpace(entry.Gap) == "":
			refusals = append(refusals, prefix+" gap: "+reasonEmpty)
		case named[entry.Gap]:
			refusals = append(refusals, prefix+" gap: "+reasonNamedEarlier)
		}
		named[entry.Gap] = true
		if strings.TrimSpace(entry.Reason) == "" {
			refusals = append(refusals, prefix+" reason: "+reasonEmpty)
		}
		if entry.Recommended != "release" && entry.Recommended != "correct" {
			refusals = append(refusals, prefix+" recommended: "+reasonNotReleaseOrCorrect)
		}
	}
	return refusals
}

// The reasons a refusal of a return's question calls gives.
const (
	reasonCallsNotArray  = "not a JSON array of objects with question, call and reason"
	reasonNotQuestionRef = "not Q<n>"
	reasonNoCall         = "has no call; call each open question a planner turn asked stands or overtaken in " +
		"question_calls, or replace it with a new question"
	reasonCalledEarlier = "is called by an earlier entry"
	reasonNotPlanner    = "was not asked by a planner turn; only a question a planner turn asked takes a call"
	reasonNotCall       = "not " + store.CallStands + " or " + store.CallOvertaken
	reasonStandsAtEnd   = "stands beside outcome complete; a complete plan leaves no question waiting on its " +
		"answer, so return outcome wait, or call the question overtaken"
)

// checkQuestionCalls returns the refusals of ret's question calls, against questions, the epic's questions when the step
// started. Each question that was open then and that a planner turn asked, one with a turn above 0, takes exactly one
// call, unless a question of ret replaces it, which is its call. When the string the calls were read from was not a JSON
// array of objects, the calls are refused as a whole with one line and none is checked. Otherwise each entry gets one
// line for a question that is not Q<n>, names no question of the epic, names a question no planner turn asked, names a
// question that is not open, is called by an earlier entry, or is replaced by a question of ret; one for a call that is
// not stands or overtaken; one for a blank reason; and one for a stands call beside outcome complete. Each line names
// the entry by index, then the field. Then each question that takes a call and has none gets one line, in seq order.
func checkQuestionCalls(ret Return, questions []store.EpicQuestion) []string {
	if ret.QuestionCallsError != "" {
		return []string{"question_calls: " + reasonCallsNotArray}
	}
	replaced := make(map[int64]int, len(ret.Questions))
	for j, question := range ret.Questions {
		if seq, ok := store.QuestionSeq(question.Replaces); ok {
			replaced[seq] = j
		}
	}
	var refusals []string
	called := make(map[int64]bool, len(ret.QuestionCalls))
	for i, call := range ret.QuestionCalls {
		refusals = append(refusals, questionCallRefusals(i, call, ret.Outcome, questions, called, replaced)...)
		if seq, ok := store.QuestionSeq(call.Question); ok {
			called[seq] = true
		}
	}
	for _, question := range questions {
		_, replacedHere := replaced[question.Seq]
		if takesCall(question) && !called[question.Seq] && !replacedHere {
			refusals = append(refusals, fmt.Sprintf("question_calls: Q%d %s", question.Seq, reasonNoCall))
		}
	}
	return refusals
}

// questionCallRefusals returns the refusals of call, entry i of a return whose outcome is outcome, as
// checkQuestionCalls gives them, given the epic's questions, the questions earlier entries called, and the questions
// the return replaces.
func questionCallRefusals(
	i int, call QuestionCall, outcome string, questions []store.EpicQuestion, called map[int64]bool,
	replaced map[int64]int,
) []string {
	prefix := fmt.Sprintf("question_calls[%d]", i)
	var refusals []string
	seq, ok := store.QuestionSeq(call.Question)
	if !ok {
		refusals = append(refusals, prefix+" question: "+reasonNotQuestionRef)
	} else if reason := calledQuestionReason(call.Question, seq, questions, called, replaced); reason != "" {
		refusals = append(refusals, prefix+" question: "+reason)
	}
	if call.Call != store.CallStands && call.Call != store.CallOvertaken {
		refusals = append(refusals, prefix+" call: "+reasonNotCall)
	}
	if strings.TrimSpace(call.Reason) == "" {
		refusals = append(refusals, prefix+" reason: "+reasonEmpty)
	}
	if call.Call == store.CallStands && outcome == store.PlanOutcomeComplete {
		refusals = append(refusals, prefix+" call: "+reasonStandsAtEnd)
	}
	return refusals
}

// takesCall reports whether question takes a call from each planner turn: it is open, and a planner turn asked it.
func takesCall(question store.EpicQuestion) bool {
	return question.State == questionOpen && question.Turn > 0
}

// calledQuestionReason returns why a call may not name ref, question seq, among questions, given the questions earlier
// entries called and the questions the return replaces, by the index of the question that replaces each, or "" when it
// may.
func calledQuestionReason(
	ref string, seq int64, questions []store.EpicQuestion, called map[int64]bool, replaced map[int64]int,
) string {
	i := slices.IndexFunc(questions, func(question store.EpicQuestion) bool { return question.Seq == seq })
	switch {
	case i < 0:
		return ref + " names no question of the epic"
	case questions[i].Turn == 0:
		return ref + " " + reasonNotPlanner
	case questions[i].State != questionOpen:
		return fmt.Sprintf("%s is %s, not open", ref, questions[i].State)
	case called[seq]:
		return ref + " " + reasonCalledEarlier
	}
	if j, ok := replaced[seq]; ok {
		return fmt.Sprintf("%s is replaced by questions[%d] of this return, which is its call", ref, j)
	}
	return ""
}

// checkSpentGaps returns one refusal for each rerun_review action of ret that names a reviewer whose gap, "reviewer:" and
// the reviewer's name, has had store.GapTurnBound planner turns in turns, the planner turns each gap of the epic was
// given before the checked turn. Such a gap goes to the owner, so the planner declares it in unresolvable instead. An
// action that names no reviewer gets none; checkNeededFields refuses it.
func checkSpentGaps(ret Return, turns []store.GapTurn) []string {
	var refusals []string
	for i, action := range ret.Actions {
		if action.Kind != store.ActionRerunReview || action.Reviewer == "" {
			continue
		}
		gap := "reviewer:" + action.Reviewer
		given := 0
		for _, turn := range turns {
			if turn.Gap == gap {
				given++
			}
		}
		if given >= store.GapTurnBound {
			refusals = append(refusals, fmt.Sprintf(
				`actions[%d] "%s" %s: gap %s has had its %d planner turns; declare it in unresolvable instead`,
				i, action.Kind, argReviewer, gap, store.GapTurnBound))
		}
	}
	return refusals
}

// gapTriggerPrefix is the prefix of the id of each trigger a gap round writes for a live gap.
const gapTriggerPrefix = "gap:"

// priorGapTurns returns the planner turns of turns that were given before the turn woken by triggers. A gap round
// records each gap's turn when it starts, so the checked turn's own turn is already among turns. For each gap the checked
// turn was given, its highest-Turn entry is left out, and every other entry is kept, in order. The checked turn was given
// gap K when one of triggers has an id that starts gapTriggerPrefix and a cause whose first line starts "gap K: ". K is
// the text between "gap " and the first ": " of that line. A key holds no ": ", so K is the whole key.
func priorGapTurns(turns []store.GapTurn, triggers []store.EpicTrigger) []store.GapTurn {
	given := make(map[string]bool, len(triggers))
	for _, trigger := range triggers {
		if key, ok := gapKeyOf(trigger); ok {
			given[key] = true
		}
	}
	left := make(map[int]bool, len(given))
	for key := range given {
		last, found := 0, false
		var highest int64
		for i, turn := range turns {
			if turn.Gap == key && (!found || turn.Turn > highest) {
				last, highest, found = i, turn.Turn, true
			}
		}
		if found {
			left[last] = true
		}
	}
	prior := make([]store.GapTurn, 0, len(turns))
	for i, turn := range turns {
		if !left[i] {
			prior = append(prior, turn)
		}
	}
	return prior
}

// gapKeyOf returns the gap key that trigger is a gap trigger for, read from its cause's first line as priorGapTurns
// describes, and whether trigger is a gap trigger with one.
func gapKeyOf(trigger store.EpicTrigger) (string, bool) {
	if !strings.HasPrefix(trigger.ID, gapTriggerPrefix) {
		return "", false
	}
	first, _, _ := strings.Cut(trigger.Cause, "\n")
	rest, ok := strings.CutPrefix(first, "gap ")
	if !ok {
		return "", false
	}
	key, _, ok := strings.Cut(rest, ": ")
	return key, ok
}

// kindRefusals returns the refusal of a task whose kind is neither the empty kind nor design, as a slice so that
// checkTask, already at the complexity limit, takes no branch of its own for it.
func kindRefusals(prefix, kind string) []string {
	if kind == "" || kind == store.TaskKindDesign {
		return nil
	}
	return []string{fmt.Sprintf("%s kind: unknown kind %q", prefix, kind)}
}

// checkTask returns the refusals of one task's fields, in the order title, deliverable, kind, files, test_changes,
// requirements, gate, the evidence string that did not read, each line of the evidence item's form, the depends_on
// refusals, then the gate and the judge that do not resolve. graph is the return's depends_on graph and the epic's
// tasks.
func checkTask(
	i int, task Task, known map[string]bool, graph taskGraph, gate, judge func(name string) error,
) []string {
	prefix := fmt.Sprintf(`tasks[%d] "%s"`, i, task.Title)
	var refusals []string
	if strings.TrimSpace(task.Title) == "" {
		refusals = append(refusals, prefix+" title: "+reasonEmpty)
	}
	if strings.TrimSpace(task.Deliverable) == "" {
		refusals = append(refusals, prefix+" deliverable: "+reasonEmpty)
	}
	refusals = append(refusals, kindRefusals(prefix, task.Kind)...)
	if len(task.Files) == 0 {
		refusals = append(refusals, prefix+" files: "+reasonNoFiles)
	}
	for j, file := range task.Files {
		if reason := FileRefusal(file); reason != "" {
			refusals = append(refusals, fmt.Sprintf("%s files[%d]: %s", prefix, j, reason))
		}
	}
	refusals = append(refusals, testChangeRefusals(prefix, task)...)
	refusals = append(refusals, unknownRequirements(prefix+" requirements", task.Requirements, known)...)
	refusals = append(refusals, unknownRequirements(prefix+" contributes", task.Contributes, known)...)
	if strings.TrimSpace(task.Gate) == "" {
		refusals = append(refusals, prefix+" gate: "+reasonEmpty)
	}
	if task.EvidenceError != "" {
		refusals = append(refusals, prefix+" evidence: not a JSON object: "+task.EvidenceError)
	}
	for _, line := range evidence.CheckTask(task.Evidence) {
		refusals = append(refusals, prefix+" evidence."+line)
	}
	if testItemOfTestsOnly(task) {
		refusals = append(refusals, prefix+" evidence.kind: "+reasonTestsOnly)
	}
	refusals = append(refusals, graph.dependsOnRefusals(i)...)
	if strings.TrimSpace(task.Gate) != "" {
		if err := gate(task.Gate); err != nil {
			refusals = append(refusals, prefix+" gate: "+err.Error())
		}
	}
	if strings.TrimSpace(task.Evidence.Judge) != "" {
		if err := judge(task.Evidence.Judge); err != nil {
			refusals = append(refusals, prefix+" evidence.judge: "+err.Error())
		}
	}
	return refusals
}

// reasonTestsOnly is why a test item is refused on a task whose files are all test files.
const reasonTestsOnly = "test, but every file of the task is a test file. A test item's green first runs its tests at " +
	"the base with the rest of the commit left out, and they must fail there; with no other file in the change " +
	"that run is the commit itself, so it passes as green does and the task can never be met. Give a task that " +
	"only adds, rewrites or fixes tests kind capture with no tests, and a conclusion its base output cannot show"

// testItemOfTestsOnly reports whether task's evidence is a test item while every one of its files is a test file
// (evidence.TestFile). Its reproduction overlays its tests on the base, so the change it would leave out is empty.
func testItemOfTestsOnly(task Task) bool {
	return task.Evidence.Kind == evidence.KindTest && len(task.Files) > 0 && !slices.ContainsFunc(task.Files,
		func(file string) bool { return !evidence.TestFile(file) })
}

// testChangeRefusals returns one refusal per test_changes element of task that is not one of the task's files.
func testChangeRefusals(prefix string, task Task) []string {
	var refusals []string
	for j, file := range task.TestChanges {
		if !slices.Contains(task.Files, file) {
			refusals = append(refusals, fmt.Sprintf("%s test_changes[%d]: %s", prefix, j, reasonNotTaskFile))
		}
	}
	return refusals
}

// catastropheKinds returns the four kinds of catastrophe a planner question names: the only grounds on which a question
// asks the owner. The schema's catastrophe enum lists the same four.
func catastropheKinds() []string {
	return []string{"irreversible-step", "contract-cannot-hold", "premise-false", "cannot-proceed"}
}

// checkQuestion returns the refusals of one question, in the order store.QuestionRefusals states its rules, then the
// catastrophe refusal, which the store does not state. Each line names the question by index and label, so the planner
// sees the same rules the store applies when it writes the turn.
func checkQuestion(i int, question Question) []string {
	prefix := fmt.Sprintf(`questions[%d] "%s"`, i, question.Label)
	lines := store.QuestionRefusals(questionInputOf(question))
	kinds := catastropheKinds()
	if !slices.Contains(kinds, question.Catastrophe) {
		lines = append(lines, "catastrophe: not one of "+strings.Join(kinds, ", "))
	}
	refusals := make([]string, 0, len(lines))
	for _, line := range lines {
		refusals = append(refusals, prefix+" "+line)
	}
	return refusals
}

// The closes an action may name: a superseded close names the epic that replaces it, and an abandoned close may name one.
const (
	closeSuperseded = "superseded"
	closeAbandoned  = "abandoned"
)

// The reason a refusal gives for an action field that is not above 0, and for one that is not a close the planner may
// name, and the reason for a field the action's kind does not use.
const (
	reasonAboveZero = "not above 0"
	reasonNotClose  = "not superseded or abandoned"
	reasonUnused    = "not used by this kind; leave it empty or 0"
)

// The reasons a refusal of an unresolvable list gives: the list is not a JSON array of objects, an entry's recommendation is
// not release or correct, and an entry's gap is one an earlier entry already names.
const (
	reasonNotArray            = "not a JSON array of objects with gap, reason and recommended"
	reasonNotReleaseOrCorrect = "not release or correct"
	reasonNamedEarlier        = "names a gap an earlier entry names"
)

// minSplitTasks is the fewest descendants a split action may name: one descendant is no split of its task.
const minSplitTasks = 2

// The reasons a refusal of a split action's descendants gives: there are fewer than minSplitTasks, a descendant repeats
// the title of an earlier one, and a file of a descendant is one an earlier descendant names.
const (
	reasonFewerDescendants = "fewer than two descendants"
	reasonRepeatedTitle    = "repeats the title of an earlier descendant"
	reasonFileNamedEarlier = "named by an earlier descendant"
)

// actionKinds returns the kinds an action may name, in the order the refusal lists them.
func actionKinds() []string {
	return []string{
		store.ActionRetryNode, store.ActionRetryEpic, store.ActionFailTask, store.ActionResumeRelease,
		store.ActionCloseEpic, store.ActionAmendEvidence, store.ActionChangeApproach, store.ActionSendBack,
		store.ActionRerunReview, store.ActionReopenDesign, store.ActionSplit, store.ActionParkRecurs,
		store.ActionParkNew, store.ActionWait,
	}
}

// actionFields returns the fields kind uses, by the names the return gives them, and whether kind is one of actionKinds.
func actionFields(kind string) ([]string, bool) {
	switch kind {
	case store.ActionRetryNode:
		return []string{argNode}, true
	case store.ActionRetryEpic:
		return nil, true
	case store.ActionFailTask:
		return []string{argTask}, true
	case store.ActionResumeRelease:
		return nil, true
	case store.ActionCloseEpic:
		return []string{argClose, argBy}, true
	case store.ActionAmendEvidence:
		return []string{argRequirement, argItem}, true
	case store.ActionChangeApproach:
		return []string{argTask, argDeliverable, argItem, argFiles, argRemove}, true
	case store.ActionSendBack:
		return []string{argTask}, true
	case store.ActionRerunReview:
		return []string{argReviewer}, true
	case store.ActionReopenDesign:
		return []string{argTask, argDeliverable}, true
	case store.ActionSplit:
		return []string{argTask, argTasks}, true
	case store.ActionParkRecurs, store.ActionParkNew:
		return nil, true
	case store.ActionWait:
		return waitKeys(), true
	}
	return nil, false
}

// waitKeys returns the keys a wait's args hold, which are the fields a wait uses.
func waitKeys() []string {
	return []string{argFor, argUntil, argCheck, argMax}
}

// checkAction returns the refusals of one action of a return, at position i, in the order of the rules: the kind, args
// that do not read or hold a key no kind uses, the fields its kind needs, the fields its kind does not use, then a wait's
// spec, then the reason. An unknown kind has no other field to check. An amend_evidence action's own fields are
// checkAmendAction's, and a change_approach action's item is checkApproachAction's.
func checkAction(i int, action EngineAction) []string {
	prefix := fmt.Sprintf(`actions[%d] "%s"`, i, action.Kind)
	var refusals []string
	refuse := func(field, reason string) {
		refusals = append(refusals, prefix+" "+field+": "+reason)
	}
	used, known := actionFields(action.Kind)
	switch {
	case known && action.ArgsError != "":
		refuse("args", action.ArgsError)
	case known:
		for _, key := range action.Unknown {
			if slices.Contains(used, key) {
				continue
			}
			refuse("args", "no kind uses the key "+key)
		}
		checkNeededFields(action, refuse)
		checkUnusedFields(action, used, refuse)
		if action.Kind == store.ActionWait {
			refusals = append(refusals, checkWaitSpec(i, action)...)
		}
	default:
		refuse("kind", "not one of "+strings.Join(actionKinds(), ", "))
	}
	if strings.TrimSpace(action.Reason) == "" {
		refuse("reason", reasonEmpty)
	}
	return refusals
}

// The reasons a refusal of a return's waits gives: a complete plan holds no wait, and a return holds one wait.
const (
	reasonWaitAtEnd = "actions: a wait beside outcome complete; a complete plan holds no wait, so return outcome " +
		"wait, or drop the wait"
	reasonSecondWait = "a second wait; a return holds one wait, so return one"
)

// checkWaitSpec returns the refusals of the wait at position i, each named as checkAction names its lines, actions[i] wait
// then the field and the reason ReadWaitSpec gives it.
func checkWaitSpec(i int, action EngineAction) []string {
	_, lines := store.ReadWaitSpec(action.Args)
	refusals := make([]string, 0, len(lines))
	for _, line := range lines {
		refusals = append(refusals, fmt.Sprintf("actions[%d] wait %s", i, line))
	}
	return refusals
}

// checkWaits returns the refusals of ret's waits. A return with a wait beside outcome complete gets one line, since a
// complete plan holds no wait. A return with more than one wait gets one line for each wait after the first, named by its
// index, since a return holds one wait.
func checkWaits(ret Return) []string {
	var waits []int
	for i, action := range ret.Actions {
		if action.Kind == store.ActionWait {
			waits = append(waits, i)
		}
	}
	var refusals []string
	if len(waits) > 0 && ret.Outcome == store.PlanOutcomeComplete {
		refusals = append(refusals, reasonWaitAtEnd)
	}
	for _, i := range waits[min(1, len(waits)):] {
		refusals = append(refusals, fmt.Sprintf("actions[%d] wait: %s", i, reasonSecondWait))
	}
	return refusals
}

// checkNeededFields calls refuse for each field action's kind needs that is missing or wrong: a retry_node names a node,
// a fail_task names a task above 0, a close_epic names a close of superseded or abandoned and, when superseded, a by,
// a change_approach or reopen_design names a task above 0 and a deliverable, a send_back and a split name a task above
// 0, and a rerun_review names a reviewer. An amend_evidence action's fields are checkAmendAction's, a change_approach
// action's item is checkApproachAction's, and a split's descendants are checkSplitAction's.
func checkNeededFields(action EngineAction, refuse func(field, reason string)) {
	switch action.Kind {
	case store.ActionRetryNode:
		if strings.TrimSpace(action.Node) == "" {
			refuse(argNode, reasonEmpty)
		}
	case store.ActionRerunReview:
		if strings.TrimSpace(action.Reviewer) == "" {
			refuse(argReviewer, reasonEmpty)
		}
	case store.ActionFailTask, store.ActionSendBack, store.ActionSplit:
		if action.Task <= 0 {
			refuse(argTask, reasonAboveZero)
		}
	case store.ActionCloseEpic:
		if action.Close != closeSuperseded && action.Close != closeAbandoned {
			refuse(argClose, reasonNotClose)
		}
		if action.Close == closeSuperseded && strings.TrimSpace(action.By) == "" {
			refuse(argBy, reasonEmpty)
		}
	case store.ActionChangeApproach, store.ActionReopenDesign:
		if action.Task <= 0 {
			refuse(argTask, reasonAboveZero)
		}
		if strings.TrimSpace(action.Deliverable) == "" {
			refuse(argDeliverable, reasonEmpty)
		}
	}
}

// checkAmendAction returns the refusals of the fields of an amend_evidence action at position i, named as checkAction
// names its lines: a requirement that is not one of the epic's Requirement ids, each line evidence.Check gives for the
// item, as item.<line>, and an item judge that judge does not resolve. An action of another kind, and one whose args did
// not read, which checkAction refuses, get none. Whether the item changes the Requirement's conclusion or kind is
// checkAmendKeeps' to refuse, and whether its red holds at the epic's base is the engine's.
func checkAmendAction(
	i int,
	action EngineAction,
	requirements map[string]bool,
	judge func(name string) error,
) []string {
	if action.Kind != store.ActionAmendEvidence || action.ArgsError != "" {
		return nil
	}
	prefix := fmt.Sprintf(`actions[%d] "%s"`, i, action.Kind)
	var refusals []string
	if !requirements[action.Requirement] {
		refusals = append(refusals, prefix+" "+argRequirement+": "+reasonRequirement)
	}
	return append(refusals, checkItemLines(prefix, action.Item, judge)...)
}

// checkApproachAction returns the refusals of the item of a change_approach action at position i, named as checkAction
// names its lines: each line evidence.Check gives for the item, as item.<line>, and an item judge that judge does not
// resolve. The zero item is no item, as the store stores it, so it gets none, and so does an action of another kind, and
// one whose args did not read, which checkAction refuses. Any other item is checked, so the store never keeps an item the
// planner did not check.
func checkApproachAction(i int, action EngineAction, judge func(name string) error) []string {
	if action.Kind != store.ActionChangeApproach || action.ArgsError != "" || reflect.ValueOf(action.Item).IsZero() {
		return nil
	}
	return checkItemLines(fmt.Sprintf(`actions[%d] "%s"`, i, action.Kind), action.Item, judge)
}

// checkApproachFiles returns one refusal for each file a change_approach action at position i adds that FileRefusal
// refuses, named as checkAction names its lines. The files a change of approach removes are the task's own, which the
// store checks. An action of another kind, and one whose args did not read, get none.
func checkApproachFiles(i int, action EngineAction) []string {
	if action.Kind != store.ActionChangeApproach || action.ArgsError != "" {
		return nil
	}
	var refusals []string
	for j, file := range action.Files {
		if reason := FileRefusal(file); reason != "" {
			refusals = append(refusals, fmt.Sprintf(`actions[%d] "%s" files[%d]: %s`, i, action.Kind, j, reason))
		}
	}
	return refusals
}

// checkSplitAction returns the refusals of a split action at position i, named as checkAction names its lines: fewer
// than minSplitTasks descendants, then the refusals of each descendant in order, from checkDescendant. An action of
// another kind, and one whose args did not read, which checkAction refuses, get none. Whether the split's files and
// claims match the task it splits is the store's to refuse.
func checkSplitAction(
	i int, action EngineAction, known map[string]bool, gate, judge func(name string) error,
) []string {
	if action.Kind != store.ActionSplit || action.ArgsError != "" {
		return nil
	}
	var refusals []string
	if len(action.Split) < minSplitTasks {
		refusals = append(refusals, fmt.Sprintf(`actions[%d] "%s" %s: %s`,
			i, action.Kind, argTasks, reasonFewerDescendants))
	}
	titles := make(map[string]bool, len(action.Split))
	files := make(map[string]bool)
	for j, descendant := range action.Split {
		item := fmt.Sprintf(`actions[%d] "%s" %s[%d] "%s"`, i, action.Kind, argTasks, j, descendant.Title)
		refusals = append(refusals, checkDescendant(item, descendant, titles, files, known, gate, judge)...)
	}
	return refusals
}

// checkDescendant returns the refusals of descendant, named by item, in the order of a task's fields: its title, which
// may not repeat the title of an earlier descendant, its deliverable, its files, which may not repeat a file an earlier
// descendant names, its test changes, which must be among its files, its claims and contributes, which must be
// Requirements of the epic, its gate, which must resolve to a command gate, and its evidence item. Its title and files
// then join titles and files, which hold the descendants before the next one.
func checkDescendant(
	item string, descendant Descendant, titles, files, known map[string]bool, gate, judge func(name string) error,
) []string {
	var refusals []string
	switch {
	case strings.TrimSpace(descendant.Title) == "":
		refusals = append(refusals, item+" title: "+reasonEmpty)
	case titles[descendant.Title]:
		refusals = append(refusals, item+" title: "+reasonRepeatedTitle)
	}
	titles[descendant.Title] = true
	if strings.TrimSpace(descendant.Deliverable) == "" {
		refusals = append(refusals, item+" deliverable: "+reasonEmpty)
	}
	if len(descendant.Files) == 0 {
		refusals = append(refusals, item+" files: "+reasonNoFiles)
	}
	for k, file := range descendant.Files {
		reason := FileRefusal(file)
		if reason == "" && files[file] {
			reason = reasonFileNamedEarlier
		}
		if reason != "" {
			refusals = append(refusals, fmt.Sprintf("%s files[%d]: %s", item, k, reason))
		}
	}
	for _, file := range descendant.Files {
		files[file] = true
	}
	view := Task{Files: descendant.Files, TestChanges: descendant.TestChanges}
	refusals = append(refusals, testChangeRefusals(item, view)...)
	refusals = append(refusals, unknownRequirements(item+" claims", descendant.Claims, known)...)
	refusals = append(refusals, unknownRequirements(item+" contributes", descendant.Contributes, known)...)
	if strings.TrimSpace(descendant.Gate) == "" {
		refusals = append(refusals, item+" gate: "+reasonEmpty)
	} else if err := gate(descendant.Gate); err != nil {
		refusals = append(refusals, item+" gate: "+err.Error())
	}
	return append(refusals, checkItemLines(item, descendant.Evidence, judge)...)
}

// checkItemLines returns the refusals of item as the item field of the action named by prefix: each line evidence.Check
// gives, as item.<line>, and an item.judge line when judge does not resolve item's judge.
func checkItemLines(prefix string, item evidence.Item, judge func(name string) error) []string {
	var refusals []string
	for _, line := range evidence.Check(item) {
		refusals = append(refusals, prefix+" "+argItem+"."+line)
	}
	if strings.TrimSpace(item.Judge) != "" {
		if err := judge(item.Judge); err != nil {
			refusals = append(refusals, prefix+" "+argItem+".judge: "+err.Error())
		}
	}
	return refusals
}

// checkUnusedFields calls refuse for each field action sets that its kind, whose fields are used, does not use.
func checkUnusedFields(action EngineAction, used []string, refuse func(field, reason string)) {
	fields := []struct {
		name string
		set  bool
	}{
		{argNode, action.Node != ""},
		{argTask, action.Task != 0},
		{argClose, action.Close != ""},
		{argBy, action.By != ""},
		{argRequirement, action.Requirement != ""},
		{argItem, itemSet(action.Item)},
		{argDeliverable, action.Deliverable != ""},
		{argFiles, len(action.Files) > 0},
		{argRemove, len(action.Remove) > 0},
		{argReviewer, action.Reviewer != ""},
		{argTasks, len(action.Split) > 0},
	}
	for _, field := range fields {
		if field.set && !slices.Contains(used, field.name) {
			refuse(field.name, reasonUnused)
		}
	}
}

// itemSet reports whether item sets any field: a list with an element, a limit, or a text that is not empty.
func itemSet(item evidence.Item) bool {
	lists := len(item.Capture) + len(item.Artifacts) + len(item.Supplied) + len(item.Tests)
	return lists > 0 || item.Limit != 0 || item.Conclusion != "" || item.Judge != "" || item.Kind != ""
}

// taskGraph is what Check knows of a return's depends_on entries and of the epic's tasks. titles maps each title to
// the return tasks that have it. reach[i][k] reports whether return task i reaches return task k through one or more
// entries that name a return task by its title. epic holds the epic's tasks by their name, T<n>.
type taskGraph struct {
	ret    Return
	titles map[string][]int
	reach  [][]bool
	epic   map[string]store.EpicTask
}

// newTaskGraph returns the depends_on graph of ret over the epic's tasks. A title names a return task only when
// exactly one task of the return has it, and a name that is a T<n> is an epic task's, never a title.
func newTaskGraph(ret Return, tasks []store.EpicTask) taskGraph {
	graph := taskGraph{
		ret:    ret,
		titles: make(map[string][]int, len(ret.Tasks)),
		reach:  make([][]bool, len(ret.Tasks)),
		epic:   make(map[string]store.EpicTask, len(tasks)),
	}
	for i, task := range ret.Tasks {
		graph.titles[task.Title] = append(graph.titles[task.Title], i)
	}
	edges := make([][]int, len(ret.Tasks))
	for i, task := range ret.Tasks {
		for _, name := range task.DependsOn {
			if titled := graph.titles[name]; !isTName(name) && len(titled) == 1 {
				edges[i] = append(edges[i], titled[0])
			}
		}
	}
	for i := range ret.Tasks {
		graph.reach[i] = reachable(edges, i)
	}
	for _, task := range tasks {
		graph.epic["T"+strconv.FormatInt(task.Seq, 10)] = task
	}
	return graph
}

// reachable returns, for each task, whether start reaches it through one or more of edges, which lists the tasks each
// task depends on.
func reachable(edges [][]int, start int) []bool {
	seen := make([]bool, len(edges))
	stack := slices.Clone(edges[start])
	for len(stack) > 0 {
		k := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[k] {
			continue
		}
		seen[k] = true
		stack = append(stack, edges[k]...)
	}
	return seen
}

// isTName reports whether name is a T<n>: a T and then digits, the name the planner gives an epic task by its number.
func isTName(name string) bool {
	digits, ok := strings.CutPrefix(name, "T")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// dependsOnRefusals returns the refusals of the depends_on of return task i: one line when the list did not read, or
// else one line for each entry that dependsOnReason refuses, named by its index.
func (g taskGraph) dependsOnRefusals(i int) []string {
	task := g.ret.Tasks[i]
	prefix := fmt.Sprintf(`tasks[%d] "%s"`, i, task.Title)
	if task.DependsOnError != "" {
		return []string{prefix + " depends_on: " + reasonNotStringArray + ": " + task.DependsOnError}
	}
	var refusals []string
	for j, name := range task.DependsOn {
		if reason := g.dependsOnReason(i, name); reason != "" {
			refusals = append(refusals, fmt.Sprintf("%s depends_on[%d]: %s", prefix, j, reason))
		}
	}
	return refusals
}

// dependsOnReason returns the reason the depends_on entry name of return task i is refused, or "" when it passes. A
// T<n> must name an epic task that is neither failed, a gap nor split. Any other name must be the title of exactly one
// task of the return, and the entry must not be part of a cycle of depends_on, a self-reference included.
func (g taskGraph) dependsOnReason(i int, name string) string {
	if isTName(name) {
		task, ok := g.epic[name]
		switch {
		case !ok:
			return reasonNoEpicTask
		case task.Status == taskFailed:
			return reasonFailedTask
		case task.Status == store.TaskGap:
			return reasonGapTask
		case task.Status == store.TaskSplit:
			return reasonSplitTask
		}
		return ""
	}
	titled := g.titles[name]
	switch {
	case len(titled) == 0:
		return reasonNoName
	case len(titled) > 1:
		return reasonSharedTitle
	}
	if k := titled[0]; k == i || g.reach[k][i] {
		return reasonCycle
	}
	return ""
}

// FileRefusal returns why file cannot be a task's file on its own, or "" when it can: a path that is not a normalized
// repository-relative file path, or one inside a .git directory.
func FileRefusal(file string) string {
	if !fileFormOK(file) {
		return reasonFileForm
	}
	if inGitDir(file) {
		return reasonGitDir
	}
	return ""
}

// fileFormOK reports whether file is a normalized repository-relative file path: non-empty, no surrounding white
// space, no leading slash or backslash, already clean, and no . or .. component.
func fileFormOK(file string) bool {
	if file == "" || strings.TrimSpace(file) != file || strings.HasPrefix(file, "/") || strings.Contains(file, `\`) {
		return false
	}
	if path.Clean(file) != file {
		return false
	}
	for part := range strings.SplitSeq(file, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// inGitDir reports whether file is a .git directory or lies inside one, at any depth and in any letter case. A task
// that owned a file there, such as a hook, could run code on later git operations.
func inGitDir(file string) bool {
	for part := range strings.SplitSeq(file, "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

// stringSet returns the set of items.
func stringSet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, item := range items {
		set[item] = true
	}
	return set
}

// unknownRequirements returns one refusal for each id among ids that known does not hold, named field[k].
func unknownRequirements(field string, ids []string, known map[string]bool) []string {
	var refusals []string
	for k, id := range ids {
		if !known[id] {
			refusals = append(refusals, fmt.Sprintf("%s[%d]: %s", field, k, reasonRequirement))
		}
	}
	return refusals
}

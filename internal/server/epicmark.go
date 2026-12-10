package server

import (
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The states a Requirement shows. The first that holds decides it, in this order: proven, failed, held, in_flight, and
// not_reached when none does. proven and failed are requirementProven and requirementFailed, which contractwork.go
// declares with the same spellings.
const (
	requirementHeld       = "held"
	requirementInFlight   = "in_flight"
	requirementNotReached = "not_reached"
)

// The centers an epic shows. The first that holds decides it, in this order: asks, paused, releasing, shipped,
// ended_short, and running when none does.
const (
	centerAsks       = "asks"
	centerPaused     = "paused"
	centerReleasing  = "releasing"
	centerShipped    = "shipped"
	centerEndedShort = "ended_short"
	centerRunning    = "running"
)

// The spellings the derivation reads by name: an ended run, a task's status, a failed release step, the ending that
// asks the owner to release or close, and the phases an epic ends in besides those.
const (
	runStateEnded        = "ended"
	taskStatusDone       = "done"
	taskStatusFailed     = "failed"
	taskStatusIntegrated = "integrated"
	releaseStepFailed    = "failed"
	phaseEndedWithGaps   = "ended_with_gaps"
)

// markTask is a task as the Requirement states and the center read it: the label its labeled steps carry, its status,
// its stage and the Requirements it names.
type markTask struct {
	label        string
	status       string
	stage        string
	requirements []string
}

// orreryMarkTasks returns each task of an orreryd epic as a markTask, in order. A build task's steps carry its id.
func orreryMarkTasks(tasks []*enginev1.EpicTask) []markTask {
	out := make([]markTask, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, markTask{
			label:        task.GetId(),
			status:       task.GetStatus(),
			stage:        task.GetStage(),
			requirements: task.GetRequirements(),
		})
	}
	return out
}

// started reports whether the task has started: its build has a stage, its status is one a started task holds, or one
// of its labeled steps exists.
func (t markTask) started(steps []*orreryv1.EpicStep) bool {
	if t.stage != "" || taskStatusStarted(t.status) {
		return true
	}
	return slices.ContainsFunc(steps, func(step *orreryv1.EpicStep) bool {
		return step.GetTask() == t.label
	})
}

// heldIn reports whether a running step of the task is held: a labeled step of the task that has no end and is held.
func (t markTask) heldIn(steps []*orreryv1.EpicStep) bool {
	return slices.ContainsFunc(steps, func(step *orreryv1.EpicStep) bool {
		return step.GetTask() == t.label && step.GetEnd() == "" && step.GetHeld()
	})
}

// failed reports whether the task's build failed.
func (t markTask) failed() bool {
	return t.status == taskStatusFailed
}

// taskStatusStarted reports whether a status is one a started task holds, compared without case. A task whose status is
// open or pending has not started.
func taskStatusStarted(status string) bool {
	switch strings.ToLower(status) {
	case "dispatched", "gated", "gap", taskStatusFailed, taskStatusDone, taskStatusIntegrated:
		return true
	}
	return false
}

// tasksNaming returns the tasks that name the Requirement id, in order.
func tasksNaming(id string, tasks []markTask) []markTask {
	var out []markTask
	for _, task := range tasks {
		if slices.Contains(task.requirements, id) {
			out = append(out, task)
		}
	}
	return out
}

// greenPassed reports whether a green run of the Requirement id passed.
func greenPassed(id string, runs []*enginev1.EvidenceRun) bool {
	return slices.ContainsFunc(runs, func(run *enginev1.EvidenceRun) bool {
		return run.GetItem() == id && run.GetPhase() == evidence.PhaseGreen && run.GetPassed()
	})
}

// latestGreenFailed reports whether the newest green run of the Requirement id has ended without passing. A run that is
// still running is not a failure. Runs created in the same second are ordered by their listing, the later one newer.
func latestGreenFailed(id string, runs []*enginev1.EvidenceRun) bool {
	var latest *enginev1.EvidenceRun
	for _, run := range runs {
		if run.GetItem() != id || run.GetPhase() != evidence.PhaseGreen {
			continue
		}
		if latest == nil || run.GetCreated() >= latest.GetCreated() {
			latest = run
		}
	}
	return latest != nil && latest.GetState() == runStateEnded && !latest.GetPassed()
}

// runningRun reports whether a run of the Requirement id has not ended.
func runningRun(id string, runs []*enginev1.EvidenceRun) bool {
	return slices.ContainsFunc(runs, func(run *enginev1.EvidenceRun) bool {
		return run.GetItem() == id && run.GetState() != runStateEnded
	})
}

// requirementState returns the state of the Requirement id, the first state that holds: proven when proven is set,
// failed when its latest green run failed or a task naming it failed, held when a task naming it has a held running
// step, in_flight when a task naming it has started or a run of it is running, and not_reached otherwise. The caller
// decides proven: a passed green run of the Requirement.
func requirementState(
	id string,
	proven bool,
	tasks []markTask,
	steps []*orreryv1.EpicStep,
	runs []*enginev1.EvidenceRun,
) string {
	naming := tasksNaming(id, tasks)
	switch {
	case proven:
		return requirementProven
	case latestGreenFailed(id, runs) || slices.ContainsFunc(naming, markTask.failed):
		return requirementFailed
	case slices.ContainsFunc(naming, func(task markTask) bool { return task.heldIn(steps) }):
		return requirementHeld
	case runningRun(id, runs) || slices.ContainsFunc(naming, func(task markTask) bool { return task.started(steps) }):
		return requirementInFlight
	}
	return requirementNotReached
}

// orreryRequirements returns the EpicRequirement of each Requirement of an orreryd epic's contract, in contract order,
// each with its state, from the epic's build tasks, its labeled steps and its evidence runs.
func orreryRequirements(
	stored *enginev1.StoredEpic,
	steps []*orreryv1.EpicStep,
	runs []*enginev1.EvidenceRun,
) []*orreryv1.EpicRequirement {
	requirements := epicRequirementMessages(stored.GetContract().GetRequirements(), runs)
	tasks := orreryMarkTasks(stored.GetTasks())
	for _, requirement := range requirements {
		id := requirement.GetId()
		requirement.State = requirementState(id, greenPassed(id, runs), tasks, steps, runs)
	}
	return requirements
}

// asksOwner reports whether something asks the owner: an open question its steerer does not hold, a failed release
// step, a park that opens a question its steerer does not hold, a held running step, or an orreryd epic that ended with
// gaps, which asks the owner to release it anyway or close it. A question or park the steerer holds is the steerer's
// move until it escalates it (see epicQuestionMessages and steererParked).
func asksOwner(resp *orreryv1.EpicsGetResponse, stored *enginev1.StoredEpic) bool {
	epic := resp.GetEpic()
	endedWithGaps := epic.GetSource() == epicSourceOrreryd && epic.GetOutcome() == phaseEndedWithGaps
	class := store.ParkClass(stored.GetParkClass())
	ownerParked := stored.GetParked() != "" && (class.OpensQuestion() || class == store.ParkClassReleaseOwnerStop)
	return slices.ContainsFunc(resp.GetQuestions(), func(question *orreryv1.EpicQuestion) bool {
		return !question.GetSteererHeld()
	}) ||
		slices.ContainsFunc(resp.GetReleaseSteps(), func(step *orreryv1.EpicReleaseProof) bool {
			return step.GetState() == releaseStepFailed
		}) ||
		(ownerParked && !steererParked(stored)) ||
		slices.ContainsFunc(resp.GetSteps(), func(step *orreryv1.EpicStep) bool {
			return step.GetEnd() == "" && step.GetHeld()
		}) ||
		endedWithGaps
}

// endedPhase reports whether phase is one an epic ends in, closed phases included. The list is the store's own, which it
// keeps unexported, so it is repeated here.
func endedPhase(phase string) bool {
	switch phase {
	case "clean", phaseEndedWithGaps, epicPhaseReleased, epicPhaseDone, "stopped":
		return true
	}
	return store.IsClosedPhase(phase)
}

// epicCentre returns the center of an epic from its answer and its stored epic. The first that holds decides it: asks
// when asksOwner holds, paused when the epic is paused, releasing when its phase is releasing, shipped when it is
// released (an outcome that starts with released), ended_short for any other ended phase, and running otherwise.
func epicCentre(resp *orreryv1.EpicsGetResponse, stored *enginev1.StoredEpic) string {
	phase := resp.GetEpic().GetOutcome()
	switch {
	case asksOwner(resp, stored):
		return centerAsks
	case resp.GetPaused():
		return centerPaused
	case phase == store.PhaseReleasing:
		return centerReleasing
	case leadingLetters(phase) == epicPhaseReleased:
		return centerShipped
	case endedPhase(phase):
		return centerEndedShort
	}
	return centerRunning
}

// leadingLetters returns the run of ASCII letters at the start of s, which is empty when s does not start with one.
func leadingLetters(s string) string {
	end := 0
	for end < len(s) && (s[end] >= 'a' && s[end] <= 'z' || s[end] >= 'A' && s[end] <= 'Z') {
		end++
	}
	return s[:end]
}

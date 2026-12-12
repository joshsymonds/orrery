package planner

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// unclaimedIDs returns the ids of the Requirements whose evidence items are not marked read after release, in contract
// order. A Requirement marked so is read by the release's last step, so no task needs to claim it, and unclaimedLines
// is given only these ids.
func unclaimedIDs(requirements []store.ChangeRequirement) []string {
	var ids []string
	for _, requirement := range requirements {
		if !requirement.Item.AfterRelease {
			ids = append(ids, requirement.ID)
		}
	}
	return ids
}

// afterReleaseLines returns one line per Requirement of the epic whose evidence item is marked read after release, in
// contract order, for the prompt's Read after release section. The release's last step proves each one, so no task
// needs to claim it, whether or not a stored task does.
func afterReleaseLines(requirements []store.ChangeRequirement) []string {
	var lines []string
	for _, requirement := range requirements {
		if requirement.Item.AfterRelease {
			lines = append(lines, fmt.Sprintf(
				"- %s is read after release by the release's last step, so no task needs to claim it", requirement.ID,
			))
		}
	}
	return lines
}

// unclaimedLines returns one line per Requirement of the epic that no live stored task claims, in contract order, for the
// prompt's Unclaimed requirements section. requirements are the epic's Requirement ids in contract order, and tasks are
// the epic's stored tasks. A task is live while it is not failed, so a task on the ladder or ended as a gap holds its
// claims. Coverage is information the planner reads, never a refusal of its return. The prompt gives it only the
// Requirements that are not marked read after release (unclaimedIDs).
func unclaimedLines(requirements []string, tasks []store.ChangeTask) []string {
	claimed := liveClaims(tasks)
	var lines []string
	for _, id := range requirements {
		if !claimed[id] {
			lines = append(lines, fmt.Sprintf("- %s is claimed by no live task", id))
		}
	}
	return lines
}

// liveClaims returns the set of Requirement ids a stored task that is not failed claims.
func liveClaims(tasks []store.ChangeTask) map[string]bool {
	claimed := make(map[string]bool)
	for _, task := range tasks {
		if task.Status == taskFailed {
			continue
		}
		for _, id := range task.Requirements {
			claimed[id] = true
		}
	}
	return claimed
}

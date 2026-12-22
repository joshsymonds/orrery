package kinds

import (
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/store"
)

// groupPeers returns the tasks that integrate together with task, in the order of tasks: the other tasks of its
// integration group, but no split one, whose descendants stand in its place. A task of no group has none.
func groupPeers(task store.ChangeTask, tasks []store.ChangeTask) []store.ChangeTask {
	if task.IntegrationGroup == 0 {
		return nil
	}
	var peers []store.ChangeTask
	for _, other := range tasks {
		if other.IntegrationGroup == task.IntegrationGroup &&
			other.Seq != task.Seq && other.Status != store.TaskSplit {
			peers = append(peers, other)
		}
	}
	return peers
}

// A stranded contribution has a path back into a candidate while a peer
// builds or waits for a batch. A terminal peer still needs planning.
func awaitsGroupCorrection(task store.ChangeTask, tasks []store.ChangeTask) bool {
	pending := false
	for _, peer := range groupPeers(task, tasks) {
		switch peer.Status {
		case taskGap, taskFailed:
			return false
		case taskOpen:
			pending = true
		case taskDone:
			pending = pending || peer.Batch == ""
		}
	}
	return pending
}

// GroupBlockers returns the peers that keep the done work of task from integrating in the run at path, "" for a run
// not started yet. A peer blocks until it is done and its current work is unclaimed, claimed by that run, or composed
// by an integrate run that has ended: such work landed, is on the epic's candidate, or is composed again with the batch
// (interpret.strandedTasks). A task of no group has no blocker.
func GroupBlockers(task store.ChangeTask, rows Rows, path string) []store.ChangeTask {
	return slices.DeleteFunc(groupPeers(task, rows.Epic.Tasks), func(peer store.ChangeTask) bool {
		return peer.Status == taskDone &&
			(peer.Batch == "" || peer.Batch == path || previouslyComposed(peer, rows.Runs))
	})
}

// A stranded peer can be selected for recomposition. Its old batch alone
// cannot prove that the new candidate includes that contribution.
func previouslyComposed(task store.ChangeTask, runs []store.NodeRun) bool {
	batch, ok := firstMatch(runs, func(run store.NodeRun) bool {
		return run.Kind == kindIntegrate && run.Path == task.Batch && run.State == runEnded
	})
	return ok && landedTask(task, []store.NodeRun{batch})
}

// groupLack is a task whose work a candidate holds, and a member of its integration group whose current work the
// candidate does not hold: a peer, or the task itself once it was sent back.
type groupLack struct {
	task, lacks store.ChangeTask
}

// InheritsCandidate reports whether this integration may include work
// from an earlier, failed batch. Only that work can be sent back while
// this batch holds its own claims.
func InheritsCandidate(run store.NodeRun, epic store.ChangeRow) bool {
	base := resultBase(run)
	return base != "" && base != epic.StoredBase
}

// candidateClaims indexes the actual ancestry, including earlier failed
// attempts below this batch. Only the newest claim of each task counts.
func candidateClaims(run store.NodeRun, rows Rows) map[int64]string {
	held := make(map[int64]string)
	for _, batch := range append([]store.NodeRun{run}, failedChain(run, rows)...) {
		composed, err := composedSeqs(batch.Result)
		if err != nil {
			continue
		}
		for _, seq := range composed {
			if _, seen := held[seq]; !seen {
				held[seq] = batch.Path
			}
		}
	}
	return held
}

// groupLacks returns the missing contributions of groups the candidate
// touches, and any withdrawn work it inherited from earlier batches.
func groupLacks(run store.NodeRun, rows Rows) []groupLack {
	if !InheritsCandidate(run, rows.Epic) && !slices.ContainsFunc(rows.Epic.Tasks, func(task store.ChangeTask) bool {
		return task.IntegrationGroup != 0
	}) {
		return nil
	}
	return missingClaims(run.Path, rows, candidateClaims(run, rows))
}

func missingClaims(path string, rows Rows, held map[int64]string) []groupLack {
	// Check each group once. A receipt from a different failed branch
	// cannot stand in for membership in this candidate or its landed base.
	var landed []store.NodeRun
	checked := make(map[int64]bool)
	var lacks []groupLack
	for _, task := range rows.Epic.Tasks {
		group := task.IntegrationGroup
		claim, here := held[task.Seq]
		if !here || checked[group] {
			continue
		}
		if group == 0 {
			if claim != path && (task.Batch != claim || task.Status != taskDone) {
				lacks = append(lacks, groupLack{task: task, lacks: task})
			}
			continue
		}
		checked[group] = true
		for _, member := range rows.Epic.Tasks {
			if member.IntegrationGroup != group || member.Status == store.TaskSplit {
				continue
			}
			if currentContribution(member, held, rows, &landed) {
				continue
			}
			lacks = append(lacks, groupLack{task: task, lacks: member})
		}
	}
	return lacks
}

func currentContribution(member store.ChangeTask, held map[int64]string, rows Rows, landed *[]store.NodeRun) bool {
	if member.Status != taskDone || member.Batch == "" {
		return false
	}
	if held[member.Seq] == member.Batch {
		return true
	}
	if *landed == nil {
		*landed = landedRuns(rows)
	}
	return landedTask(member, *landed)
}

// IncompleteGroups returns why the candidate of run, an integrate run, may not advance or be built on: a line for each
// member of an integration group that it lacks while it holds other work of the group. It returns none for a candidate
// that holds each of its groups whole.
func IncompleteGroups(run store.NodeRun, rows Rows) []string {
	return lackLines(groupLacks(run, rows), run)
}

func lackLines(lacks []groupLack, run store.NodeRun) []string {
	lines := make([]string, 0, len(lacks))
	for _, lack := range lacks {
		why := memberState(lack.lacks)
		if lack.lacks.Batch == run.Path {
			why = "which this batch left out"
		}
		if lack.task.Seq == lack.lacks.Seq {
			lines = append(lines, fmt.Sprintf("the candidate holds earlier work of T%d, %s", lack.task.Seq, why))
			continue
		}
		lines = append(lines, fmt.Sprintf(
			"T%d integrates only together with T%d, %s", lack.task.Seq, lack.lacks.Seq, why))
	}
	return lines
}

// memberState returns how a member of an integration group that no batch carries stands, as a clause.
func memberState(member store.ChangeTask) string {
	switch member.Status {
	case taskOpen:
		return "which is open"
	case taskFailed:
		return "which failed"
	case taskGap:
		return "which ended as a gap"
	}
	return "whose current work no batch holds"
}

// WaitingGroups returns, for a plan with no open task, a line for each done task whose work has not landed and cannot
// integrate, naming the peers of its integration group it waits for. Such a wait ends only by a planner's action.
func WaitingGroups(rows Rows) []string {
	landed := landedRuns(rows)
	var lines []string
	for _, task := range rows.Epic.Tasks {
		if task.Status != taskDone || task.IntegrationGroup == 0 || landedTask(task, landed) {
			continue
		}
		for _, peer := range GroupBlockers(task, rows, "") {
			lines = append(lines, fmt.Sprintf("T%d waits to integrate together with T%d, %s", task.Seq, peer.Seq,
				memberState(peer)))
		}
	}
	return lines
}

// ungrouped returns 0 when the task seq has an integration group, and 1 when it has none.
func ungrouped(seq int64, tasks []store.ChangeTask) int {
	if slices.ContainsFunc(tasks, func(task store.ChangeTask) bool {
		return task.Seq == seq && task.IntegrationGroup != 0
	}) {
		return 0
	}
	return 1
}

// settledLacks returns the lacks of run's candidate that its task integrator rounds can no longer fill: every one but
// a member left out for a merge conflict whose rounds have not ended.
func settledLacks(run store.NodeRun, rows Rows, result integrateResult) []groupLack {
	return slices.DeleteFunc(groupLacks(run, rows), func(lack groupLack) bool {
		return slices.ContainsFunc(result.LeftOut, func(left leftOutTask) bool {
			return left.Task == lack.lacks.Seq && len(left.Conflicts) > 0 && !walkRounds(run, rows, left.Task).ended
		})
	})
}

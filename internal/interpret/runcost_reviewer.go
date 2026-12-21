package interpret

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The model, tools and limit the cost reviewer runs under: sonnet, with Read and Bash, and the default limit of a reviewer in
// seconds.
const (
	costReviewerModel = "claude-sonnet-5-6[1m]"
	costReviewerLimit = 1800
)

// costTask is a task a slowdown names: its title and its files as the review lists them.
type costTask struct {
	title string
}

// reviewersWithCost returns the reviewers a review runs: own, the epic's enabled epic-stage reviewers in their order, and then
// the cost reviewer with verify off, when the review stored slowdowns that decode to at least one. A review with none has no
// cost reviewer, so own is returned as it is.
func reviewersWithCost(own []kinds.Reviewer, review store.Review) ([]kinds.Reviewer, error) {
	listed, err := runcost.Decode(review.Slowdowns)
	if err != nil {
		return nil, fmt.Errorf("slowdowns of the review: %w", err)
	}
	if len(listed) == 0 {
		return own, nil
	}
	return append(slices.Clone(own), kinds.Reviewer{Name: runcost.ReviewerName, Verify: false}), nil
}

// costReviewerStart returns the read-only step of the cost reviewer for epic at revision, over the change from the epic's base.
// Its gate holds one must_not per slowdown that slowdownsAt lists at revision, and its prompt is the epic's review prompt, the
// epic's intent, then one block per slowdown (costPrompt). A revision that lists no slowdown is an error, since the reviewer
// would have no must_not to hold.
func (r *Runner) costReviewerStart(
	ctx context.Context, epic store.ChangeRow, revision string,
) (enginehost.StepStart, error) {
	slowdowns, err := r.slowdownsAt(ctx, epic, revision)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("slowdowns of epic %s at %s: %w", epic.ID, revision, err)
	}
	if len(slowdowns) == 0 {
		return enginehost.StepStart{}, fmt.Errorf(
			"%w: epic %s lists no slowdown at %s for the cost reviewer", errMissingReviewInput, epic.ID, revision)
	}
	prompt := costPrompt(epic, revision, slowdowns)
	rev := costReviewer(slowdowns)
	agents, err := rev.Agents()
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("review %s: %w", runcost.ReviewerName, err)
	}
	gate := rev.Gate()
	return enginehost.StepStart{
		ReadOnly:  true,
		Workspace: epic.Repository,
		Revision:  revision,
		AgentGate: &gate,
		Agents:    agents,
		Prompt:    prompt,
		Epic:      epic.ID,
		Role:      "run-cost-reviewer",
		Purpose:   fmt.Sprintf("Review %s as %s.", build.Slug(epic.ID), runcost.ReviewerName),
	}, nil
}

// costReviewer returns the cost reviewer for slowdowns: an enabled epic-stage reviewer that runs the cost role on the model and
// tools costReviewerModel and the tools name, whose must_nots are one per slowdown (costMustNot), and which verifies nothing.
func costReviewer(slowdowns []runcost.Slowdown) reviewers.Reviewer {
	mustNots := make([]string, 0, len(slowdowns))
	for _, slowdown := range slowdowns {
		mustNots = append(mustNots, costMustNot(slowdown))
	}
	return reviewers.Reviewer{
		Name:    runcost.ReviewerName,
		Enabled: true,
		Stage:   []string{reviewers.StageEpic},
		MustNot: mustNots,
		Prompt:  runcost.Role,
		Model:   costReviewerModel,
		Tools:   []string{"Read", "Bash"},
		Limit:   costReviewerLimit,
	}
}

// costMustNot is the must_not a slowdown adds: its seconds added and what it measures, which is the gate, or else
// the test, its package and the gate that ran it, each gate with the command and machine of its run (costGateRun).
func costMustNot(slowdown runcost.Slowdown) string {
	seconds, gate := costSeconds(slowdown.Added), costGateRun(slowdown)
	if slowdown.Test == "" {
		return fmt.Sprintf("The %s s that %s adds over its history are not justified.", seconds, gate)
	}
	return fmt.Sprintf("The %s s that %s in %s, run by %s, adds over its history are not justified.",
		seconds, slowdown.Test, slowdown.Package, gate)
}

// costGateRun names a slowdown's gate with the command and machine of its run: the gate, then its argv as shell
// words in backticks, then the machine it ran on, as `<gate> (`<command>` on <machine>)`.
func costGateRun(slowdown runcost.Slowdown) string {
	return fmt.Sprintf("%s (`%s` on %s)", slowdown.Gate, costShellWords(slowdown.Argv), slowdown.Machine)
}

// costPrompt renders the prompt of the cost reviewer at revision: the epic's review prompt, the epic's intent, one block
// per slowdown (costBlock), then the tasks the blocks name, each listed once by its number and title, and the line that
// points to each task's files and the diff command over them (costTasksPointer). It holds no diff and no file list: the
// reviewer reads the files and runs the diff commands it needs.
func costPrompt(epic store.ChangeRow, revision string, slowdowns []runcost.Slowdown) string {
	var intent []string
	if epic.Intent != "" {
		intent = []string{epic.Intent}
	}
	lines := slices.Concat(
		[]string{epicStageReviewPrompt(epic, epic.Base, revision), "", "The contract's intent:"},
		epicStageBullets(intent),
		[]string{"", "Slowdowns to judge:"},
	)
	for i, slowdown := range slowdowns {
		lines = append(lines, "")
		lines = append(lines, costBlock(i+1, len(slowdowns), slowdown)...)
	}
	tasks := costTasks(epic, slowdowns)
	lines = append(lines, "", "Tasks:")
	if len(tasks) == 0 {
		lines = append(lines, "- none")
	}
	for _, seq := range slices.Sorted(maps.Keys(tasks)) {
		lines = append(lines, fmt.Sprintf("- task %d %q", seq, tasks[seq].title))
	}
	if len(tasks) > 0 {
		lines = append(lines, costTasksPointer(epic.ID, epic.Base, revision))
	}
	return strings.Join(lines, "\n")
}

// costTasksPointer returns the line after the cost prompt's tasks: where each task's files are read, the change_get tool
// through the shell, and the command that prints its change from base to revision over them.
func costTasksPointer(epic, base, revision string) string {
	return fmt.Sprintf(
		"Each task's files: `orrery tool change_get` with {\"id\":%q,\"part\":\"task\",\"task\":\"T<n>\"} on "+
			"stdin. Its change: `git diff %s %s -- <its files>`.",
		epic,
		base,
		revision,
	)
}

// costTasks returns each task the slowdowns name, by seq, with its title. A task named by several slowdowns is one
// entry.
func costTasks(epic store.ChangeRow, slowdowns []runcost.Slowdown) map[int64]costTask {
	titles := make(map[int64]string, len(epic.Tasks))
	for _, task := range epic.Tasks {
		titles[task.Seq] = task.Title
	}
	tasks := make(map[int64]costTask)
	for _, slowdown := range slowdowns {
		for _, seq := range slowdown.Tasks {
			tasks[seq] = costTask{title: titles[seq]}
		}
	}
	return tasks
}

// costHistoryShown is how many of a slowdown's history samples its block gives, newest first. The mean and deviation,
// and the history's mean load, cover every sample.
const costHistoryShown = runcost.MinHistory

// costBlock returns the lines of one slowdown's block, the number-th of total: its gate and test, the candidate's
// sample, the newest costHistoryShown history samples, newest first, and, when there are more, how many and the mean
// load of them all, then the mean and deviation, whether it is new, the seconds added, the gate's total added, the base
// run, and the numbers of the tasks that touch it.
func costBlock(number, total int, slowdown runcost.Slowdown) []string {
	history := slowdown.History
	label := "History, newest first:"
	if len(history) > costHistoryShown {
		label = fmt.Sprintf("History, newest %d of %d (the mean, the deviation and the mean load cover all %d):",
			costHistoryShown, len(history), len(history))
	}
	lines := []string{
		costHeader(number, total, slowdown),
		"Candidate " + costSampleText(slowdown.Candidate),
		label,
	}
	if len(history) == 0 {
		lines = append(lines, "- none")
	}
	for _, sample := range history[:min(len(history), costHistoryShown)] {
		lines = append(lines, "- "+costSampleText(sample))
	}
	if len(history) > costHistoryShown {
		lines = append(lines, "History mean load: "+costMeanLoad(history))
	}
	lines = append(lines,
		fmt.Sprintf("Mean %s s, deviation %s s, new: %s",
			costSeconds(slowdown.Mean), costSeconds(slowdown.Deviation), costYesNo(slowdown.New)),
		fmt.Sprintf("Seconds added: %s s.", costSeconds(slowdown.Added)),
		fmt.Sprintf("Gate total added: %s s.", costSeconds(slowdown.GateAdded)),
		costBaseLine(slowdown.Base),
		"Tasks that touch it: "+costTaskNumbers(slowdown.Tasks),
	)
	return lines
}

// costNone is what a block gives for a list of tasks that is empty.
const costNone = "none"

// costTaskNumbers returns the numbers of the tasks a slowdown names, in ascending order, separated by commas, or
// costNone.
func costTaskNumbers(seqs []int64) string {
	if len(seqs) == 0 {
		return costNone
	}
	numbers := make([]string, 0, len(seqs))
	for _, seq := range slices.Sorted(slices.Values(seqs)) {
		numbers = append(numbers, strconv.FormatInt(seq, 10))
	}
	return strings.Join(numbers, ", ")
}

// costHeader names a slowdown's block: the gate for its own run, or else the test, its package and the gate that ran
// it, each gate with the command and machine of its run (costGateRun).
func costHeader(number, total int, slowdown runcost.Slowdown) string {
	if slowdown.Test == "" {
		return fmt.Sprintf("Slowdown %d of %d: the gate %s", number, total, costGateRun(slowdown))
	}
	return fmt.Sprintf("Slowdown %d of %d: the test %s in %s, run by gate %s",
		number, total, slowdown.Test, slowdown.Package, costGateRun(slowdown))
}

// costMeanLoad returns the mean load of the samples that recorded one, with how many did, or that none was recorded.
func costMeanLoad(samples []runcost.Sample) string {
	var sum float64
	var recorded int
	for _, sample := range samples {
		if sample.Load != nil {
			sum += *sample.Load
			recorded++
		}
	}
	if recorded == 0 {
		return "load not recorded"
	}
	return fmt.Sprintf("%s over the %d runs that recorded one", strconv.FormatFloat(sum/float64(recorded), 'f', 2, 64),
		recorded)
}

// costShellSafe holds the characters a shell word may hold unquoted.
const costShellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-/:=,+@%"

// costShellWords renders words as shell words joined by spaces: a word of only safe characters stands as it is, and any
// other word, one that is empty or holds a space or a shell character, is single-quoted, with each single quote in it
// closed, escaped and reopened.
func costShellWords(words []string) string {
	shell := make([]string, 0, len(words))
	for _, word := range words {
		if costShellPlain(word) {
			shell = append(shell, word)
			continue
		}
		shell = append(shell, "'"+strings.ReplaceAll(word, "'", `'\''`)+"'")
	}
	return strings.Join(shell, " ")
}

// costShellPlain reports whether word is not empty and holds only costShellSafe characters.
func costShellPlain(word string) bool {
	return word != "" && !strings.ContainsFunc(word, func(r rune) bool {
		return !strings.ContainsRune(costShellSafe, r)
	})
}

// costBaseLine returns the line that gives a slowdown's base run, or that it has none.
func costBaseLine(base *runcost.Sample) string {
	if base == nil {
		return "Base: no base run"
	}
	return "Base " + costSampleText(*base)
}

// costSampleText returns a sample as a block gives it: its run, its seconds and the load it ran under.
func costSampleText(sample runcost.Sample) string {
	return fmt.Sprintf("run %d: %s s, %s", sample.Run, costSeconds(sample.Duration), costLoad(sample.Load))
}

// costSeconds returns a duration in seconds to one decimal place.
func costSeconds(duration time.Duration) string {
	return strconv.FormatFloat(duration.Seconds(), 'f', 1, 64)
}

// costLoad returns the load a sample ran under, or that none was recorded.
func costLoad(load *float64) string {
	if load == nil {
		return "load not recorded"
	}
	return "load " + strconv.FormatFloat(*load, 'f', 2, 64)
}

// costYesNo returns yes for a set flag and no for an unset one.
func costYesNo(flag bool) string {
	if flag {
		return "yes"
	}
	return "no"
}

package interpret

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The model, tools and limit the cost reviewer runs under: sonnet, with Read and Bash, and the default limit of a reviewer in
// seconds.
const (
	costReviewerModel = "sonnet"
	costReviewerLimit = 1800
)

// costTask is a task a slowdown names: its title, its files as the review lists them, and the `git diff --stat` of those files
// from the epic's base to the revision, which is "" when it changes none of them.
type costTask struct {
	title string
	files []string
	stat  string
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
	ctx context.Context, epic store.EpicRow, revision string,
) (enginehost.StepStart, error) {
	slowdowns, err := r.slowdownsAt(ctx, epic, revision)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("slowdowns of epic %s at %s: %w", epic.ID, revision, err)
	}
	if len(slowdowns) == 0 {
		return enginehost.StepStart{}, fmt.Errorf(
			"epic %s lists no slowdown at %s for the cost reviewer", epic.ID, revision)
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	prompt, err := costPrompt(ctx, host, epic, revision, slowdowns)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("prompt of the cost reviewer of epic %s: %w", epic.ID, err)
	}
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

// costMustNot is the must_not a slowdown adds: its seconds added and what it measures, which is the gate, or the test and its
// package.
func costMustNot(slowdown runcost.Slowdown) string {
	return fmt.Sprintf("The %s s that %s adds over its history are not justified.",
		costSeconds(slowdown.Added), costName(slowdown))
}

// costName names what a slowdown measures: its gate for a gate's own run, or else its test in its package.
func costName(slowdown runcost.Slowdown) string {
	if slowdown.Test == "" {
		return slowdown.Gate
	}
	return slowdown.Test + " in " + slowdown.Package
}

// costPrompt renders the prompt of the cost reviewer at revision: the epic's review prompt, the epic's intent, one block per
// slowdown (costBlock), and then each task the blocks name, once, with the stat of its files read through host (costTasks,
// costTaskSection). A block names its tasks and the reviewer reads the diffs it needs, so the prompt grows with the slowdowns
// and the files the tasks change, not with the size of their diffs times the slowdowns that name them.
func costPrompt(
	ctx context.Context, host hostexec.Host, epic store.EpicRow, revision string, slowdowns []runcost.Slowdown,
) (string, error) {
	tasks, err := costTasks(ctx, host, epic, revision, slowdowns)
	if err != nil {
		return "", err
	}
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
		lines = append(lines, costBlock(i+1, len(slowdowns), slowdown, tasks)...)
	}
	lines = append(lines, costTaskSection(epic.Base, revision, slowdowns, tasks)...)
	return strings.Join(lines, "\n"), nil
}

// costTaskSection returns the section that gives each task the slowdowns name, once, in the order the blocks first name it:
// its title, its files and the stat of its change over them from base to revision, or that it changes none of them, after a
// line that says how to read a task's diff. It returns nil when no block names a task.
func costTaskSection(base, revision string, slowdowns []runcost.Slowdown, tasks map[int64]costTask) []string {
	var seqs []int64
	seen := make(map[int64]bool, len(tasks))
	for _, slowdown := range slowdowns {
		for _, seq := range slowdown.Tasks {
			if !seen[seq] {
				seen[seq] = true
				seqs = append(seqs, seq)
			}
		}
	}
	if len(seqs) == 0 {
		return nil
	}
	lines := []string{
		"",
		fmt.Sprintf("The tasks the slowdowns name, each once, with the files it changed from %s to %s. "+
			"Read the diff of a task's files with `git diff %s %s -- <file>...`.", base, revision, base, revision),
	}
	for _, seq := range seqs {
		lines = append(lines, costTaskLines(seq, tasks[seq])...)
	}
	return lines
}

// costTasks returns each task the slowdowns name, by seq, with its title, its files and the stat of its change over those files
// from epic's base to revision (costTaskStat). A task is read once, however many slowdowns name it.
func costTasks(
	ctx context.Context, host hostexec.Host, epic store.EpicRow, revision string, slowdowns []runcost.Slowdown,
) (map[int64]costTask, error) {
	titles := make(map[int64]string, len(epic.Tasks))
	for _, task := range epic.Tasks {
		titles[task.Seq] = task.Title
	}
	files := make(map[int64][]string, len(epic.Tasks))
	for _, task := range runCostTasks(epic.Tasks) {
		files[task.Seq] = task.Files
	}
	tasks := make(map[int64]costTask)
	for _, slowdown := range slowdowns {
		for _, seq := range slowdown.Tasks {
			if _, read := tasks[seq]; read {
				continue
			}
			stat, err := costTaskStat(ctx, host, epic.Repository, epic.Base, revision, files[seq])
			if err != nil {
				return nil, fmt.Errorf("diff stat of task %d: %w", seq, err)
			}
			tasks[seq] = costTask{title: titles[seq], files: files[seq], stat: stat}
		}
	}
	return tasks, nil
}

// costStatWidth is the width `git diff --stat` is given, wide enough that it never shortens a path.
const costStatWidth = "--stat=4096,4096"

// costTaskStat returns the `git diff --stat` of files from base to revision in repo on host: one line per changed file and a
// summary line. It returns "" when files is empty, since a diff with no paths would be the whole change, which is not the
// task's, and "" when the task changed none of them.
func costTaskStat(
	ctx context.Context, host hostexec.Host, repo, base, revision string, files []string,
) (string, error) {
	if len(files) == 0 {
		return "", nil
	}
	args := append([]string{"--literal-pathspecs", "diff", costStatWidth, base, revision, "--"}, files...)
	out, err := gitOutput(ctx, host, repo, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\n"), nil
}

// costBlock returns the lines of one slowdown's block, the number-th of total: its gate and test, the candidate's sample, each
// history sample newest first, the mean and deviation, whether it is new, the seconds added, the gate's total added, the base
// run, and the tasks that touch it, by number and title. The tasks' files and changes are given once, after the blocks
// (costTaskSection).
func costBlock(number, total int, slowdown runcost.Slowdown, tasks map[int64]costTask) []string {
	lines := []string{
		costHeader(number, total, slowdown),
		"Candidate " + costSampleText(slowdown.Candidate),
		"History, newest first:",
	}
	if len(slowdown.History) == 0 {
		lines = append(lines, "- none")
	}
	for _, sample := range slowdown.History {
		lines = append(lines, "- "+costSampleText(sample))
	}
	lines = append(lines,
		fmt.Sprintf("Mean %s s, deviation %s s, new: %s",
			costSeconds(slowdown.Mean), costSeconds(slowdown.Deviation), costYesNo(slowdown.New)),
		fmt.Sprintf("Seconds added: %s s.", costSeconds(slowdown.Added)),
		fmt.Sprintf("Gate total added: %s s.", costSeconds(slowdown.GateAdded)),
		costBaseLine(slowdown.Base),
		"Tasks that touch it:",
	)
	if len(slowdown.Tasks) == 0 {
		lines = append(lines, "- none")
	}
	for _, seq := range slowdown.Tasks {
		lines = append(lines, fmt.Sprintf("- task %d %q", seq, tasks[seq].title))
	}
	return lines
}

// costHeader names a slowdown's block: the gate for its own run, or else the test, its package and the gate that ran it.
func costHeader(number, total int, slowdown runcost.Slowdown) string {
	if slowdown.Test == "" {
		return fmt.Sprintf("Slowdown %d of %d: the gate %s", number, total, slowdown.Gate)
	}
	return fmt.Sprintf("Slowdown %d of %d: the test %s in %s, run by gate %s",
		number, total, slowdown.Test, slowdown.Package, slowdown.Gate)
}

// costTaskLines returns the lines that give a task in the task section: its title and files, then the stat of its change over
// them, each line indented, or that it changes none of them.
func costTaskLines(seq int64, task costTask) []string {
	over := "no files"
	if len(task.files) > 0 {
		over = strings.Join(task.files, ", ")
	}
	lines := []string{fmt.Sprintf("- task %d %q, over %s:", seq, task.title, over)}
	if task.stat == "" {
		return append(lines, "  no change in its files")
	}
	for line := range strings.Lines(task.stat) {
		lines = append(lines, "  "+strings.TrimSpace(line))
	}
	return lines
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

package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// judgeLoopKind is the kind a judge verdict is stored with.
const judgeLoopKind = "judge"

// The actions a judge verdict is stored with. A met or second unmet verdict ends the step; a first unmet verdict sends it
// back once.
const (
	judgeLoopActionNone     = "none"
	judgeLoopActionContinue = "continue"
	judgeLoopActionEnd      = "end"
)

// judgeLoopEndGoalUnmet is the end a second unmet verdict stores. The step's return is kept.
const judgeLoopEndGoalUnmet = "goal_unmet"

// judgeLoopContinueText is the message an unmet verdict sends the session back with, naming the judge's reason, then
// what ends the step: judgeLoopContinueWriting for a writing step, judgeLoopContinueReadOnly for a read-only one.
const (
	judgeLoopContinueText     = "A judge found that your return does not meet the task: %s\nReturn again with a result that meets it."
	judgeLoopContinueWriting  = " A later return the judge finds unmet with no change to a file since one it found unmet ends the step."
	judgeLoopContinueReadOnly = " A later return the judge finds unmet ends the step."
)

// judgeReturn judges a done return whose checks all passed and stores the verdict. The step's judge bar is read first
// (barLines): lines it gives are an unmet verdict whose reason is those lines joined, with no call, since facts the
// engine holds show the work is not done, so the judge never reaches met while they stand. With no lines, a nil haiku
// makes no call and ends done. The loop is stored in judge before the judge is called. A met verdict ends done. An
// unmet verdict is compared, by the tree its return's commit holds (judgedTree), with every done return the judge found
// unmet before: one on a tree it found unmet before is no progress and ends goal_unmet with the return kept, and one on
// a new tree sends the session back with its reason, its tree added to the loop's judged trees, and the loop stored in
// turn before that Continue is sent. A read-only step's tree is empty, so its second unmet verdict ends it. A failed
// call, a reply that does not parse, a diff stat that cannot be read or a judge bar that cannot be read stores its
// error with no verdict and ends done. It reports whether the run goes on.
func (r *stepRun) judgeReturn(ctx context.Context, round int, value json.RawMessage, commit, status string,
	checks []store.StepCheck) bool {
	bar, barErr := r.barLines(ctx)
	if r.haiku == nil && len(bar) == 0 && barErr == nil {
		r.finish(ctx, stepLoopEndDone, status, "")
		return false
	}
	if !r.enterJudge(ctx) {
		return false
	}
	verdict := store.StepVerdict{Kind: judgeLoopKind, Round: round, Action: judgeLoopActionNone}
	var (
		met    bool
		reason string
		err    = barErr
	)
	switch {
	case barErr != nil:
	case len(bar) > 0:
		reason = strings.Join(bar, "\n")
	default:
		met, reason, err = r.judgeCall(ctx, value, commit, checks)
	}
	if err != nil {
		verdict.Error = err.Error()
		if !r.judgeRecord(ctx, verdict) {
			return false
		}
		r.finish(ctx, stepLoopEndDone, status, "")
		return false
	}
	verdict.Detail = reason
	if met {
		verdict.Verdict = stepJudgeVerdictMet
		verdict.Action = judgeLoopActionEnd
		if !r.judgeRecord(ctx, verdict) {
			return false
		}
		r.finish(ctx, stepLoopEndDone, status, "")
		return false
	}
	verdict.Verdict = stepJudgeVerdictUnmet
	tree := r.judgedTree(ctx, commit, round)
	if slices.Contains(r.judged, tree) {
		verdict.Action = judgeLoopActionEnd
		if !r.judgeRecord(ctx, verdict) {
			return false
		}
		r.finish(ctx, judgeLoopEndGoalUnmet, "", reason)
		return false
	}
	r.judged = append(r.judged, tree)
	r.judgedCommit = commit
	verdict.Action = judgeLoopActionContinue
	if !r.judgeRecord(ctx, verdict) {
		return false
	}
	text := fmt.Sprintf(judgeLoopContinueText, reason) + judgeLoopContinueReadOnly
	if r.writing {
		text = fmt.Sprintf(judgeLoopContinueText, reason) + judgeLoopContinueWriting
	}
	return r.continueWith(ctx, StepPrompt{Text: text, Sender: store.PromptSenderEngine, Round: round})
}

// barLines returns the lines of the step's judge bar, which keep its judge from a met verdict, or none when it has no
// bar. A bar that cannot be read is an error.
func (r *stepRun) barLines(ctx context.Context) ([]string, error) {
	if r.judgeBar == nil {
		return nil, nil
	}
	lines, err := r.judgeBar(ctx)
	if err != nil {
		return nil, fmt.Errorf("judge bar of step %s: %w", r.id, err)
	}
	return lines, nil
}

// judgedTree returns what an unmet verdict on the done return of round, naming commit, is compared by: for a writing
// step the tree commit holds, so a commit that changes no file is no change, and for a read-only step "", since it
// changes no file. A tree that cannot be read is `unread at round <round>`, which no other round matches, so a failed
// read is never taken for a repeat.
func (r *stepRun) judgedTree(ctx context.Context, commit string, round int) string {
	if !r.writing {
		return ""
	}
	tree, err := stepGit(ctx, r.host, r.dir, "rev-parse", "--verify", "--end-of-options", commit+"^{tree}")
	if err != nil {
		r.logger.ErrorContext(ctx, "read judged tree of step", "step", r.id, "err", err)
		return fmt.Sprintf("unread at round %d", round)
	}
	return tree
}

// enterJudge moves the loop into judge and stores it before the judge is called. It reports whether the run goes on.
func (r *stepRun) enterJudge(ctx context.Context) bool {
	r.setStage(store.StepStageJudge)
	if err := r.writer.Commit(ctx, r.id, r.loopState()); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record judge of step %s: %v", r.id, err))
		return false
	}
	return true
}

// judgeCall asks the judge about a done return. A writing step's input carries the diff stat from start to commit and
// the gate check's stdout and stderr tails from checks, and a read-only step's input carries the return alone. It
// returns the verdict and its reason, or an error when the diff stat, the call or the reply fails.
func (r *stepRun) judgeCall(ctx context.Context, value json.RawMessage, commit string,
	checks []store.StepCheck) (met bool, reason string, err error) {
	var diffStat string
	if r.writing {
		diffStat, err = r.judgeDiffStat(ctx, commit)
		if err != nil {
			return false, "", fmt.Errorf("diff stat of step %s: %w", r.id, err)
		}
	}
	gateStdout, gateStderr := judgeGateTails(checks)
	input := stepJudgeInput(r.prompt, string(value), diffStat, gateStdout, gateStderr)
	raw, err := r.haiku.Call(ctx, stepJudgeSchema, input)
	if err != nil {
		return false, "", fmt.Errorf("judge call: %w", err)
	}
	return parseStepJudge(raw)
}

// judgeDiffStat returns git diff --stat from the step's start to commit in its directory, on its host.
func (r *stepRun) judgeDiffStat(ctx context.Context, commit string) (string, error) {
	from, err := stepGitResolve(ctx, r.host, r.dir, r.start)
	if err != nil {
		return "", err
	}
	to, err := stepGitResolve(ctx, r.host, r.dir, commit)
	if err != nil {
		return "", err
	}
	return stepGit(ctx, r.host, r.dir, "diff", "--stat", from, to)
}

// judgeGateTails returns the stdout and stderr tails of the gate check among checks, or empty when the round ran no gate.
func judgeGateTails(checks []store.StepCheck) (stdout, stderr string) {
	for _, c := range checks {
		if c.Name == stepLoopGateName {
			return c.Stdout, c.Stderr
		}
	}
	return "", ""
}

// judgeRecord stores verdict on the step and logs it. It reports whether the store succeeded. A failed store ends the
// step failed.
func (r *stepRun) judgeRecord(ctx context.Context, verdict store.StepVerdict) bool {
	r.logger.InfoContext(ctx, "step judge verdict", "step", r.id, "round", verdict.Round,
		"verdict", verdict.Verdict, "action", verdict.Action, "err", verdict.Error)
	if err := r.writer.Commit(ctx, r.id, store.StepWatch{ID: r.id, Verdict: verdict}); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record verdict of step %s: %v", r.id, err))
		return false
	}
	return true
}

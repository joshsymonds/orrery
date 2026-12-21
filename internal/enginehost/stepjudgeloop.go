package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// judgeLoopKind is the kind a judge verdict is stored with.
const judgeLoopKind = "judge"

// The actions a judge verdict is stored with. A met verdict ends the step, and so does an unmet verdict that is no
// progress since the unmet verdicts before it (see judgedBefore); any other unmet verdict sends the step back.
const (
	judgeLoopActionNone     = "none"
	judgeLoopActionContinue = "continue"
	judgeLoopActionEnd      = "end"
)

// judgeLoopEndGoalUnmet is the end an unmet verdict that is no progress stores. The step's return is kept.
const judgeLoopEndGoalUnmet = "goal_unmet"

// judgeLoopContinueText is the message an unmet verdict sends the session back with, naming the judge's reason, then
// what ends the step: judgeLoopContinueWriting for a writing step, judgeLoopContinueGatherer for an evidence gatherer,
// and judgeLoopContinueReadOnly for any other read-only one.
const (
	judgeLoopContinueText     = "A judge found that your return does not meet the task: %s\nReturn again with a result that meets it."
	judgeLoopContinueWriting  = " A later return the judge finds unmet with no change to a file since one it found unmet ends the step."
	judgeLoopContinueGatherer = " Your next return ends the step if the judge finds it unmet with nothing moved since this one: the same " +
		"briefs barred, or, with none barred, the same reason."
	judgeLoopContinueReadOnly = " A later return the judge finds unmet ends the step."
)

// judgeReturn judges a done return whose checks all passed and stores the verdict. The step's judge bar is read first
// (barLines): lines it gives are an unmet verdict whose reason is those lines joined, with no call, since facts the
// engine holds show the work is not done, so the judge never reaches met while they stand. The judge notes are read
// alongside it (noteLines), and they are only what the judge is told, so they never bar a verdict. With no lines, a nil
// haiku makes no call and ends done. The loop is stored in judge before the judge is called. A met verdict ends done.
// An unmet verdict is compared, by its key (judgedKey), with the done returns the judge found unmet before
// (judgedBefore): one that is no progress ends goal_unmet with the return kept, and any other sends the session back
// with its reason, its key added to the loop's judged keys, and the loop stored in turn before that Continue is sent. A
// failed call, a reply that does not parse, a diff stat that cannot be read or a judge bar or notes that cannot be read
// stores its error with no verdict and ends done. It reports whether the run goes on.
func (r *stepRun) judgeReturn(ctx context.Context, round int, value json.RawMessage, commit, status string,
	checks []store.StepCheck) bool {
	bar, barErr := r.barLines(ctx)
	notes, notesErr := r.noteLines(ctx)
	if r.haiku == nil && len(bar) == 0 && barErr == nil && notesErr == nil {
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
		err    = errors.Join(barErr, notesErr)
	)
	switch {
	case err != nil:
	case len(bar) > 0:
		reason = strings.Join(bar, "\n")
	default:
		met, reason, err = r.judgeCall(ctx, value, commit, checks, notes)
	}
	if errors.Is(err, store.ErrChangePaused) {
		r.finish(ctx, stepStoppedEnd, "", store.ChangePauseReason)
		return false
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
	return r.unmetReturn(ctx, verdict, commit)
}

func (r *stepRun) unmetReturn(ctx context.Context, verdict store.StepVerdict, commit string) bool {
	round, reason := verdict.Round, verdict.Detail
	verdict.Verdict = stepJudgeVerdictUnmet
	key := r.judgedKey(ctx, commit, round, reason)
	if r.judgedBefore(key) {
		verdict.Action = judgeLoopActionEnd
		if !r.judgeRecord(ctx, verdict) {
			return false
		}
		r.finish(ctx, judgeLoopEndGoalUnmet, "", reason)
		return false
	}
	r.judged = append(r.judged, key)
	r.judgedCommit = commit
	verdict.Action = judgeLoopActionContinue
	if !r.judgeRecord(ctx, verdict) {
		return false
	}
	return r.continueWith(ctx, StepPrompt{Text: r.unmetText(reason), Sender: store.PromptSenderEngine, Round: round})
}

// unmetText returns the text an unmet verdict with reason sends the session back with: the reason, then what ends the
// step, which differs for a writing step, a gatherer and any other read-only step (see judgedBefore).
func (r *stepRun) unmetText(reason string) string {
	text := fmt.Sprintf(judgeLoopContinueText, reason)
	switch {
	case r.writing:
		return text + judgeLoopContinueWriting
	case r.gathering():
		return text + judgeLoopContinueGatherer
	}
	return text + judgeLoopContinueReadOnly
}

// gathering reports whether the step is an evidence gatherer: a read-only step labeled with the gatherer's task.
func (r *stepRun) gathering() bool {
	return !r.writing && r.task == gathererTask
}

// judgedKey returns what an unmet verdict on the done return of round, naming commit and given reason, is compared by.
// A writing step's is the tree commit holds (judgedTree), so a commit that changes no file is no change. A gatherer
// changes no file, and its work is the captures the store holds, so its key is its reason's (judgedReasonKey): a judge
// bar's reason names each brief it bars by id with the brief's fixed fields, so two barred verdicts have one key
// exactly when they bar the same briefs, and with no bar the reason is the Haiku judge's. Any other read-only step
// changes nothing the judge sees, so its key is "".
func (r *stepRun) judgedKey(ctx context.Context, commit string, round int, reason string) string {
	switch {
	case r.writing:
		return r.judgedTree(ctx, commit, round)
	case r.gathering():
		return judgedReasonKey(reason)
	}
	return ""
}

// judgedBefore reports whether an unmet verdict with key is no progress since the unmet verdicts the judge gave the step
// before. A gatherer's is compared with the last of them alone, so it ends only when nothing moved since its last
// judgement, however many it had: a bar that names another brief, or a Haiku reason that differs, sends it back. Any
// other step's is compared with each of them, so a writing step's return on a tree found unmet before ends it, and a
// read-only step's second unmet does.
func (r *stepRun) judgedBefore(key string) bool {
	if r.gathering() {
		return len(r.judged) > 0 && r.judged[len(r.judged)-1] == key
	}
	return slices.Contains(r.judged, key)
}

// judgedReasonKey returns the key of an unmet verdict's reason: `reason ` and the reason's sha256, so a long reason is
// stored in the loop's judged keys at a fixed size.
func judgedReasonKey(reason string) string {
	sum := sha256.Sum256([]byte(reason))
	return "reason " + hex.EncodeToString(sum[:])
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

// judgedTree returns the tree commit holds, which a writing step's unmet verdict on the done return of round is compared
// by. A tree that cannot be read is `unread at round <round>`, which no other round matches, so a failed read is never
// taken for a repeat.
func (r *stepRun) judgedTree(ctx context.Context, commit string, round int) string {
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

// noteLines returns the lines the judge is told of the step's captures, or none when it has no notes. Notes that cannot
// be read are an error.
func (r *stepRun) noteLines(ctx context.Context) ([]string, error) {
	if r.judgeNotes == nil {
		return nil, nil
	}
	lines, err := r.judgeNotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("judge notes of step %s: %w", r.id, err)
	}
	return lines, nil
}

// judgeCall asks the judge about a done return. A writing step's input carries the diff stat from start to commit and
// the gate check's stdout and stderr tails from checks, and a read-only step's input carries the return alone. Its
// notes are the lines of the step's captures the judge is told in a part of its own. It returns the verdict and its
// reason, or an error when the diff stat, the call or the reply fails.
func (r *stepRun) judgeCall(ctx context.Context, value json.RawMessage, commit string,
	checks []store.StepCheck, notes []string) (met bool, reason string, err error) {
	var diffStat string
	if r.writing {
		diffStat, err = r.judgeDiffStat(ctx, commit)
		if err != nil {
			return false, "", fmt.Errorf("diff stat of step %s: %w", r.id, err)
		}
	}
	gateStdout, gateStderr := judgeGateTails(checks)
	input := stepJudgeInput(withoutGuidance(r.prompt), string(value), diffStat, gateStdout, gateStderr, notes...)
	raw, err := r.haiku.Call(changeCall(ctx, r.store, r.epic, store.ExistingStep), stepJudgeSchema, input)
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

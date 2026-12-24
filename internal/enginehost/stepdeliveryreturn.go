package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// deliveryFormatKey is the repeat key of the round whose malformed return a delivery execution was asked to correct. It
// is stored with the rounds sent back, so the one correction is counted across a restart.
const deliveryFormatKey = "delivery-format"

// subtypeOutputRetries is the subtype of the error result Claude Code ends a turn with when the model never gave a
// return that matches the schema. It is a malformed return, not an interrupted turn.
const subtypeOutputRetries = "error_max_structured_output_retries"

// deliveryFormatCheck returns the check of round for a turn of a delivery execution that ended with no valid return
// because of its format, and whether it is one. A turn that ended in any other error was interrupted.
func deliveryFormatCheck(round int, ended session.TurnEnded, schemaErr error) (store.StepCheck, bool) {
	exhausted := ended.Subtype == subtypeOutputRetries
	if schemaErr == nil || (ended.IsError && len(ended.StructuredOutput) == 0 && !exhausted) {
		return store.StepCheck{}, false
	}
	check := stepLoopSchemaRecord(round, schemaErr)
	if exhausted && ended.Error != "" {
		check.Detail += ": " + ended.Error
	}
	return check, true
}

// deliveryResult returns what a delivery execution stores as the result of a turn's end: its structured return as the
// model gave it, or the turn's text when it gave none.
func deliveryResult(ended session.TurnEnded) string {
	if len(ended.StructuredOutput) > 0 {
		return string(ended.StructuredOutput)
	}
	return ended.Result
}

// deliveryWorkChecks returns the checks of a writing delivery execution's valid return, whatever its status: the commit
// HEAD holds, that it descends from the start, whether the worktree is clean, and that every changed path is owned,
// committed or not. A HEAD that is still the start passes, since a return need not add a commit.
func (r *stepRun) deliveryWorkChecks(ctx context.Context) []stepCheck {
	return []stepCheck{
		stepGitHeadCheck(ctx, r.host, r.dir, "HEAD"),
		stepGitAncestryCheck(ctx, r.host, r.dir, r.start),
		stepGitCleanCheck(ctx, r.host, r.dir),
		deliveryOwnedCheck(ctx, r.host, r.dir, r.start, r.owned),
	}
}

// deliveryOwnedCheck passes when every path that differs from start is owned (see ownedPaths), in a commit up to HEAD,
// in the index, in the working tree or as an untracked file that git does not ignore. A two-field return cannot declare
// another path.
func deliveryOwnedCheck(ctx context.Context, host hostexec.Host, dir, start string, owned []string) stepCheck {
	committed, err := stepGit(ctx, host, dir, "diff", "--name-only", "-z", "--no-renames", start, "HEAD")
	if err != nil {
		return stepCheck{Name: stepGitOwnedName, Detail: fmt.Sprintf("diff %s HEAD: %v", start, err)}
	}
	// The output is read untrimmed: a record opens with its two status columns, which may be spaces.
	status, err := host.Git(ctx, hostexec.GitCall{Dir: dir, Args: []string{
		"--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames",
	}})
	if err != nil {
		return stepCheck{Name: stepGitOwnedName, Detail: fmt.Sprintf("status: %v", err)}
	}
	changed := stepGitNULRecords(committed)
	for _, record := range stepGitNULRecords(string(status)) {
		if len(record) > len("XY ") {
			changed = append(changed, record[len("XY "):])
		}
	}
	slices.Sort(changed)
	isOwned := ownedPaths(owned)
	if slices.Contains(owned, ".") {
		isOwned = func(string) bool { return true }
	}
	outside := slices.DeleteFunc(slices.Compact(changed), isOwned)
	if len(outside) > 0 {
		return stepCheck{Name: stepGitOwnedName, Detail: stepGitListPaths("changed paths outside owned: ", outside)}
	}
	return stepCheck{Name: stepGitOwnedName, OK: true, Detail: "every changed path is owned"}
}

// settleDelivery settles the stored return of round, whose checks are checks, for a delivery execution. A malformed
// return is sent back once for its format (see correctDelivery), and a turn an error interrupted goes on as an ordinary
// step's does (see retry). Every valid return ends the execution with its status, and nothing is sent back: done or
// returned when its checks pass, and checks_failed when one that counts against status fails, with the failures as the
// reason. It reports whether the run goes on.
func (r *stepRun) settleDelivery(ctx context.Context, round int, checks []store.StepCheck, status string) bool {
	for _, check := range checks {
		switch {
		case check.OK:
		case check.Name == stepLoopTurnName:
			return r.retry(ctx, round, checks)
		case check.Name == stepLoopSchemaName:
			return r.correctDelivery(ctx, round, check.Detail)
		}
	}
	// Uncommitted work is no fault of a return that does not offer it as done. The failed check still records it.
	against := slices.DeleteFunc(slices.Clone(checks), func(check store.StepCheck) bool {
		return check.Name == stepGitCleanName && status != r.doneValue
	})
	if failures := stepLoopFailures(against); len(failures) > 0 {
		r.finish(ctx, stepLoopEndChecksFailed, status, strings.Join(failures, "; "))
		return false
	}
	r.endReturn(ctx, status)
	return false
}

// correctDelivery asks once for the malformed return of round again, naming what was wrong with it, detail, and its
// schema. A second malformed return ends the execution checks_failed with no status, whatever it got wrong. It reports
// whether the run goes on.
func (r *stepRun) correctDelivery(ctx context.Context, round int, detail string) bool {
	sent := slices.IndexFunc(r.failures, func(failure store.StepLoopFailure) bool {
		return failure.Key == deliveryFormatKey
	})
	if sent >= 0 {
		r.finish(ctx, stepLoopEndChecksFailed, "", fmt.Sprintf(
			"round %d gave no valid return after round %d was sent back for its format; schema: %s",
			round, r.failures[sent].Round, detail))
		return false
	}
	r.failures = append(r.failures, store.StepLoopFailure{Round: round, Key: deliveryFormatKey})
	return goesOn(r.continueStep(ctx, StepPrompt{
		Text: fmt.Sprintf("Your return could not be read: %s\nYour work is kept. Do not redo or extend it. "+
			"Give the same return again with only its format corrected, as one JSON object that matches this schema:\n%s\n"+
			"This is the only correction. Another return that does not match ends this execution without a status.",
			detail, r.schema),
		Sender: store.PromptSenderEngine, Round: round,
	}))
}

// resumeDelivery settles the stored latest return of row after a restart, as settleDelivery does.
func (r *stepRun) resumeDelivery(ctx context.Context, row store.StepRow) bool {
	if r.schema == "" {
		return r.settleDelivery(ctx, row.LoopRound, stepLoopRoundChecks(row.Checks, row.LoopRound), r.doneValue)
	}
	var head stepReturnHead
	// Only a return that passed its schema check has a status to read, and settleDelivery uses it for no other.
	if err := json.Unmarshal([]byte(row.Result), &head); err != nil {
		head = stepReturnHead{}
	}
	return r.settleDelivery(ctx, row.LoopRound, stepLoopRoundChecks(row.Checks, row.LoopRound), head.Status)
}

// clearDeliveryCheckout removes what an earlier start of the same execution left at wt on host when it stopped before its
// row was stored: the checkout, whole or half made, and repo's record of it. A fresh step id never meets one, but an
// execution id is started again. The caller holds the id and has seen no row under it. Anything else at wt, such as a
// file or a checkout of another repository, is left and refused.
func clearDeliveryCheckout(ctx context.Context, host hostexec.Host, repo, wt string) error {
	absent := stepPathAbsent(ctx, host, wt)
	listed, err := worktreeListing(ctx, host, repo)
	if err != nil {
		return err
	}
	recorded, err := isListed(ctx, host, wt, listed)
	if err != nil {
		return err
	}
	if absent && !recorded {
		return nil
	}
	if !absent {
		removed, removeErr := removeHalfMade(ctx, host, wt)
		if removeErr != nil {
			return removeErr
		}
		if removed && !recorded {
			return nil
		}
	}
	// git locks a worktree while it makes it, so an add that was cut off leaves the lock, which the second force passes.
	if _, err = stepGit(ctx, host, repo, "worktree", "remove", "--force", "--force", wt); err != nil {
		return fmt.Errorf("remove abandoned checkout %s: %w", wt, err)
	}
	return nil
}

// removeHalfMade removes the directory at wt on host when it holds no .git entry, which only an add cut off part way
// leaves, and reports whether it did. Anything at wt that is no directory is refused.
func removeHalfMade(ctx context.Context, host hostexec.Host, wt string) (bool, error) {
	info, err := host.Lstat(ctx, wt)
	if err != nil {
		return false, fmt.Errorf("inspect abandoned checkout %s: %w", wt, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return false, fmt.Errorf("%w: %s is not a checkout orrery made", ErrBadDelivery, wt)
	}
	if !stepPathAbsent(ctx, host, filepath.Join(wt, ".git")) {
		return false, nil
	}
	if err = host.RemoveAll(ctx, wt); err != nil {
		return false, fmt.Errorf("remove half-made checkout %s: %w", wt, err)
	}
	return true, nil
}

// conversationReturn preserves the Director's words. Only its typed actions
// make decisions. No format correction is owed for a conversational answer.
func (r *stepRun) conversationReturn(ctx context.Context, round int, ended session.TurnEnded) bool {
	check := store.StepCheck{Round: round, Name: stepLoopTurnName, OK: !ended.IsError}
	if ended.IsError {
		check.Detail = turnErrorText(ended)
	}
	ret := store.StepReturn{ID: r.id, Result: deliveryResult(ended), Checks: []store.StepCheck{check}}
	if moved, ok := r.checkoutMove(ctx, round); ok {
		ret.Checks = append(ret.Checks, moved)
	}
	if ctx.Err() != nil {
		return false
	}
	if err := r.commitReturn(ctx, round, ret); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record conversation: %v", err))
		return false
	}
	return r.settleDelivery(ctx, round, ret.Checks, r.doneValue)
}

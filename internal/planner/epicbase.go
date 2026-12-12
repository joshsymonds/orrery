package planner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// defaultFetchLimit is how long a fetch of origin's default branch may take before its turn keeps its epic's base, when
// Config names no positive FetchLimit.
const defaultFetchLimit = time.Minute

// notAncestorStatus is the exit status of `git merge-base --is-ancestor` when the first commit is not an ancestor of
// the second.
const notAncestorStatus = 1

// originRead is what a turn read of origin's default branch before its step starts: commit is the commit the branch
// names, or err is why it was not read. read is false when nothing was read, as when the runner has no OriginHead.
type originRead struct {
	commit string
	err    error
	read   bool
}

// moveEpicBase reads origin's default branch for the turn claimed for epic, under the fetch limit, before the turn starts
// its step, and returns what it read, which the turn's prompt counts the epic's base against (originLines). It then moves
// the base of an epic that has no task of any status and no branch: a fetch that failed or passed the limit keeps the
// base and tells the epic why, a default branch at the base leaves it as it is, and a default branch that does not
// contain the base keeps the base and tells the epic so. Otherwise the base and stored base move to origin's default
// branch in one write. An epic with a task or a branch keeps its base, and takes origin's default branch only by a take
// main. A nil OriginHead disables the read and the move. An error here is logged, and the turn goes on.
func (r *Runner) moveEpicBase(ctx context.Context, epic string) originRead {
	if r.originHead == nil {
		return originRead{}
	}
	row, err := r.store.Epic(ctx, epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read epic before its base moves", "epic", epic, "err", err)
		return originRead{}
	}
	origin := originRead{read: true}
	origin.commit, origin.err = r.boundedOriginHead(ctx, row.Repository)
	if len(row.Tasks) == 0 && row.Branch == "" {
		r.moveBaseTo(ctx, row, origin)
	}
	return origin
}

// moveBaseTo moves the base of row, an epic with no task and no branch, to the commit origin read, as moveEpicBase says.
func (r *Runner) moveBaseTo(ctx context.Context, row store.ChangeRow, origin originRead) {
	epic, base, commit := row.ID, row.Base, origin.commit
	if origin.err != nil {
		r.tellEpic(ctx, epic, fmt.Sprintf("base stays at %s: %v", base, origin.err))
		return
	}
	if commit == base {
		return
	}
	ancestor, err := isAncestorCommit(ctx, row.Repository, base, commit)
	if err != nil {
		r.logger.ErrorContext(ctx, "compare base of epic with origin's default branch",
			"epic", epic, "base", base, "commit", commit, "err", err)
		return
	}
	if !ancestor {
		r.tellEpic(ctx, epic, fmt.Sprintf("base stays at %s: origin's default branch %s does not contain the base %s",
			base, commit, base))
		return
	}
	moved, err := r.store.MoveEpicBase(ctx, epic, base, commit, r.now())
	if err != nil {
		r.logger.ErrorContext(ctx, "move base of epic to origin's default branch",
			"epic", epic, "base", base, "commit", commit, "err", err)
		return
	}
	if !moved {
		r.logger.InfoContext(ctx, "base of epic did not move: it changed since it was read",
			"epic", epic, "base", base, "commit", commit)
	}
}

// originLines returns the Origin section of the prompt of a turn of row, from origin, what the turn read of origin's
// default branch: how many commits the branch is past the epic's base, counted in the epic's repository, or that the
// branch was not read or the commits not counted, with why. Then, when taking is set, that a take main asked for has not
// ended. It returns no line when nothing was read and no take main is under way.
func originLines(ctx context.Context, row store.ChangeRow, origin originRead, taking bool) []string {
	var lines []string
	if origin.read {
		lines = append(lines, originPastLine(ctx, row, origin))
	}
	if taking {
		lines = append(lines, "A take main asked for has not ended: it starts once no batch is being integrated, "+
			"and its end is told to the epic.")
	}
	return lines
}

// originPastLine says how many commits origin's default branch, as origin read it, is past the base of row.
func originPastLine(ctx context.Context, row store.ChangeRow, origin originRead) string {
	if origin.err != nil {
		return fmt.Sprintf("How far origin's default branch is past the epic's base %s is not known: %v.", row.Base,
			origin.err)
	}
	count, err := commitsPast(ctx, row.Repository, row.Base, origin.commit)
	if err != nil {
		return fmt.Sprintf(
			"Origin's default branch is at %s. How far that is past the epic's base %s is not known: %v.",
			origin.commit, row.Base, err,
		)
	}
	noun := "commits"
	if count == 1 {
		noun = "commit"
	}
	return fmt.Sprintf("Origin's default branch is at %s, %d %s past the epic's base %s.", origin.commit, count, noun,
		row.Base)
}

// commitsPast returns how many commits commit holds that base does not, in repository.
func commitsPast(ctx context.Context, repository, base, commit string) (int, error) {
	cmd := exec.CommandContext(ctx, "git")
	cmd.Args = append(cmd.Args, "-C", repository, "rev-list", "--count", base+".."+commit)
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("count the commits of %s past %s: %w", commit, base, err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("count the commits of %s past %s: %w", commit, base, err)
	}
	return count, nil
}

// boundedOriginHead returns the commit origin's default branch names in repository, as OriginHead returns it under a
// context that the fetch limit bounds. A fetch that passes the bound returns an error saying so, whether or not
// OriginHead returned one; any other failure returns an error that names it.
func (r *Runner) boundedOriginHead(ctx context.Context, repository string) (string, error) {
	bound, cancel := context.WithTimeout(ctx, r.fetchLimit)
	defer cancel()
	commit, err := r.originHead(bound, repository)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(bound.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("the fetch of origin's default branch passed its time bound of %s", r.fetchLimit)
	}
	if err != nil {
		return "", fmt.Errorf("the fetch of origin's default branch failed: %w", err)
	}
	return commit, nil
}

// isAncestorCommit reports whether base is an ancestor of commit, or commit itself, in repository. A failure of git
// other than its not-an-ancestor status is an error.
func isAncestorCommit(ctx context.Context, repository, base, commit string) (bool, error) {
	cmd := exec.CommandContext(ctx, "git")
	cmd.Args = append(cmd.Args, "-C", repository, "merge-base", "--is-ancestor", base, commit)
	_, err := cmd.Output()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == notAncestorStatus {
		return false, nil
	}
	return false, fmt.Errorf("check that %s is an ancestor of %s: %w", base, commit, err)
}

// tellEpic adds text to epic as a tell for the owner. A tell the store refuses is logged.
func (r *Runner) tellEpic(ctx context.Context, epic, text string) {
	if err := r.store.TellEpic(ctx, epic, store.Tell{Text: text, Audience: store.TellOwner}, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "tell epic its base stays", "epic", epic, "err", err)
	}
}

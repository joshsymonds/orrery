package build

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// revParseMissing is the exit status of `git rev-parse --verify --quiet` for a name that does not resolve.
const revParseMissing = 1

// CreateBranch creates epic's branch at base in repo on host. The empty old value makes git refuse when the branch
// already exists, so an existing branch is never moved.
func CreateBranch(ctx context.Context, host hostexec.Host, repo, epic, base string) error {
	if _, err := runGit(ctx, host, repo, "update-ref", BranchRef(epic), base, ""); err != nil {
		return fmt.Errorf("create branch: %w", err)
	}
	return nil
}

// BranchTip returns the commit epic's branch names in repo on host, and false with no error when the branch does not
// exist.
func BranchTip(ctx context.Context, host hostexec.Host, repo, epic string) (string, bool, error) {
	tip, err := runGit(ctx, host, repo, "rev-parse", "--verify", "--quiet", BranchRef(epic)+"^{commit}")
	if err != nil {
		var gitErr *hostexec.GitError
		if errors.As(err, &gitErr) && gitErr.ExitCode == revParseMissing {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read branch tip: %w", err)
	}
	return tip, true, nil
}

// BranchCheckedOut reports whether any worktree of repo on host has epic's branch checked out.
func BranchCheckedOut(ctx context.Context, host hostexec.Host, repo, epic string) (bool, error) {
	listing, err := runGit(ctx, host, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("list worktrees: %w", err)
	}
	return slices.Contains(strings.Split(listing, "\n"), "branch "+BranchRef(epic)), nil
}

// AddWorktree adds a detached worktree of repo on host at path, checked out at base. A path that is already a worktree
// of repo whose directory exists is left as it is and returns nil. Otherwise what is at path is cleared first when an
// earlier add left it there, a half-made directory or a registration whose directory is gone (clearWorktreeLeftover),
// and the worktree is then added. A foreign path is refused with an error naming it, and left as it is.
func AddWorktree(ctx context.Context, host hostexec.Host, repo, path, base string) error {
	sound, err := clearWorktreeLeftover(ctx, host, repo, path)
	if err != nil {
		return err
	}
	if sound {
		return nil
	}
	abs, err := resolvePath(ctx, host, path)
	if err != nil {
		return err
	}
	if _, err = runGit(ctx, host, repo, "worktree", "add", "--detach", abs, base); err != nil {
		return fmt.Errorf("add worktree: %w", err)
	}
	return nil
}

// TaskBranchRef returns the full name of the branch implementer attempt k of task seq of epic is committed to:
// refs/heads/orrery/<epic slug>/T<seq>.<k>.
func TaskBranchRef(epic string, seq, k int64) string {
	return taskBranchPrefix(epic, seq) + decimal(k)
}

// taskBranchPrefix is the full name every task branch of task seq of epic starts with, before its attempt k.
func taskBranchPrefix(epic string, seq int64) string {
	return taskBranchesPrefix + Slug(epic) + "/" + taskLabel(seq) + "."
}

// AddTaskWorktree adds a worktree of repo on host at path on a task branch of task seq of epic, and returns nil. A
// path that is already a worktree of repo whose directory exists is left as it is, so a later attempt, rerun or rung
// keeps the branch its first attempt made and the uncommitted work on it. Otherwise what is at path is cleared first
// when an earlier add left it there, a half-made directory or a registration whose directory is gone
// (clearWorktreeLeftover), before any branch is made. A foreign path is refused with an error naming it, and left as
// it is. The branch is attempt k, one above the highest attempt of the task's existing task branches (1 when it has
// none). It is created create-only at base, so an existing branch is never moved, and the worktree is then checked out
// on it. Git's worktree add reads a full ref as a commit and detaches, so the worktree is added detached at the branch
// and its HEAD is made symbolic to the branch's full ref. A start cut short between the branch and the worktree leaves
// an unused branch. One cut between the add and the symbolic ref leaves a detached worktree at the branch, which the
// next start puts on it (finishAttach).
func AddTaskWorktree(
	ctx context.Context, host hostexec.Host, repo, epic string, seq int64, path, base string,
) error {
	sound, err := clearWorktreeLeftover(ctx, host, repo, path)
	if err != nil {
		return err
	}
	if sound {
		return finishAttach(ctx, host, path, epic, seq)
	}
	abs, err := resolvePath(ctx, host, path)
	if err != nil {
		return err
	}
	ref, err := cutTaskBranch(ctx, host, repo, epic, seq, base)
	if err != nil {
		return err
	}
	if _, err = runGit(ctx, host, repo, "worktree", "add", "--detach", abs, ref); err != nil {
		return fmt.Errorf("add worktree: %w", err)
	}
	if _, err = runGit(ctx, host, abs, "symbolic-ref", "HEAD", ref); err != nil {
		return fmt.Errorf("check out task branch: %w", err)
	}
	return nil
}

// clearWorktreeLeftover readies path, the place a worktree of repo on host is added, for an add. It inspects what is at
// path, and returns true with nothing changed when path is already a worktree of repo whose directory exists. Otherwise
// it clears what an earlier add left there, a half-made directory or a registration whose directory is gone, and
// returns false, so the add that follows creates the worktree. A foreign path is refused with the error enginehost
// returns, which names it, and is left as it is. The inspection is of the path as given, not resolved, so a symbolic
// link at path is seen as a link and refused rather than followed.
func clearWorktreeLeftover(ctx context.Context, host hostexec.Host, repo, path string) (bool, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return false, fmt.Errorf("absolute path of %s: %w", path, err)
	}
	leftover, err := enginehost.InspectWorktreePath(ctx, host, repo, full)
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", full, err)
	}
	if leftover == enginehost.WorktreeLeftoverSound {
		return true, nil
	}
	if clearErr := enginehost.ClearWorktreeLeftover(ctx, host, repo, full); clearErr != nil {
		return false, fmt.Errorf("clear %s: %w", full, clearErr)
	}
	return false, nil
}

// finishAttach puts the worktree at path on the newest task branch of task seq of epic when an add or a move was cut
// before it did: HEAD is detached at the very commit that branch names. No file, index or branch changes. A worktree on
// a branch, or detached at any other commit, which only its writer can have made, is left as it is.
func finishAttach(ctx context.Context, host hostexec.Host, path, epic string, seq int64) error {
	branch, err := runGit(ctx, host, path, "rev-parse", "--symbolic-full-name", headRef)
	if err != nil {
		return fmt.Errorf("read worktree head branch: %w", err)
	}
	if branch != headRef {
		return nil
	}
	newest, err := newestTaskBranch(ctx, host, path, epic, seq)
	if err != nil || newest == 0 {
		return err
	}
	ref := TaskBranchRef(epic, seq, newest)
	tip, err := refCommit(ctx, host, path, ref)
	if err != nil {
		return err
	}
	head, err := refCommit(ctx, host, path, headRef)
	if err != nil || head != tip {
		return err
	}
	if _, err = runGit(ctx, host, path, "symbolic-ref", headRef, ref); err != nil {
		return fmt.Errorf("check out %s: %w", ref, err)
	}
	return nil
}

// cutTaskBranch creates the next task branch of task seq of epic at base, one attempt above its highest existing one, or
// attempt 1 when it has none, and returns its full name. It is created create-only, so no existing branch moves. Its
// BaseRef names base before any worktree is put on the branch.
func cutTaskBranch(ctx context.Context, host hostexec.Host, repo, epic string, seq int64, base string) (string, error) {
	newest, err := newestTaskBranch(ctx, host, repo, epic, seq)
	if err != nil {
		return "", err
	}
	ref := TaskBranchRef(epic, seq, newest+1)
	if _, err = runGit(ctx, host, repo, "update-ref", ref, base, ""); err != nil {
		return "", fmt.Errorf("create task branch: %w", err)
	}
	return ref, setTaskBase(ctx, host, repo, epic, seq, newest+1, base)
}

// newestTaskBranch returns the highest attempt of the task branches of task seq of epic, and 0 when it has none.
func newestTaskBranch(ctx context.Context, host hostexec.Host, repo, epic string, seq int64) (int64, error) {
	newest, _, err := newestAttempt(ctx, host, repo, taskBranchPrefix(epic, seq))
	return newest, err
}

// newestAttempt returns the highest attempt k of the refs of repo named prefix then k, among those the for-each-ref
// options filter keep, with the commit it names, and 0 when there is none. A ref whose name after prefix is not a
// decimal attempt is not an attempt, and is skipped.
func newestAttempt(
	ctx context.Context, host hostexec.Host, repo, prefix string, filter ...string,
) (int64, string, error) {
	args := append([]string{"for-each-ref", "--format=%(refname) %(objectname)"}, filter...)
	listing, err := runGit(ctx, host, repo, append(args, prefix+"*")...)
	if err != nil {
		return 0, "", fmt.Errorf("list attempts %s: %w", prefix, err)
	}
	var highest int64
	var commit string
	for line := range strings.SplitSeq(listing, "\n") {
		name, target, _ := strings.Cut(line, " ")
		attempt, found := strings.CutPrefix(name, prefix)
		if !found || attempt == "" || strings.Trim(attempt, "0123456789") != "" {
			continue
		}
		k, parseErr := strconv.ParseInt(attempt, 10, 64)
		if parseErr != nil {
			return 0, "", fmt.Errorf("read attempt %s: %w", name, parseErr)
		}
		if k > highest {
			highest, commit = k, target
		}
	}
	return highest, commit, nil
}

// BaseRef returns the ref that names the base the work on TaskBranchRef k of task seq of epic builds on.
func BaseRef(epic string, seq, k int64) string {
	return baseRefPrefix(epic, seq) + decimal(k)
}

// baseRefPrefix is the full name every BaseRef of task seq of epic starts with, before its attempt k.
func baseRefPrefix(epic string, seq int64) string {
	return refsOrreryPrefix + Slug(epic) + "/base/" + taskLabel(seq) + "."
}

// setTaskBase records base as the base of attempt k of the task branches of task seq of epic.
func setTaskBase(ctx context.Context, host hostexec.Host, repo, epic string, seq, k int64, base string) error {
	if _, err := runGit(ctx, host, repo, "update-ref", BaseRef(epic, seq, k), base); err != nil {
		return fmt.Errorf("record the base of the task branch: %w", err)
	}
	return nil
}

// checkoutBase returns the base the work in the worktree at path, an implement worktree of task seq of epic, builds on.
// A move takes effect in git before the build stores its base, so a controller stopped between the two leaves recorded,
// the build's base, behind the checkout. The newest BaseRef that HEAD holds is the base the checkout is on, since HEAD
// does not hold the base of a move that never took effect. It is recorded when there is no worktree, or no BaseRef for
// its work. It is recorded too while a rebase hides the work: only a writer leaves one, and a writer starts on the base
// its build stored.
func checkoutBase(
	ctx context.Context, host hostexec.Host, path, epic string, seq int64, recorded string,
) (string, error) {
	if _, err := host.Stat(ctx, filepath.Join(path, ".git")); errors.Is(err, fs.ErrNotExist) {
		return recorded, nil
	}
	rebasing, err := rebaseInProgress(ctx, host, path)
	if err != nil || rebasing {
		return recorded, err
	}
	held, base, err := newestAttempt(ctx, host, path, baseRefPrefix(epic, seq), "--merged="+headRef)
	if err != nil || held == 0 {
		return recorded, err
	}
	return base, nil
}

// errBaseWithdrawn is a base a checkout cannot move to, because it holds a base the new one was built without.
var errBaseWithdrawn = errors.New(
	"this checkout cannot integrate on the selected base. Keep the work and ask the planner to carry only this " +
		"task's edits into a fresh assignment. Writers should return needs_context before running more checks",
)

// checkBaseKept returns errBaseWithdrawn when the worktree at path holds base, the commit its work builds on, and to
// does not. A candidate that was withdrawn, as a send_back withdraws one, leaves such a base. Its commits would come
// along with a merge onto to, and a checkout of it already reaches an older to, so neither puts the work on to alone.
// A refusal clears wip as a move does, so the work kept after it (KeepWork) is the worktree's as it stands.
func checkBaseKept(ctx context.Context, host hostexec.Host, path, wip, base, to string) error {
	if _, err := host.Stat(ctx, path); base == "" || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	kept, err := isAncestor(ctx, host, path, base, to)
	if err != nil || kept {
		return err
	}
	// A rebase in progress hides the work the move would carry.
	if abortErr := abortRebase(ctx, host, path); abortErr != nil {
		return abortErr
	}
	held, err := isAncestor(ctx, host, path, base, headRef)
	if err != nil || !held {
		return err
	}
	if _, err = runGit(ctx, host, path, "update-ref", "-d", wip); err != nil {
		return fmt.Errorf("clear %s: %w", wip, err)
	}
	return fmt.Errorf("%w: it builds on %s, which %s does not hold", errBaseWithdrawn, base, to)
}

// wipSubject is the message of the commit that keeps a worktree's whole state while a move runs. The commit is the
// second parent of the merge a move makes, so the work it holds stays in the task's history.
const wipSubject = "orreryd: uncommitted work kept across a move"

// mergeConflict is the exit status merge-tree --write-tree gives a merge that conflicts.
const mergeConflict = 1

// MoveTaskWorktree moves the implement worktree at path on host onto to, keeping its work, committed or not, and gives
// that work a new task branch of task seq of epic that holds it merged into to. A path that does not exist holds no
// work, and nothing moves. A worktree whose HEAD already reaches to was moved before, or its writer merged to. Only its
// base is recorded, and a move cut before its attach is finished (settleReached). Otherwise the move runs as these
// steps, each of which git either finishes or refuses:
//
//  1. snapshot: a rebase left in progress is aborted (abortRebase), and wip is cleared. Then the worktree's whole state,
//     untracked files included, is committed on HEAD through a scratch index (snapshotWorktree), and wip, a ref of the
//     task's own, is set at that commit. The worktree is not touched.
//  2. merge: the snapshot is merged into to with merge-tree, without a checkout (mergeWork). A merge git refuses
//     returns the error, and moves no ref but wip.
//  3. cut: the task's next branch, one attempt above its highest existing one, is created create-only at to, and its
//     BaseRef set to to (cutTaskBranch). The branch is then advanced to the merge commit, whose first parent is to and
//     whose second parent is the snapshot.
//  4. attach: HEAD is detached at the snapshot, the index and files are read from the merge, and HEAD is made symbolic
//     to the new branch by its full ref (attachBranch).
//  5. finish: wip is deleted while it names the snapshot.
//
// No task branch is rebased, reset or deleted: the branch the worktree was on keeps its commit.
func MoveTaskWorktree(
	ctx context.Context, host hostexec.Host, path, wip, epic string, seq int64, to string,
) error {
	if _, err := host.Stat(ctx, path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if abortErr := abortRebase(ctx, host, path); abortErr != nil {
		return abortErr
	}
	// The snapshot is taken afresh, so a wip left by an earlier move that did not finish is replaced, not reused.
	if _, err := runGit(ctx, host, path, "update-ref", "-d", wip); err != nil {
		return fmt.Errorf("clear %s: %w", wip, err)
	}
	reached, err := isAncestor(ctx, host, path, to, headRef)
	if err != nil {
		return err
	}
	if reached {
		return settleReached(ctx, host, path, epic, seq, to)
	}
	snapshot, err := snapshotWorktree(ctx, host, path, wip)
	if err != nil {
		return err
	}
	merge, err := mergeWork(ctx, host, path, to, snapshot, fmt.Sprintf("orreryd: %s moved onto %s", taskLabel(seq), to))
	if err != nil {
		return err
	}
	ref, err := cutTaskBranch(ctx, host, path, epic, seq, to)
	if err != nil {
		return err
	}
	if _, err = runGit(ctx, host, path, "update-ref", ref, merge, to); err != nil {
		return fmt.Errorf("advance task branch: %w", err)
	}
	err = attachBranch(ctx, host, path, ref, merge, snapshot)
	if err != nil {
		return err
	}
	if _, err = runGit(ctx, host, path, "update-ref", "-d", wip, snapshot); err != nil {
		return fmt.Errorf("delete %s: %w", wip, err)
	}
	return nil
}

// settleReached settles the worktree at path, whose HEAD already reaches to. It records to as the base of the task's
// newest branch, since a writer can have merged to itself, and finishes a move cut before its attach (finishAttach).
func settleReached(ctx context.Context, host hostexec.Host, path, epic string, seq int64, to string) error {
	newest, err := newestTaskBranch(ctx, host, path, epic, seq)
	if err != nil {
		return err
	}
	if newest > 0 {
		if baseErr := setTaskBase(ctx, host, path, epic, seq, newest, to); baseErr != nil {
			return baseErr
		}
	}
	return finishAttach(ctx, host, path, epic, seq)
}

// mergeWork writes the merge of snapshot into to, with to as its first parent and snapshot as its second, and returns
// its commit. It writes the merge's tree without a checkout. A merge that conflicts is an error, and writes no ref.
func mergeWork(ctx context.Context, host hostexec.Host, path, to, snapshot, message string) (string, error) {
	out, err := runGit(ctx, host, path, "merge-tree", "--write-tree", "--no-messages", "--name-only", to, snapshot)
	var gitErr *hostexec.GitError
	switch {
	case err == nil:
	case errors.As(err, &gitErr) && gitErr.ExitCode == mergeConflict:
		return "", fmt.Errorf("the work conflicts with %s", to)
	default:
		return "", fmt.Errorf("merge the work into %s: %w", to, err)
	}
	tree, _, _ := strings.Cut(out, "\n")
	merge, err := runGit(ctx, host, path, "commit-tree", tree, "-p", to, "-p", snapshot, "-m", message)
	if err != nil {
		return "", fmt.Errorf("commit the merge: %w", err)
	}
	return merge, nil
}

// attachBranch puts the worktree at path on ref, whose commit is merge, with its index and files read from merge. HEAD
// is detached at snapshot first, the commit the files are at, so the branch HEAD was on keeps its commit. When git
// refuses to update the files, HEAD goes back where it was, and the refusal is returned.
func attachBranch(ctx context.Context, host hostexec.Host, path, ref, merge, snapshot string) error {
	branch, err := runGit(ctx, host, path, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return fmt.Errorf("read worktree head branch: %w", err)
	}
	if branch == headRef {
		branch = ""
	}
	head, err := runGit(ctx, host, path, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("read worktree head: %w", err)
	}
	if err = enterSnapshot(ctx, host, path, snapshot); err != nil {
		return errors.Join(err, restoreHead(ctx, host, path, branch, head))
	}
	if _, err = runGit(ctx, host, path, "reset", "-q", "--keep", merge); err != nil {
		return errors.Join(
			fmt.Errorf("update files to %s: %w", merge, err), restoreHead(ctx, host, path, branch, head),
		)
	}
	if _, err = runGit(ctx, host, path, "symbolic-ref", "HEAD", ref); err != nil {
		return fmt.Errorf("check out %s: %w", ref, err)
	}
	return nil
}

// restoreHead sets HEAD of the worktree at path back to branch, or to head when branch is "" because HEAD was detached,
// and reads the index from it. The worktree's files stay as they are, so they are uncommitted work.
func restoreHead(ctx context.Context, host hostexec.Host, path, branch, head string) error {
	var err error
	if branch != "" {
		_, err = runGit(ctx, host, path, "symbolic-ref", "HEAD", branch)
	} else {
		_, err = runGit(ctx, host, path, "update-ref", "--no-deref", "HEAD", head)
	}
	if err != nil {
		return fmt.Errorf("restore HEAD: %w", err)
	}
	if _, err = runGit(ctx, host, path, "reset", "-q"); err != nil {
		return fmt.Errorf("restore index: %w", err)
	}
	return nil
}

// refCommit returns the commit ref names in the repository of the worktree at path on host, and "" when there is no
// such ref.
func refCommit(ctx context.Context, host hostexec.Host, path, ref string) (string, error) {
	commit, err := runGit(ctx, host, path, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		var gitErr *hostexec.GitError
		if errors.As(err, &gitErr) && gitErr.ExitCode == revParseMissing {
			return "", nil
		}
		return "", fmt.Errorf("read %s: %w", ref, err)
	}
	return commit, nil
}

// snapshotWorktree commits the whole state of the worktree at path on host, untracked files included and ignored files
// left out, on its HEAD through a scratch index, and creates wip at that commit. Neither the worktree nor its index
// changes. The scratch index lies in a folder of its own under the repository's common git directory, a place that
// exists on whichever host holds the worktree.
func snapshotWorktree(ctx context.Context, host hostexec.Host, path, wip string) (snapshot string, err error) {
	gitDir, err := runGit(ctx, host, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("find the git directory for the scratch index: %w", err)
	}
	scratch, err := host.MkdirTemp(ctx, gitDir, "orrery-move-")
	if err != nil {
		return "", fmt.Errorf("create scratch index directory: %w", err)
	}
	defer func() {
		if removeErr := host.RemoveAll(ctx, scratch); removeErr != nil && err == nil {
			snapshot, err = "", fmt.Errorf("remove scratch index directory: %w", removeErr)
		}
	}()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}
	if _, err = runGitEnv(ctx, host, path, env, "read-tree", "HEAD"); err != nil {
		return "", fmt.Errorf("read head into scratch index: %w", err)
	}
	if _, err = runGitEnv(ctx, host, path, env, "add", "--all"); err != nil {
		return "", fmt.Errorf("stage uncommitted work: %w", err)
	}
	tree, err := runGitEnv(ctx, host, path, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("write uncommitted work: %w", err)
	}
	snapshot, err = runGit(ctx, host, path, "commit-tree", tree, "-p", "HEAD", "-m", wipSubject)
	if err != nil {
		return "", fmt.Errorf("commit uncommitted work: %w", err)
	}
	if _, err = runGit(ctx, host, path, "update-ref", wip, snapshot, ""); err != nil {
		return "", fmt.Errorf("keep uncommitted work at %s: %w", wip, err)
	}
	return snapshot, nil
}

// enterSnapshot points the worktree's HEAD at snapshot and reads its index from it. The files already are its tree.
func enterSnapshot(ctx context.Context, host hostexec.Host, path, snapshot string) error {
	if _, err := runGit(ctx, host, path, "update-ref", "--no-deref", "HEAD", snapshot); err != nil {
		return fmt.Errorf("enter snapshot: %w", err)
	}
	if _, err := runGit(ctx, host, path, "reset", "-q"); err != nil {
		return fmt.Errorf("read snapshot index: %w", err)
	}
	return nil
}

// abortRebase aborts a rebase the worktree at path on host holds in progress, and does nothing when it holds none.
func abortRebase(ctx context.Context, host hostexec.Host, path string) error {
	rebasing, err := rebaseInProgress(ctx, host, path)
	if err != nil || !rebasing {
		return err
	}
	if _, err = runGit(ctx, host, path, "rebase", "--abort"); err != nil {
		return fmt.Errorf("abort rebase: %w", err)
	}
	return nil
}

// rebaseInProgress reports whether the worktree at path on host holds a rebase in progress.
func rebaseInProgress(ctx context.Context, host hostexec.Host, path string) (bool, error) {
	for _, name := range []string{"rebase-merge", "rebase-apply"} {
		dir, err := runGit(ctx, host, path, "rev-parse", "--path-format=absolute", "--git-path", name)
		if err != nil {
			return false, fmt.Errorf("find rebase state: %w", err)
		}
		if _, err = host.Stat(ctx, dir); err == nil {
			return true, nil
		}
	}
	return false, nil
}

// WipRef returns the ref a move of task seq of epic keeps the task's uncommitted work in while it runs.
func WipRef(epic string, seq int64) string {
	return refsOrreryPrefix + Slug(epic) + "/wip/" + taskLabel(seq)
}

// CarryRef returns the ref a task's kept work is kept on when a climb to rung of task seq of epic cannot carry the
// work onto the epic's branch. The ref is named for the task and the rung the climb lands on, so each carry keeps its
// own work.
func CarryRef(epic string, seq int64, rung int64) string {
	return refsOrreryPrefix + Slug(epic) + "/carry/" + taskLabel(seq) + "-" + decimal(rung)
}

// KeepWork keeps the whole work of the implement worktree at path on host on ref, and returns the commit that holds it.
// A path that does not exist holds no work, and returns "" with no error. The work is the commit wip names when a move
// of the worktree was cut short, and otherwise a snapshot of the worktree taken as MoveTaskWorktree takes one
// (snapshotWorktree):
//
//  1. snapshot: the commit wip names is the snapshot, or one is taken (snapshotWorktree), which creates wip at it.
//  2. abort: a rebase left in progress is aborted (abortRebase), which returns the worktree to the snapshot.
//  3. keep: ref is set to the snapshot.
//  4. unwrap: when HEAD is the snapshot, HEAD moves back off it with reset -q HEAD^, keeping its files as uncommitted
//     work.
//  5. finish: wip is deleted while it names the snapshot.
//
// Afterwards the worktree is on the commit it was on before the move, with its work in place.
func KeepWork(ctx context.Context, host hostexec.Host, path, wip, ref string) (string, error) {
	if _, err := host.Stat(ctx, path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	snapshot, err := refCommit(ctx, host, path, wip)
	if err != nil {
		return "", err
	}
	if snapshot == "" {
		if snapshot, err = snapshotWorktree(ctx, host, path, wip); err != nil {
			return "", err
		}
	}
	if abortErr := abortRebase(ctx, host, path); abortErr != nil {
		return "", abortErr
	}
	if _, err = runGit(ctx, host, path, "update-ref", ref, snapshot); err != nil {
		return "", fmt.Errorf("keep work at %s: %w", ref, err)
	}
	head, err := runGit(ctx, host, path, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("read worktree head: %w", err)
	}
	if head == snapshot {
		if _, err = runGit(ctx, host, path, "reset", "-q", "HEAD^"); err != nil {
			return "", fmt.Errorf("unwrap kept work: %w", err)
		}
	}
	if _, err = runGit(ctx, host, path, "update-ref", "-d", wip, snapshot); err != nil {
		return "", fmt.Errorf("delete %s: %w", wip, err)
	}
	return snapshot, nil
}

// RemoveWorktrees removes every worktree of repo on host whose path is an entry of dir, then removes dir. A missing dir
// is nil. An entry that is not a worktree makes git refuse it, so nothing that is not a worktree is deleted.
func RemoveWorktrees(ctx context.Context, host hostexec.Host, repo, dir string) error {
	root, err := resolvePath(ctx, host, dir)
	if err != nil {
		return err
	}
	entries, err := host.ReadDir(ctx, root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read worktree directory: %w", err)
	}
	for _, entry := range entries {
		worktree := filepath.Join(root, entry.Name())
		if _, err = runGit(ctx, host, repo, "worktree", "remove", "--force", worktree); err != nil {
			return fmt.Errorf("remove worktree: %w", err)
		}
	}
	// Each worktree's directory went with it, so dir is empty; a remove refuses anything else.
	if err = host.Remove(ctx, root); err != nil {
		return fmt.Errorf("remove worktree directory: %w", err)
	}
	return nil
}

// Pin points ref at commit in repo on host. It refuses a ref outside refs/orrery/, the only refs orreryd pins.
func Pin(ctx context.Context, host hostexec.Host, repo, ref, commit string) error {
	if !strings.HasPrefix(ref, refsOrreryPrefix) {
		return fmt.Errorf("pin %s: not under %s", ref, refsOrreryPrefix)
	}
	if _, err := runGit(ctx, host, repo, "update-ref", ref, commit); err != nil {
		return fmt.Errorf("pin %s: %w", ref, err)
	}
	return nil
}

// resolvePath returns path as an absolute path with its symlinks resolved on host, the form git records a worktree
// under. A path that does not exist yet keeps its absolute form.
func resolvePath(ctx context.Context, host hostexec.Host, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("absolute path of %s: %w", path, err)
	}
	resolved, err := host.EvalSymlinks(ctx, abs)
	if errors.Is(err, fs.ErrNotExist) {
		return abs, nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", abs, err)
	}
	return resolved, nil
}

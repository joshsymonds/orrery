// Package snapshot prepares private, history-free Git worktrees for offline evaluation.
package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Tree identifies a writable linked worktree and its synthetic starting commit.
type Tree struct {
	Workspace, Revision string
}

// Prepare copies the exact tree of a full commit ID in a trusted local repository at an absolute path.
// The new absolute directory and its contents are retained even on failure.
func Prepare(ctx context.Context, repo, revision, dir string) (Tree, error) {
	if !filepath.IsAbs(repo) || !filepath.IsAbs(dir) {
		return Tree{}, errors.New("snapshot requires absolute repository and destination paths")
	}
	id, err := git(ctx, repo, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
	if err != nil {
		return Tree{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(id), revision) {
		return Tree{}, errors.New("snapshot requires a full commit ID")
	}
	root, err := git(ctx, repo, "rev-parse", "--verify", "--end-of-options", revision+"^{tree}")
	if err != nil {
		return Tree{}, err
	}

	const private = 0o700
	store := filepath.Join(dir, "repo.git")
	ws := filepath.Join(dir, "workspace")
	for _, path := range []string{dir, store, ws} {
		if err = os.Mkdir(path, private); err != nil {
			return Tree{}, fmt.Errorf("create snapshot directory: %w", err)
		}
	}

	format := "sha1"
	const sha256Length = 64
	if len(revision) == sha256Length {
		format = "sha256"
	}
	if _, err = git(ctx, store, "init", "--bare", "--template=", "-b", "main", "--object-format="+format); err != nil {
		return Tree{}, err
	}
	if copyErr := copyTree(ctx, repo, store, root); copyErr != nil {
		return Tree{}, copyErr
	}
	if _, err = git(ctx, store, "config", "user.name", "Vada Eval"); err != nil {
		return Tree{}, err
	}
	if _, err = git(ctx, store, "config", "user.email", "eval@example.test"); err != nil {
		return Tree{}, err
	}
	base, err := git(ctx, store, "commit-tree", strings.TrimSpace(root), "-m", "Evaluation snapshot")
	if err != nil {
		return Tree{}, err
	}
	base = strings.TrimSpace(base)
	if _, err = git(ctx, store, "worktree", "add", "-b", "main", ws, base); err != nil {
		return Tree{}, err
	}
	return Tree{Workspace: ws, Revision: base}, nil
}

// Pack only the root tree and its descendants. This preserves modes and blobs
// even when export-ignore or export-subst would alter an archive.
func copyTree(ctx context.Context, repo, store, root string) error {
	pack := command(ctx, repo, "pack-objects", "--stdout", "--revs")
	pack.Stdin = strings.NewReader(root)
	stream, err := pack.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open tree pack: %w", err)
	}
	if err = pack.Start(); err != nil {
		return fmt.Errorf("start tree pack: %w", err)
	}
	index := command(ctx, store, "index-pack", "--stdin")
	index.Stdin = stream
	indexErr := index.Run()
	if err = errors.Join(indexErr, stream.Close(), pack.Wait(), ctx.Err()); err != nil {
		return fmt.Errorf("copy Git tree: %w", err)
	}
	return nil
}

// Patch returns the complete committed diff from the synthetic base. A completed
// Engineer must leave a clean worktree and a nonempty change.
func (t Tree) Patch(ctx context.Context) (string, error) {
	head, err := git(ctx, t.Workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	head = strings.TrimSpace(head)
	_, err = git(ctx, t.Workspace, "merge-base", "--is-ancestor", "--end-of-options", t.Revision, head)
	if err != nil {
		return "", fmt.Errorf("verify snapshot ancestry: %w", err)
	}
	status, err := git(ctx, t.Workspace, "status", "--porcelain=v1", "-z",
		"--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return "", err
	}
	if status != "" {
		return "", errors.New("uncommitted changes in snapshot workspace")
	}
	patch, err := git(ctx, t.Workspace, "diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-color",
		"--default-prefix", "--no-renames", "--ignore-submodules=none", "--end-of-options", t.Revision, head, "--")
	if err != nil {
		return "", err
	}
	if patch == "" {
		return "", errors.New("no committed changes since snapshot")
	}
	return patch, nil
}

func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	args = append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false"}, args...)
	// #nosec G204 -- Fixed Git operations, revision arguments follow --end-of-options and paths are absolute.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=" + os.DevNull, "GIT_NO_LAZY_FETCH=1",
		"GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir),
	}
	return cmd
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := command(ctx, dir, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		return "", fmt.Errorf("git %s: %w: %s", args[0], errors.Join(err, ctx.Err()), detail)
	}
	return string(out), nil
}

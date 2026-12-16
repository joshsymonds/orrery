package hostexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Local is the Host for this machine: git, the file system and the session holders run directly on it. Orrery is the
// orrery binary this machine runs, which a Launch whose Path is the Orrery name runs. Empty takes the orrery that runs
// the launch's holder (holder.Binary): orrery beside the running executable, which in an `orrery node` agent is the
// agent's own binary and in orreryd is the orrery of its own package.
type Local struct {
	Orrery string
	// Environ is the environment git runs in, before call.Env is appended to it. Nil is the process's own environment.
	Environ []string
	// WorktreeLocked, when set, observes a command under the repository lock before git starts.
	WorktreeLocked func(context.Context, GitCall)
}

// Compile-time check that *Local is a Host.
var _ Host = (*Local)(nil)

// NewLocal returns the Host for this machine.
func NewLocal() *Local {
	return &Local{}
}

// Git runs git -C call.Dir call.Args... with argv and no shell, in the host's environment plus call.Env. It feeds
// call.Stdin to git and captures git's stdout and stderr. A Remote call disables git's prompt, runs in a process group
// of its own, and has that group killed when ctx ends. A non-zero exit or a kill returns a *GitError; a git that could
// not start returns a wrapped error that is not one. A git worktree command that lists or changes worktrees runs
// under that repository's worktree lock (see lockWorktrees).
func (l *Local) Git(ctx context.Context, call GitCall) ([]byte, error) {
	mode := syscall.LOCK_EX
	if len(call.Args) >= 2 && call.Args[0] == "worktree" && call.Args[1] == "list" {
		// An add can leave commondir empty until it finishes writing the registration.
		mode = syscall.LOCK_SH
	} else if !changesWorktrees(call.Args) {
		return runGit(ctx, l.Environ, call)
	}
	unlock, err := lockWorktrees(call.Dir, mode)
	if err != nil {
		return nil, err
	}
	if l.WorktreeLocked != nil {
		l.WorktreeLocked(ctx, call)
	}
	out, err := runGit(ctx, l.Environ, call)
	if unlockErr := unlock(); unlockErr != nil {
		return out, errors.Join(err, unlockErr)
	}
	return out, err
}

// runGit runs git as Git does, with no lock, in environ, or the process's own environment when environ is nil.
func runGit(ctx context.Context, environ []string, call GitCall) ([]byte, error) {
	if environ == nil {
		environ = os.Environ()
	}
	cmd := exec.CommandContext(ctx, "git")
	cmd.Args = append(cmd.Args, "-C", call.Dir)
	cmd.Args = append(cmd.Args, call.Args...)
	cmd.Env = slices.Concat(environ, call.Env)
	cmd.Stdin = bytes.NewReader(call.Stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = call.WaitDelay
	if call.Remote {
		cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}
	err := cmd.Run()
	out := stdout.Bytes()
	if err == nil {
		return out, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, &GitError{
			Args:     call.Args,
			ExitCode: exitErr.ExitCode(),
			Stdout:   out,
			Stderr:   stderr.Bytes(),
			Err:      err,
		}
	}
	return out, fmt.Errorf("hostexec: git %s: %w", strings.Join(call.Args, " "), err)
}

// changesWorktrees reports whether args is a git worktree command that adds, removes, moves or prunes a worktree, and so
// changes the repository's .git/worktrees directory.
func changesWorktrees(args []string) bool {
	if len(args) < 2 || args[0] != "worktree" {
		return false
	}
	switch args[1] {
	case "add", "remove", "move", "prune":
		return true
	}
	return false
}

// lockWorktrees takes the lock that runs the commands changing the worktrees of the repository at dir one at a time, and
// returns its release. git creates .git/worktrees for an add and removes it once its last worktree is removed, so an add
// that runs beside a remove can find the directory gone between the two and fail with "could not create directory of
// '.git/worktrees/<name>'". The flock is shared for lists and exclusive for changes. Its file in the temporary
// directory is named by a hash of dir's absolute path, so it holds across every process of this user on this machine.
// Closing the file or exiting releases it. Every caller names the repository itself as dir.
func lockWorktrees(dir string, mode int) (func() error, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("hostexec: worktree lock of %s: %w", dir, err)
	}
	sum := sha256.Sum256([]byte(abs))
	path := filepath.Join(os.TempDir(), "orrery-worktrees-"+hex.EncodeToString(sum[:8])+".lock")
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("hostexec: worktree lock of %s: %w", dir, err)
	}
	if err = syscall.Flock(int(file.Fd()), mode); err != nil {
		return nil, errors.Join(fmt.Errorf("hostexec: worktree lock of %s: %w", dir, err), file.Close())
	}
	return func() error {
		if closeErr := file.Close(); closeErr != nil {
			return fmt.Errorf("hostexec: release the worktree lock of %s: %w", dir, closeErr)
		}
		return nil
	}, nil
}

// commandWaitDelay bounds how long Command waits, once its ctx ends, for the program's output to finish, so a child that
// keeps the output open does not hold the run.
const commandWaitDelay = 5 * time.Second

// Command runs call.Argv in call.Dir with no shell, in the host's environment. It feeds the program nothing and captures its
// stdout and stderr. The program runs in a process group of its own, which is killed when ctx ends. A non-zero exit or a kill
// returns a *CommandError; a program that could not start returns a wrapped error that is not one.
func (*Local) Command(ctx context.Context, call CommandCall) ([]byte, error) {
	if len(call.Argv) == 0 {
		return nil, errors.New("hostexec: command with no argv")
	}
	//nolint:gosec // G204: the argv is the one the caller names on purpose, such as a runner's state argv from the project file.
	cmd := exec.CommandContext(ctx, call.Argv[0], call.Argv[1:]...)
	cmd.Dir = call.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = commandWaitDelay
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	err := cmd.Run()
	out := stdout.Bytes()
	if err == nil {
		return out, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, &CommandError{
			Argv:     call.Argv,
			ExitCode: exitErr.ExitCode(),
			Stdout:   out,
			Stderr:   stderr.Bytes(),
			Err:      err,
		}
	}
	return out, fmt.Errorf("hostexec: command %s: %w", strings.Join(call.Argv, " "), err)
}

// ReadFile reads the file at path.
func (*Local) ReadFile(_ context.Context, path string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("hostexec: read file: %w", err)
	}
	return data, nil
}

// ReadRooted reads the regular file name inside root through an os.Root. A symlink, and any file that is not regular,
// fails with an error matching ErrNotRegular.
func (l *Local) ReadRooted(_ context.Context, root, name string) ([]byte, error) {
	return l.ReadRootedLimit(root, name, 0)
}

// ReadRootedLimit reads as ReadRooted does, refusing a file that exceeds a nonzero limit.
func (*Local) ReadRootedLimit(root, name string, limit uint32) ([]byte, error) {
	return readRooted(root, name, limit, nil)
}

type rootedChunk struct{ offset, size int64 }

// ReadRootedChunk uses the same rooted open and identity checks as ReadRooted.
func (*Local) ReadRootedChunk(ctx context.Context, root, name string, offset, size int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("hostexec: read file range: %w", err)
	}
	if offset < 0 || size < offset {
		return nil, errors.New("hostexec: invalid file range")
	}
	return readRooted(root, name, 0, &rootedChunk{offset, size})
}

func readRooted(root, name string, limit uint32, chunk *rootedChunk) ([]byte, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("hostexec: open root: %w", err)
	}
	data, err := readRegularIn(dir, name, limit, chunk)
	if closeErr := dir.Close(); closeErr != nil {
		return nil, errors.Join(err, fmt.Errorf("hostexec: close root: %w", closeErr))
	}
	return data, err
}

// readRegularIn reads the regular file name in root. It checks the name with Lstat, so a symlink is refused, then opens
// it and checks that the open file is the one it checked, so a name swapped for a symlink in between is refused too.
func readRegularIn(root *os.Root, name string, limit uint32, chunk *rootedChunk) ([]byte, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("hostexec: stat %s: %w", name, err)
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("hostexec: open %s: %w", name, err)
	}
	data, err := readOpened(file, before, limit, chunk)
	if closeErr := file.Close(); closeErr != nil {
		return nil, errors.Join(err, fmt.Errorf("hostexec: close %s: %w", name, closeErr))
	}
	return data, err
}

// readOpened reads the open file that must be the file before describes, and is regular.
func readOpened(file *os.File, before fs.FileInfo, limit uint32, chunk *rootedChunk) ([]byte, error) {
	after, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("hostexec: stat open file: %w", err)
	}
	if !os.SameFile(before, after) || !after.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s changed as it was opened", ErrNotRegular, file.Name())
	}
	if chunk != nil {
		if after.Size() != chunk.size {
			return nil, fmt.Errorf("hostexec: file size changed from %d to %d", chunk.size, after.Size())
		}
		data := make([]byte, min(int64(RootedChunkSize), chunk.size-chunk.offset))
		if _, err = file.ReadAt(data, chunk.offset); err != nil {
			return nil, fmt.Errorf("hostexec: read file range: %w", err)
		}
		return data, nil
	}
	var reader io.Reader = file
	if limit != 0 {
		reader = io.LimitReader(file, int64(limit)+1)
	}
	data, err := io.ReadAll(reader)
	if limit != 0 && int64(len(data)) > int64(limit) {
		return nil, errors.New("hostexec: file exceeds read limit")
	}
	if err != nil {
		return nil, fmt.Errorf("hostexec: read %s: %w", file.Name(), err)
	}
	return data, nil
}

// Stat describes the file at path, following symlinks.
func (*Local) Stat(_ context.Context, path string) (fs.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("hostexec: stat: %w", err)
	}
	return info, nil
}

// Lstat describes the file at path without following a final symlink.
func (*Local) Lstat(_ context.Context, path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("hostexec: lstat: %w", err)
	}
	return info, nil
}

// ReadDir lists the directory at path.
func (*Local) ReadDir(_ context.Context, path string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("hostexec: read dir: %w", err)
	}
	return entries, nil
}

// WriteFile writes data to the file at path, creating it with perm when it is missing.
func (*Local) WriteFile(_ context.Context, path string, data []byte, perm fs.FileMode) error {
	if err := os.WriteFile(path, data, perm); err != nil {
		return fmt.Errorf("hostexec: write file: %w", err)
	}
	return nil
}

// Symlink makes link a symbolic link to target.
func (*Local) Symlink(_ context.Context, target, link string) error {
	if err := os.Symlink(target, link); err != nil {
		return fmt.Errorf("hostexec: symlink: %w", err)
	}
	return nil
}

// MkdirTemp makes a new directory in dir, named from pattern as os.MkdirTemp names it, and returns its path.
func (*Local) MkdirTemp(_ context.Context, dir, pattern string) (string, error) {
	made, err := os.MkdirTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("hostexec: mkdir temp: %w", err)
	}
	return made, nil
}

// MkdirAll makes path and any missing parents of it.
func (*Local) MkdirAll(_ context.Context, path string, perm fs.FileMode) error {
	if err := os.MkdirAll(path, perm); err != nil {
		return fmt.Errorf("hostexec: mkdir: %w", err)
	}
	return nil
}

// Remove removes the file or empty directory at path.
func (*Local) Remove(_ context.Context, path string) error {
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("hostexec: remove: %w", err)
	}
	return nil
}

// Rename renames the file at from to to, replacing a file at to in one step, as os.Rename does on the same file system.
func (*Local) Rename(_ context.Context, from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("hostexec: rename: %w", err)
	}
	return nil
}

// RemoveAll removes path and everything under it. A path that does not exist is not an error.
func (*Local) RemoveAll(_ context.Context, path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("hostexec: remove all: %w", err)
	}
	return nil
}

// EvalSymlinks returns path with every symlink in it resolved.
func (*Local) EvalSymlinks(_ context.Context, path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("hostexec: eval symlinks: %w", err)
	}
	return resolved, nil
}

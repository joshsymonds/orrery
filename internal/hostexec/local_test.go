package hostexec

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
)

// fifoMode is the mode the test FIFOs are made with.
const fifoMode = 0o600

// fakeSSH stands in for ssh as git's transport runs it. It opens the FIFO named by $READY for writing as descriptor 3,
// starts a sleep that inherits descriptor 3 with its output to /dev/null, reports ready on descriptor 3, and waits. The
// sleep is a grandchild of git, so only a kill of git's process group ends it, and that leaves the FIFO with no writer.
const fakeSSH = "#!/bin/sh\n" +
	`exec 3>"$READY"` + "\n" +
	`sleep 600 >/dev/null 2>&1 &` + "\n" +
	`echo ready >&3` + "\n" +
	`wait` + "\n"

// helloBlob is the object name git gives the blob of "hello\n".
const helloBlob = "ce013625030ba8dba906f756967f9e9ca394464a\n"

func TestHostexecLocalGit(t *testing.T) {
	t.Parallel()
	local := NewLocal()
	t.Run("runs in dir with env and stdin", func(t *testing.T) {
		t.Parallel()
		repo := gitInit(t)
		ctx := t.Context()
		top, err := local.Git(ctx, GitCall{Dir: repo, Args: []string{"rev-parse", "--show-toplevel"}})
		if err != nil {
			t.Fatalf("rev-parse in dir: %v", err)
		}
		want, err := filepath.EvalSymlinks(repo)
		if err != nil {
			t.Fatalf("resolve %s: %v", repo, err)
		}
		if string(top) != want+"\n" {
			t.Fatalf("rev-parse --show-toplevel = %q, want %q", top, want+"\n")
		}
		ident, err := local.Git(ctx, GitCall{
			Dir:  repo,
			Args: []string{"var", "GIT_AUTHOR_IDENT"},
			Env:  []string{"GIT_AUTHOR_NAME=orrery-test", "GIT_AUTHOR_EMAIL=orrery-test@example.invalid"},
		})
		if err != nil {
			t.Fatalf("git var with env: %v", err)
		}
		if !strings.HasPrefix(string(ident), "orrery-test <orrery-test@example.invalid> ") {
			t.Fatalf("git var GIT_AUTHOR_IDENT = %q, want the identity the env names", ident)
		}
		sum, err := local.Git(ctx, GitCall{
			Dir:   repo,
			Args:  []string{"hash-object", "--stdin"},
			Stdin: []byte("hello\n"),
		})
		if err != nil {
			t.Fatalf("git hash-object with stdin: %v", err)
		}
		if string(sum) != helloBlob {
			t.Fatalf("hash-object --stdin = %q, want %q", sum, helloBlob)
		}
	})
	t.Run("failure carries exit code stdout and stderr", func(t *testing.T) {
		t.Parallel()
		repo := gitInit(t)
		dir := t.TempDir()
		before := filepath.Join(dir, "before")
		after := filepath.Join(dir, "after")
		writeFile(t, before, "a\n")
		writeFile(t, after, "b\n")
		call := GitCall{
			Dir:  repo,
			Args: []string{"diff", "--no-index", "--exit-code", before, after},
			// GIT_TRACE makes git write its trace to stderr, so this failure has stderr as well as stdout.
			Env: []string{"GIT_TRACE=1"},
		}
		out, err := local.Git(t.Context(), call)
		var gitErr *GitError
		if !errors.As(err, &gitErr) {
			t.Fatalf("Git error = %v, want a *GitError", err)
		}
		if gitErr.ExitCode != 1 {
			t.Fatalf("ExitCode = %d, want 1 for a differing diff", gitErr.ExitCode)
		}
		if !bytes.Contains(gitErr.Stdout, []byte("+b\n")) || !bytes.Equal(out, gitErr.Stdout) {
			t.Fatalf("Stdout = %q, returned %q: want git's diff on both", gitErr.Stdout, out)
		}
		if !bytes.Contains(gitErr.Stderr, []byte("trace:")) {
			t.Fatalf("Stderr = %q, want git's trace", gitErr.Stderr)
		}
		if !slices.Equal(gitErr.Args, call.Args) {
			t.Fatalf("Args = %q, want %q", gitErr.Args, call.Args)
		}
	})
	t.Run("remote call is killed with its group", func(t *testing.T) {
		t.Parallel()
		repo := gitInit(t)
		dir := t.TempDir()
		ready := filepath.Join(dir, "ready")
		makeFIFO(t, ready)
		ssh := filepath.Join(dir, "fake-ssh")
		exectest.WriteFile(t, ssh, []byte(fakeSSH), 0o700)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		type outcome struct {
			out []byte
			err error
		}
		done := make(chan outcome, 1)
		go func() {
			out, err := local.Git(ctx, GitCall{
				Dir:    repo,
				Args:   []string{"ls-remote", "ssh://fake.invalid/repo"},
				Env:    []string{"GIT_SSH_COMMAND=" + ssh, "READY=" + ready},
				Remote: true,
			})
			done <- outcome{out, err}
		}()
		// The read returns once fake-ssh has opened the FIFO and reported ready, so the transport is running.
		signal, err := os.Open(ready)
		if err != nil {
			t.Fatalf("open %s: %v", ready, err)
		}
		reader := bufio.NewReader(signal)
		line, err := reader.ReadString('\n')
		if err != nil || line != "ready\n" {
			t.Fatalf("fake ssh reported %q, %v, want ready", line, err)
		}
		cancel()
		got := <-done
		// The writers left on the FIFO are fake-ssh's descriptor 3 and the sleep that inherited it. Once the kill of git's
		// group has ended both, the read ends with no data.
		rest, err := io.ReadAll(reader)
		if err = errors.Join(err, signal.Close()); err != nil {
			t.Fatalf("drain %s: %v", ready, err)
		}
		if len(rest) != 0 {
			t.Fatalf("fake ssh wrote %q after ready", rest)
		}
		var gitErr *GitError
		if !errors.As(got.err, &gitErr) {
			t.Fatalf("Git error = %v, want a *GitError for the killed run", got.err)
		}
		if gitErr.ExitCode != -1 {
			t.Fatalf("ExitCode = %d, want -1 for a run a signal ended", gitErr.ExitCode)
		}
	})
}

func TestHostexecLocalFiles(t *testing.T) {
	t.Parallel()
	local := NewLocal()
	t.Run("read", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "file")
		writeFile(t, path, "contents")
		got, err := local.ReadFile(t.Context(), path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if string(got) != "contents" {
			t.Fatalf("ReadFile = %q, want %q", got, "contents")
		}
		_, err = local.ReadFile(t.Context(), path+".missing")
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("ReadFile of a missing file = %v, want ErrNotExist", err)
		}
	})
	t.Run("rooted read refuses a symlink", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "file"), "contents")
		if err := os.Symlink("file", filepath.Join(root, "link")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		const length = uint32(len("contents"))
		if _, err := local.ReadRootedLimit(root, "file", length-1); err == nil {
			t.Fatal("bounded read accepted an oversized file")
		}
		if _, err := local.ReadRootedLimit(root, "file", length); err != nil {
			t.Fatalf("bounded read refused the exact limit: %v", err)
		}
		got, err := local.ReadRooted(t.Context(), root, "file")
		if err != nil {
			t.Fatalf("ReadRooted of a regular file: %v", err)
		}
		if string(got) != "contents" {
			t.Fatalf("ReadRooted = %q, want %q", got, "contents")
		}
		for _, name := range []string{"link", "dir"} {
			_, err = local.ReadRooted(t.Context(), root, name)
			if !errors.Is(err, ErrNotRegular) {
				t.Fatalf("ReadRooted(%q) = %v, want ErrNotRegular", name, err)
			}
		}
	})
	t.Run("stat", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "file"), "contents")
		if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		info, err := local.Stat(t.Context(), filepath.Join(dir, "link"))
		if err != nil {
			t.Fatalf("Stat of a link: %v", err)
		}
		if !info.Mode().IsRegular() || info.Size() != int64(len("contents")) {
			t.Fatalf("Stat of a link = mode %v size %d, want the regular target", info.Mode(), info.Size())
		}
		_, err = local.Stat(t.Context(), filepath.Join(dir, "missing"))
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Stat of a missing path = %v, want ErrNotExist", err)
		}
	})
	t.Run("lstat", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "file"), "contents")
		if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		info, err := local.Lstat(t.Context(), filepath.Join(dir, "link"))
		if err != nil {
			t.Fatalf("Lstat of a link: %v", err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			t.Fatalf("Lstat of a link = mode %v, want a symlink", info.Mode())
		}
	})
	t.Run("list", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "b"), "")
		writeFile(t, filepath.Join(dir, "a"), "")
		if err := os.Mkdir(filepath.Join(dir, "c"), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		entries, err := local.ReadDir(t.Context(), dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if !slices.Equal(names, []string{"a", "b", "c"}) {
			t.Fatalf("ReadDir names = %q, want [a b c]", names)
		}
		if !entries[2].IsDir() {
			t.Fatalf("entry c is not a directory")
		}
	})
	t.Run("write", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "file")
		if err := local.WriteFile(t.Context(), path, []byte("a longer first write"), 0o600); err != nil {
			t.Fatalf("WriteFile to a missing file: %v", err)
		}
		if err := local.WriteFile(t.Context(), path, []byte("short"), 0o600); err != nil {
			t.Fatalf("WriteFile over a file: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if string(got) != "short" {
			t.Fatalf("file = %q, want the second write alone", got)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
		}
	})
	t.Run("symlink", func(t *testing.T) {
		t.Parallel()
		link := filepath.Join(t.TempDir(), "link")
		if err := local.Symlink(t.Context(), "target", link); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		target, err := os.Readlink(link)
		if err != nil {
			t.Fatalf("Readlink: %v", err)
		}
		if target != "target" {
			t.Fatalf("link points to %q, want %q", target, "target")
		}
		if err = local.Symlink(t.Context(), "other", link); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("Symlink over a link = %v, want ErrExist", err)
		}
	})
	t.Run("rename", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
		writeFile(t, from, "new")
		writeFile(t, to, "old")
		if err := local.Rename(t.Context(), from, to); err != nil {
			t.Fatalf("Rename over a file: %v", err)
		}
		got, err := os.ReadFile(to)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if string(got) != "new" {
			t.Fatalf("file = %q, want the renamed file's contents", got)
		}
		if err = local.Rename(t.Context(), from, to); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Rename of a missing file = %v, want ErrNotExist", err)
		}
	})
	t.Run("mkdir", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "a", "b", "c")
		if err := local.MkdirAll(t.Context(), path, 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if !info.IsDir() {
			t.Fatalf("MkdirAll made %s, which is not a directory", path)
		}
		if err = local.MkdirAll(t.Context(), path, 0o700); err != nil {
			t.Fatalf("MkdirAll of an existing directory: %v", err)
		}
	})
	t.Run("remove all", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		tree := filepath.Join(t.TempDir(), "tree")
		if err := os.MkdirAll(filepath.Join(tree, "sub"), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		writeFile(t, filepath.Join(tree, "sub", "file"), "")
		if err := local.RemoveAll(ctx, tree); err != nil {
			t.Fatalf("RemoveAll: %v", err)
		}
		if _, err := os.Lstat(tree); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Lstat after RemoveAll = %v, want ErrNotExist", err)
		}
		if err := local.RemoveAll(ctx, tree); err != nil {
			t.Fatalf("RemoveAll of a missing path: %v", err)
		}
	})
	t.Run("eval symlinks", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		writeFile(t, target, "")
		link := filepath.Join(dir, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		want, err := filepath.EvalSymlinks(target)
		if err != nil {
			t.Fatalf("EvalSymlinks of the target: %v", err)
		}
		got, err := local.EvalSymlinks(t.Context(), link)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}
		if got != want {
			t.Fatalf("EvalSymlinks = %q, want %q", got, want)
		}
	})
}

// gitInit makes an empty repository in a new directory and returns its path.
func gitInit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out, err := exec.CommandContext(t.Context(), "git", "init", "-q", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("git init %s: %v\n%s", dir, err, out)
	}
	return dir
}

// writeFile writes contents to path with mode 0600.
func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// makeFIFO makes a named pipe at path.
func makeFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, fifoMode); err != nil {
		t.Fatalf("mkfifo %s: %v", path, err)
	}
}

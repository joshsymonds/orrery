package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Command streams output so a batch can retain partial records on failure.
type Command struct {
	Argv, Env      []string
	Stdout, Stderr io.Writer
}

type Execute func(context.Context, Command) error

func local(root string) Execute {
	return func(ctx context.Context, command Command) error {
		if len(command.Argv) == 0 {
			return fmt.Errorf("empty command")
		}
		// Resolve project tools relative to the isolated checkout and bare
		// tool names on the development environment's PATH.
		name := command.Argv[0]
		if strings.ContainsRune(name, '/') && !filepath.IsAbs(name) {
			if !filepath.IsLocal(name) {
				return fmt.Errorf("nonlocal executable %q", name)
			}
			name = filepath.Join(root, name)
		}
		path, err := exec.LookPath(name)
		if err != nil {
			return fmt.Errorf("resolve executable: %w", err)
		}
		// Keep child processes out of the caller's tmux session. Require a
		// literal executable operand so env cannot parse it as an assignment.
		if !filepath.IsAbs(path) || strings.Contains(path, "=") {
			return fmt.Errorf("invalid executable operand %q", path)
		}
		cmd := exec.CommandContext(ctx, "env", "-u", "TMUX", "-u", "TMUX_PANE", "--")
		cmd.Args = append(cmd.Args, path)
		cmd.Args = append(cmd.Args, command.Argv[1:]...)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(), command.Env...)
		cmd.Stdout, cmd.Stderr = command.Stdout, command.Stderr
		if err = cmd.Run(); err != nil {
			return fmt.Errorf("run %s: %w", command.Argv[0], err)
		}
		return nil
	}
}

// execute is shared by discovery, the launch recheck and the batch. The
// reviewed reporter retains the private exchange outside the child namespace.
func (r *Request) execute() Execute {
	if r.Isolation == nil {
		return local(r.Root)
	}
	return func(ctx context.Context, command Command) (err error) {
		args, err := r.childArgs(command)
		if err != nil {
			return err
		}
		launcher := r.Isolation.Launcher
		root, err := os.OpenRoot(filepath.Dir(launcher))
		if err != nil {
			return fmt.Errorf("launcher root: %w", err)
		}
		defer func() { err = errors.Join(err, root.Close()) }()
		file, err := root.Open("bwrap")
		if err != nil {
			return fmt.Errorf("launcher: %w", err)
		}
		defer func() { err = errors.Join(err, file.Close()) }()
		data, err := io.ReadAll(file)
		if err != nil {
			return fmt.Errorf("measure child launcher: %w", err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != r.Isolation.SHA256 {
			return fmt.Errorf("child launcher changed")
		}
		cmd := exec.CommandContext(ctx, "/proc/self/fd/3")
		cmd.Args = append(cmd.Args, args...)
		cmd.ExtraFiles = []*os.File{file}
		cmd.Dir = r.Root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		cmd.Stdout, cmd.Stderr = command.Stdout, command.Stderr
		if err = cmd.Run(); err != nil {
			return fmt.Errorf("isolated %s: %w", command.Argv[0], err)
		}
		return nil
	}
}

const roBind = "--ro-bind"

func (r *Request) childArgs(command Command) ([]string, error) {
	if len(command.Argv) == 0 || !filepath.IsAbs(r.Isolation.Launcher) ||
		filepath.Clean(r.Isolation.Launcher) != r.Isolation.Launcher ||
		filepath.Base(r.Isolation.Launcher) != "bwrap" {
		return nil, fmt.Errorf("invalid isolation launcher or command")
	}
	gitFile := filepath.Join(r.Root, ".git")
	common, err := r.gitCommon()
	if err != nil {
		return nil, err
	}
	args := []string{
		"--unshare-all",
		"--unshare-user",
		"--disable-userns",
		"--cap-drop",
		"ALL",
		"--die-with-parent",
		"--new-session",
		"--clearenv",
		"--proc",
		"/proc",
		"--dev",
		"/dev",
		"--tmpfs",
		"/tmp",
		"--dir",
		"/tmp/home",
		"--setenv",
		"HOME",
		"/tmp/home",
		roBind,
		"/nix/store",
		"/nix/store",
		roBind,
		"/bin/sh",
		"/bin/sh",
		roBind,
		"/usr/bin/env",
		"/usr/bin/env",
		roBind,
		common,
		common,
		"--bind",
		r.Root,
		r.Root,
		roBind,
		gitFile,
		gitFile,
		"--chdir",
		r.Root,
	}
	args, err = r.bindScratch(args)
	if err != nil {
		return nil, err
	}
	args, err = bindToolchain(args)
	if err != nil {
		return nil, err
	}
	return r.childEnvironment(args, command)
}

func (r *Request) childEnvironment(args []string, command Command) ([]string, error) {
	for _, pair := range command.Env {
		name, value, found := strings.Cut(pair, "=")
		if !found {
			return nil, fmt.Errorf("invalid command environment")
		}
		if strings.HasPrefix(name, deliveryEnv) {
			index, parseErr := strconv.Atoi(strings.TrimPrefix(name, deliveryEnv))
			if parseErr != nil || index < 0 || index >= len(r.Delivery) ||
				r.Delivery[index].Repository == r.Pin.Repository ||
				value != r.peerDir(index) {
				return nil, fmt.Errorf("invalid peer mount")
			}
			args = append(args, roBind, value, value)
		}
		if name == "TMUX_TMPDIR" {
			if filepath.Dir(value) != "/tmp" || !strings.HasPrefix(filepath.Base(value), "orrery-tmux.") {
				return nil, fmt.Errorf("invalid socket directory")
			}
			args = append(args, "--bind", value, value)
		}
		args = append(args, "--setenv", name, value)
	}
	return append(append(args, "--"), command.Argv...), nil
}

func (r *Request) gitCommon() (dir string, err error) {
	root, err := os.OpenRoot(r.Root)
	if err != nil {
		return "", fmt.Errorf("worktree root: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	data, err := root.ReadFile(".git")
	if err != nil {
		return "", fmt.Errorf("worktree: %w", err)
	}
	git, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok || !filepath.IsAbs(git) || filepath.Clean(git) != git || filepath.Base(filepath.Dir(git)) != "worktrees" {
		return "", fmt.Errorf("expected detached worktree")
	}
	common := filepath.Dir(filepath.Dir(git))
	if filepath.Base(common) != ".git" {
		return "", fmt.Errorf("unsupported Git layout")
	}
	return common, nil
}

func (r *Request) bindScratch(args []string) ([]string, error) {
	// Only the private scratch directories created by the Go and schema
	// runners cross this boundary. Saved reports never enter a child mount.
	scratch, readErr := os.ReadDir(r.Artifacts)
	if readErr != nil {
		return nil, fmt.Errorf("output directories: %w", readErr)
	}
	for _, entry := range scratch {
		if entry.IsDir() && (strings.HasPrefix(entry.Name(), "breaking-") || strings.HasPrefix(entry.Name(), "go-")) {
			dir := filepath.Join(r.Artifacts, entry.Name())
			args = append(args, "--bind", dir, dir)
		}
	}
	return args, nil
}

func bindToolchain(args []string) ([]string, error) {
	var paths []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		resolved, e := filepath.EvalSymlinks(dir)
		if e == nil && strings.HasPrefix(resolved, "/nix/store/") {
			paths = append(paths, resolved)
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("missing isolated toolchain")
	}
	args = append(args, "--setenv", "PATH", strings.Join(paths, ":"))
	return args, nil
}

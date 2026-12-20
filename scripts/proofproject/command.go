package main

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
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
		cmd.Env = slices.DeleteFunc(
			cmd.Environ(),
			func(s string) bool { return strings.HasPrefix(s, "ORRERY_ARTIFACTS=") },
		)
		cmd.Env = append(cmd.Env, command.Env...)
		cmd.Stdout, cmd.Stderr = command.Stdout, command.Stderr
		if err = cmd.Run(); err != nil {
			return fmt.Errorf("run %s: %w", command.Argv[0], err)
		}
		return nil
	}
}

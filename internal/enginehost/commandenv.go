package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// commandArgv returns the run a command run executes on host from dir, and the top directory of the git work tree dir
// is in. The run is never looked up or evaluated here. It is argv, or when the project declares an env, env followed by
// argv, every word kept as it is, with no shell and no expansion. The project is the .orrery/project.toml at the HEAD
// of that work tree (see commandProjectEnv). A declared env[0] must be a path, and when no env is declared argv[0] must
// be one. A path is a name with a slash in it, absolute or relative to the directory, or hostexec.Orrery; a bare name
// is never looked up on PATH. Outside a git work tree there is no project, so the repository is "". On a refusal both
// results are nil and empty.
func commandArgv(
	ctx context.Context, host hostexec.Host, dir string, argv []string,
) (run []string, repository string, err error) {
	repository, err = commandRepository(ctx, host, dir)
	if err != nil {
		return nil, "", err
	}
	var env []string
	if repository != "" {
		env, err = commandProjectEnv(ctx, host, repository)
		if err != nil {
			return nil, "", err
		}
	}
	if len(argv) == 0 {
		return nil, "", fmt.Errorf("%w: the command names no program", ErrCommandRefused)
	}
	if len(env) > 0 {
		if !commandIsPath(env[0]) {
			return nil, "", fmt.Errorf(
				"%w: release.commands.env[0] %q must be a path, absolute or relative to the directory, or %s, "+
					"never a bare name looked up on PATH",
				ErrCommandRefused, env[0], hostexec.Orrery,
			)
		}
		return slices.Concat(env, argv), repository, nil
	}
	if !commandIsPath(argv[0]) {
		return nil, "", fmt.Errorf(
			"%w: argv[0] %q must be a path, absolute or relative to the directory, or %s, never a bare name looked up "+
				"on PATH. Input rejected, nothing started. Use an authorized path and submit again. To run a bare name, declare the argv it starts with as [release.commands] env in %s",
			ErrCommandRefused, argv[0], hostexec.Orrery, projectFileRel,
		)
	}
	return slices.Clone(argv), repository, nil
}

// commandIsPath reports whether program is a path a run may start with: hostexec.Orrery, or a name with a slash in it,
// which the run takes from its directory when it is relative. It is the rule gates meet as well (see gateProgram).
func commandIsPath(program string) bool {
	return program == hostexec.Orrery || strings.Contains(program, "/")
}

// commandRepository returns the top directory of the git work tree dir is in on host, or "" when dir is in none. git
// exits non-zero outside a work tree and inside a git directory, and that is no project. A git that cannot run on host
// is an error.
func commandRepository(ctx context.Context, host hostexec.Host, dir string) (string, error) {
	top, err := stepGit(ctx, host, dir, "rev-parse", "--show-toplevel")
	var gitErr *hostexec.GitError
	if errors.As(err, &gitErr) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find the work tree of %s: %w", dir, err)
	}
	return top, nil
}

// commandProjectEnv returns the env the project file at HEAD of repository declares under [release.commands], or nil
// when it declares none. The file is read at HEAD through baseReader, as ReadProjectRunners reads it, and never from
// the working tree. A HEAD that does not resolve, as in a work tree with no commit yet, holds no project file.
func commandProjectEnv(ctx context.Context, host hostexec.Host, repository string) ([]string, error) {
	head, err := stepGitResolve(ctx, host, repository, "HEAD")
	var gitErr *hostexec.GitError
	if errors.As(err, &gitErr) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve HEAD: %w", err)
	}
	return projectEnvAt(ctx, host, repository, head)
}

func projectEnvAt(ctx context.Context, host hostexec.Host, repository, revision string) ([]string, error) {
	data, found, err := baseReader(ctx, host, repository, revision)(projectFileRel)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	_, _, env, _, err := parseProjectReleaseEnv(data)
	if err != nil {
		return nil, err
	}
	return env, nil
}

// Start calls commandArgv with this signature. The assertion fixes it until Start lands.
var _ func(context.Context, hostexec.Host, string, []string) ([]string, string, error) = commandArgv

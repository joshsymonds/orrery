// Package hostexec is how engine code reaches git and the file system on one machine. A Host bundles the two; a Hosts
// resolves host names to Hosts. Local is the Host for this machine.
package hostexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// ErrUnknownHost means a Hosts has no Host under the name asked for.
var ErrUnknownHost = errors.New("hostexec: unknown host")

// ErrNotRegular means a path named by ReadRooted is not a regular file.
var ErrNotRegular = errors.New("hostexec: not a regular file")

// Host is one machine that steps and sessions run on: its git and its file system. Its methods are safe for concurrent
// use.
type Host interface {
	// Git runs git -C call.Dir call.Args... with that argv and no shell. It returns git's stdout exactly as git wrote
	// it, untrimmed, on success and on failure. When git ran and exited non-zero or was killed, Git returns a *GitError.
	// A git that could not start returns a wrapped error that is not a *GitError.
	Git(ctx context.Context, call GitCall) ([]byte, error)
	Files
}

// GitCall describes one git run on a Host.
type GitCall struct {
	// Dir is the repository git runs in, passed as git -C Dir.
	Dir string
	// Args are git's arguments after -C Dir. git runs with this argv and no shell.
	Args []string
	// Env is added to the host's environment for this run. Nil adds nothing.
	Env []string
	// Stdin is fed to git. Nil feeds git nothing.
	Stdin []byte
	// Remote marks a run that reaches a remote. Such a run sets GIT_TERMINAL_PROMPT=0, so git fails where it would
	// prompt for a login, and it runs in a process group of its own, which the end of ctx kills whole.
	Remote bool
	// WaitDelay bounds how long the run waits, after ctx ends, for git's output to finish, as exec.Cmd.WaitDelay does.
	// Zero waits without a bound.
	WaitDelay time.Duration
}

// GitError is the error Git returns when git ran and exited non-zero or was killed. Git returns it as a *GitError.
type GitError struct {
	// Args are the arguments git ran with, after -C Dir.
	Args []string
	// ExitCode is git's exit status, or -1 when a signal ended git.
	ExitCode int
	// Stdout is what git wrote to stdout, untrimmed.
	Stdout []byte
	// Stderr is what git wrote to stderr, untrimmed.
	Stderr []byte
	// Err is the cause the run reported, such as an *exec.ExitError.
	Err error
}

// Error reports the failed run as "git <Args joined by spaces>: <Err>: <Stderr with surrounding space trimmed>".
func (e *GitError) Error() string {
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, strings.TrimSpace(string(e.Stderr)))
}

// Unwrap returns Err, so errors.Is and errors.As reach the cause.
func (e *GitError) Unwrap() error {
	return e.Err
}

// Files is the file system on a Host. Every method takes ctx first. Its errors keep the fs semantics of the os function
// each names, so errors.Is(err, fs.ErrNotExist) holds for a missing path.
type Files interface {
	// ReadFile reads the file at path.
	ReadFile(ctx context.Context, path string) ([]byte, error)
	// ReadRooted reads the regular file name inside root. It opens name through an os.Root and follows no symlink. A
	// file that is not regular fails with an error matching ErrNotRegular.
	ReadRooted(ctx context.Context, root, name string) ([]byte, error)
	// Stat describes the file at path, following symlinks.
	Stat(ctx context.Context, path string) (fs.FileInfo, error)
	// Lstat describes the file at path without following a final symlink.
	Lstat(ctx context.Context, path string) (fs.FileInfo, error)
	// ReadDir lists the directory at path.
	ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error)
	// WriteFile writes data to the file at path, creating it with perm when it is missing.
	WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error
	// MkdirAll makes path and any missing parents of it.
	MkdirAll(ctx context.Context, path string, perm fs.FileMode) error
	// RemoveAll removes path and everything under it. A path that does not exist is not an error.
	RemoveAll(ctx context.Context, path string) error
	// EvalSymlinks returns path with every symlink in it resolved.
	EvalSymlinks(ctx context.Context, path string) (string, error)
}

// Hosts resolves host names to Hosts.
type Hosts interface {
	// Host returns the Host named name. A name that resolves to no Host fails with an error matching ErrUnknownHost.
	Host(name string) (Host, error)
}

// Map is a Hosts over a fixed set of named Hosts.
type Map map[string]Host

// Compile-time check that Map is a Hosts.
var _ Hosts = Map(nil)

// Host returns the Host named name. A name Map lacks fails with an error matching ErrUnknownHost that names it.
func (m Map) Host(name string) (Host, error) {
	host, ok := m[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownHost, name)
	}
	return host, nil
}

// LocalHosts returns the Hosts for this machine: every name resolves to one shared *Local.
func LocalHosts() Hosts {
	return localHosts{local: NewLocal()}
}

// localHosts resolves every name to one *Local.
type localHosts struct {
	local *Local
}

// Host returns the shared *Local, whatever name it is asked for.
func (h localHosts) Host(_ string) (Host, error) {
	return h.local, nil
}

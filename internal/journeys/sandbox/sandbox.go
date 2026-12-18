// Package sandbox runs a journey's runner in a private Linux world built by
// bubblewrap. The child sees the trusted runner and Orrery binaries, the tools'
// Nix closure and fresh disposable directories. It never sees the host root,
// the whole store, a home, credentials or a network beyond its own loopback.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Config names the trusted inputs of one sandboxed runner.
type Config struct {
	// Runner, CLI and Daemon are absolute host executables, mounted read-only as
	// /bin/journey, /bin/orrery and /bin/orreryd.
	Runner, CLI, Daemon string
	// Tools is a Nix buildEnv store path. Its bin directory follows /bin on PATH,
	// and its bin/bash is the child's /bin/sh and /bin/bash.
	Tools string
	// Closure is a closureInfo store-paths manifest, one store root per line,
	// listing Tools and everything the child may read from the store.
	Closure string
	// Args follow /bin/journey in the child's argv.
	Args []string
}

const (
	readOnlyBind = "--ro-bind"
	symlink      = "--symlink"
	tmpfs        = "--tmpfs"
	setenv       = "--setenv"
	workDir      = "/work"
	homeDir      = "/work/home"
	runtimeDir   = "/run/user"
	shell        = "/bin/bash"
	// childMarker tells the fixture it is inside this world. bubblewrap sets it after --clearenv, so no launcher's
	// environment can supply it and nothing in the child has to set it for itself.
	childMarker = "ORRERY_JOURNEY_CHILD"
	// The child's synthetic identity is never root, so PostgreSQL agrees to run.
	childName = "journey"
	childID   = "1000"
	// ExtraFiles[0] is descriptor 3 in bubblewrap, which copies and closes it.
	passwdFD   = "3"
	anyExecute = 0o111
)

var (
	errUnsafe = errors.New("unsafe journey sandbox input")
	// One top-level store entry: never the store itself, a dot entry such as
	// .links, or a path inside or outside an entry.
	storeRoot = regexp.MustCompile(`^/nix/store/[0-9a-df-np-sv-z]{32}-[A-Za-z0-9+._?=-]+$`)
)

// Command returns an unstarted bubblewrap process that runs /bin/journey with
// cfg.Args in a fresh world. It returns no command when an input is unsafe or
// bubblewrap is not on PATH. Canceling ctx kills bubblewrap, and with it every
// process in the world.
func Command(ctx context.Context, cfg Config) (*exec.Cmd, error) {
	binaries := []struct{ host, child string }{
		{cfg.Runner, "/bin/journey"}, {cfg.CLI, "/bin/orrery"}, {cfg.Daemon, "/bin/orreryd"},
	}
	var binds []string
	for _, bin := range binaries {
		if err := executable(bin.host); err != nil {
			return nil, err
		}
		binds = append(binds, readOnlyBind, bin.host, bin.child)
	}
	store, err := closureMounts(cfg.Closure, cfg.Tools)
	if err != nil {
		return nil, err
	}
	bash := filepath.Join(cfg.Tools, "bin", "bash")
	if bashErr := executable(bash); bashErr != nil {
		return nil, bashErr
	}
	// Nested user namespaces stay available: each fleet member enters its own
	// user and UTS namespaces with unshare.
	world := []string{
		"--unshare-user", "--uid", childID, "--gid", childID,
		"--unshare-pid", "--unshare-ipc", "--unshare-net", "--unshare-uts", "--unshare-cgroup",
		"--hostname", childName,
		"--cap-drop", "ALL", "--new-session", "--die-with-parent", "--clearenv",
		"--proc", "/proc", "--dev", "/dev",
		tmpfs, "/tmp", tmpfs, "/run", tmpfs, workDir,
		"--dir", runtimeDir, "--dir", homeDir, symlink, "/run", "/var/run",
		"--ro-bind-data", passwdFD, "/etc/passwd",
	}
	child := []string{
		symlink, bash, "/bin/sh", symlink, bash, shell,
		symlink, filepath.Join(cfg.Tools, "bin", "env"), "/usr/bin/env",
		"--remount-ro", "/",
		setenv, "PATH", "/bin:" + cfg.Tools + "/bin",
		setenv, "HOME", homeDir,
		setenv, "XDG_RUNTIME_DIR", runtimeDir,
		setenv, "SHELL", shell,
		// A race-enabled child otherwise sleeps a full second after its work.
		// Keep checking races and leave the parent test binary unchanged.
		setenv, "GORACE", "atexit_sleep_ms=0",
		setenv, childMarker, "1",
		"--chdir", workDir, "--", "/bin/journey",
	}
	//nolint:gosec // G204: bubblewrap runs with argv and no shell; every host path in it was checked above.
	cmd := exec.CommandContext(ctx, "bwrap", slices.Concat(world, store, binds, child, cfg.Args)...)
	if cmd.Err != nil {
		return nil, fmt.Errorf("find bubblewrap: %w", cmd.Err)
	}
	account, err := passwd()
	if err != nil {
		return nil, err
	}
	cmd.Dir, cmd.Env, cmd.ExtraFiles = "/", []string{}, []*os.File{account}
	// The command is returned unstarted, so the parent's read end lives until ctx
	// ends. By then bubblewrap has copied it, or the cancelled ctx is killing it.
	context.AfterFunc(ctx, func() { _ = account.Close() })
	return cmd, nil
}

func executable(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: binary %q is not an absolute path", errUnsafe, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("trusted binary: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&anyExecute == 0 {
		return fmt.Errorf("%w: %s is not an executable file", errUnsafe, path)
	}
	return nil
}

// closureMounts returns the store roots the manifest lists, read-only at their
// own paths, and requires tools among them.
func closureMounts(manifest, tools string) ([]string, error) {
	if !storeRoot.MatchString(tools) {
		return nil, fmt.Errorf("%w: tools %q is not a Nix store root", errUnsafe, tools)
	}
	if !filepath.IsAbs(manifest) {
		return nil, fmt.Errorf("%w: closure manifest %q is not an absolute path", errUnsafe, manifest)
	}
	data, err := os.ReadFile(filepath.Clean(manifest))
	if err != nil {
		return nil, fmt.Errorf("read closure manifest: %w", err)
	}
	var args []string
	seen := map[string]bool{}
	for line := range strings.Lines(string(data)) {
		root := strings.TrimSpace(line)
		if root == "" || seen[root] {
			continue
		}
		if !storeRoot.MatchString(root) {
			return nil, fmt.Errorf("%w: closure manifest lists %q, not a Nix store root", errUnsafe, root)
		}
		seen[root] = true
		mount, mountErr := storeMount(root)
		if mountErr != nil {
			return nil, mountErr
		}
		args = append(args, mount...)
	}
	if !seen[tools] {
		return nil, fmt.Errorf("%w: closure manifest %s does not list tools %s", errUnsafe, manifest, tools)
	}
	return args, nil
}

// storeMount recreates a symlinked root rather than binding it, since a bind
// would follow the link to wherever it points on the host.
func storeMount(root string) ([]string, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, fmt.Errorf("closure root: %w", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return []string{readOnlyBind, root, root}, nil
	}
	target, err := os.Readlink(root)
	if err != nil {
		return nil, fmt.Errorf("closure root: %w", err)
	}
	return []string{symlink, target, root}, nil
}

// passwd names the child's uid with its home, because PostgreSQL's initdb
// refuses an effective uid it cannot look up.
func passwd() (*os.File, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create passwd pipe: %w", err)
	}
	entry := strings.Join([]string{childName, "x", childID, childID, childName, homeDir, shell}, ":")
	_, err = write.WriteString(entry + "\n")
	if err = errors.Join(err, write.Close()); err != nil {
		return nil, errors.Join(fmt.Errorf("write passwd: %w", err), read.Close())
	}
	return read, nil
}

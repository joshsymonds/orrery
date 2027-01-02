package providercli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/vada/internal/roles"
)

// Use the executable shipped alongside Vada, or PATH for source builds.
func bubblewrap() string {
	if exe, err := os.Executable(); err == nil {
		path := filepath.Join(filepath.Dir(exe), "..", "libexec", "vada", "bwrap")
		if _, statErr := os.Stat(path); statErr == nil {
			return path
		}
	}
	return "bwrap"
}

// The CLI must be able to allocate its own PTYs without access to the
// user's terminals. A read-only mount namespace also lets Muse create its
// inner command sandbox, which an inherited Landlock filesystem rule prevents.
func (c Config) readerArgs(ctx context.Context, tmp string, args []string) ([]string, error) {
	wrap := []string{"--die-with-parent", "--new-session", "--unshare-pid", "--unshare-ipc", "--unshare-uts",
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc",
		"--bind", c.Home, c.Home, "--bind", tmp, tmp}
	if c.Harness == roles.HarnessMuse {
		roots, err := c.museRoots(ctx)
		if err != nil {
			return nil, err
		}
		for i, root := range roots {
			lower := filepath.Join(tmp, fmt.Sprintf("mounts-%d", i))
			if mountErr := museMounts(root, lower); mountErr != nil {
				return nil, mountErr
			}
			wrap = append(wrap, "--overlay-src", lower, "--overlay-src", root, "--ro-overlay", root)
		}
		args = append(args, "--sandbox-network", "restricted")
	}
	wrap = append(wrap, "--chdir", c.Dir, "--", c.Binary)
	return append(wrap, args...), nil
}

// Muse protects metadata in both the checkout and the linked Git directories.
// It normally creates missing mount points on disk. Supply those in a lower,
// read-only layer so no directory or placeholder ever enters the repository.
func museMounts(root, lower string) error {
	if err := os.Mkdir(lower, 0700); err != nil {
		return fmt.Errorf("prepare Muse overlay: %w", err)
	}
	for _, name := range []string{".agents", ".eden", ".hg", ".jj", ".muse", ".sl", ".svn"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			continue
		}
		// Empty directories are treated as unfinished mounts by Muse.
		if err := os.MkdirAll(filepath.Join(lower, name, ".empty"), 0700); err != nil {
			return fmt.Errorf("prepare Muse mount points: %w", err)
		}
	}
	return nil
}

func (c Config) museRoots(ctx context.Context) ([]string, error) {
	dir, err := filepath.EvalSymlinks(c.Dir)
	if err != nil {
		return nil, fmt.Errorf("resolve Muse checkout: %w", err)
	}
	roots := []string{dir}
	if _, err = os.Stat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		return roots, nil
	}
	cmd := exec.CommandContext(
		ctx,
		"git",
		"rev-parse",
		"--path-format=absolute",
		"--git-common-dir",
		"--absolute-git-dir",
	)
	cmd.Dir = dir
	cmd.Env = c.Env()
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("resolve Muse Git directories: %w", err)
	}
	common, admin, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if !ok || !filepath.IsAbs(common) || !filepath.IsAbs(admin) || strings.Contains(admin, "\n") {
		return nil, fmt.Errorf("invalid Muse Git directories")
	}
	roots = append(roots, common)
	if admin != common {
		roots = append(roots, admin)
	}
	return roots, nil
}

package workspace

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// LinkedProject checks a linked checkout's registration on its own host.
// If expected is set, only inspect administrative files in that project.
// Only a missing checkout marker returns fs.ErrNotExist to an ancestor search.
func LinkedProject(ctx context.Context, files hostexec.Files, root, expected string) (string, error) {
	common := ""
	if expected != "" {
		common = filepath.Join(expected, ".git")
	}
	_, verified, err := registrationAt(ctx, files, root, common)
	if err != nil {
		return "", err
	}
	if filepath.Base(verified) != ".git" {
		return "", ErrNotWorkspace
	}
	return filepath.Dir(verified), nil
}

func registrationAt(ctx context.Context, files hostexec.Files, root, expected string) (string, string, error) {
	admin, err := gitPath(ctx, files, root, ".git", "gitdir: ")
	if err != nil {
		return "", "", err
	}
	parent := filepath.Dir(admin)
	common := filepath.Dir(parent)
	if filepath.Base(parent) != "worktrees" || expected != "" && common != expected {
		return "", "", ErrNotWorkspace
	}
	back, err := gitPath(ctx, files, admin, "gitdir", "")
	if err != nil || back != filepath.Join(root, ".git") {
		return "", "", ErrNotWorkspace
	}
	actual, err := gitPath(ctx, files, admin, "commondir", "")
	if err != nil || actual != common {
		return "", "", ErrNotWorkspace
	}
	return admin, common, nil
}

func readPath(name, prefix string) (string, bool) {
	path, err := gitPath(context.Background(), hostexec.NewLocal(), filepath.Dir(name), filepath.Base(name), prefix)
	return path, err == nil
}

// Git writes absolute paths or paths relative to the containing directory.
// Bound reads at the source, including before a node sends its reply.
func gitPath(ctx context.Context, files hostexec.Files, dir, name, prefix string) (string, error) {
	const limit = 8192
	var data []byte
	var err error
	switch f := files.(type) {
	case *hostexec.Local:
		data, err = f.ReadRootedLimit(dir, name, limit)
	case interface {
		ReadRootedBounded(context.Context, string, string, uint32) ([]byte, error)
	}:
		data, err = f.ReadRootedBounded(ctx, dir, name, limit)
	default:
		return "", ErrNotWorkspace
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", fs.ErrNotExist
	}
	target, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), prefix)
	if err != nil || !ok || target == "" || len(data) > limit {
		return "", ErrNotWorkspace
	}
	if !filepath.IsAbs(target) {
		target = dir + string(filepath.Separator) + target
	}
	path, err := files.EvalSymlinks(ctx, target)
	if err != nil {
		return "", ErrNotWorkspace
	}
	return path, nil
}

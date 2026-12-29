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
	read := func(dir, name, prefix string) (string, error) { return gitPath(ctx, files, dir, name, prefix) }
	_, verified, err := registrationAt(read, root, common)
	if err != nil {
		return "", err
	}
	if filepath.Base(verified) != ".git" {
		return "", ErrNotWorkspace
	}
	return filepath.Dir(verified), nil
}

func registrationAt(read func(string, string, string) (string, error), root, expected string) (string, string, error) {
	admin, err := read(root, ".git", "gitdir: ")
	if err != nil {
		return "", "", err
	}
	parent := filepath.Dir(admin)
	common := filepath.Dir(parent)
	if filepath.Base(parent) != "worktrees" || expected != "" && common != expected {
		return "", "", ErrNotWorkspace
	}
	back, err := read(admin, "gitdir", "")
	if err != nil || back != filepath.Join(root, ".git") {
		return "", "", ErrNotWorkspace
	}
	actual, err := read(admin, "commondir", "")
	if err != nil || actual != common {
		return "", "", ErrNotWorkspace
	}
	return admin, common, nil
}

func readPath(name, prefix string) (string, bool) {
	path, err := localGitPath(filepath.Dir(name), filepath.Base(name), prefix)
	return path, err == nil
}

// Git writes absolute paths or paths relative to the containing directory.
// Bound reads at the source, including before a node sends its reply.
const gitPathLimit = 8192

func localGitPath(dir, name, prefix string) (string, error) {
	data, err := hostexec.NewLocal().ReadRootedLimit(dir, name, gitPathLimit)
	return resolveGitPath(dir, prefix, data, err, filepath.EvalSymlinks)
}

func gitPath(ctx context.Context, files hostexec.Files, dir, name, prefix string) (string, error) {
	if _, ok := files.(*hostexec.Local); ok {
		return localGitPath(dir, name, prefix)
	}
	f, ok := files.(interface {
		ReadRootedBounded(context.Context, string, string, uint32) ([]byte, error)
	})
	if !ok {
		return "", ErrNotWorkspace
	}
	data, err := f.ReadRootedBounded(ctx, dir, name, gitPathLimit)
	return resolveGitPath(
		dir,
		prefix,
		data,
		err,
		func(path string) (string, error) { return files.EvalSymlinks(ctx, path) },
	)
}

// GitPathTarget reads a Git directory pointer without collapsing symlinks
// or parents. A checkout monitor needs the exact route Git will traverse.
func GitPathTarget(file, prefix string) (string, error) {
	data, err := hostexec.NewLocal().ReadRootedLimit(filepath.Dir(file), filepath.Base(file), gitPathLimit)
	target, err := gitPathTarget(prefix, data, err)
	return strings.TrimRight(target, "\r\n"), err
}

func gitPathTarget(prefix string, data []byte, err error) (string, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return "", fs.ErrNotExist
	}
	target, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), prefix)
	if err != nil || !ok || target == "" || len(data) > gitPathLimit {
		return "", ErrNotWorkspace
	}
	return target, nil
}

func resolveGitPath(dir, prefix string, data []byte, err error, resolve func(string) (string, error)) (string, error) {
	target, err := gitPathTarget(prefix, data, err)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		target = dir + string(filepath.Separator) + target
	}
	path, err := resolve(target)
	if err != nil {
		return "", ErrNotWorkspace
	}
	return path, nil
}

package verify

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type git struct {
	dir, objects string
}

func (g git) run(ctx context.Context, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// #nosec G204 -- fixed git subcommands, validated commit ID, patches supplied on stdin.
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-lazy-fetch"}, args...)...)
	cmd.Dir = g.dir
	cmd.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_ALLOW_PROTOCOL=", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(g.dir)}
	if g.objects != "" {
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+g.objects)
	}
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("verifier git operation failed")
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// Git parses both patches against a private index. Only the source object
// database is shared. No checkout, hooks, filters or config come from repo.
func prepare(ctx context.Context, tmp, repo, rev, target, hidden, patch string) (string, string, error) {
	dir, err := filepath.Abs(repo)
	if err != nil || repo == "" {
		return "", "", errors.New("invalid repository")
	}
	objects, err := (git{dir: dir}).run(ctx, "", "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil || !filepath.IsAbs(objects) || strings.ContainsAny(objects, ":\n") {
		return "", "", errors.New("cannot locate repository objects")
	}
	g := git{dir: tmp}
	if _, err = g.run(ctx, "", "init", "--quiet", "--template="); err != nil {
		return "", "", err
	}
	g.objects = objects
	kind, err := g.run(ctx, "", "cat-file", "-t", rev)
	if err != nil || kind != "commit" {
		return "", "", errors.New("pinned commit unavailable")
	}
	base, candidate := filepath.Join(tmp, "base"), filepath.Join(tmp, "candidate")
	if stageErr := g.stage(ctx, rev, target, hidden, "", base); stageErr != nil {
		return "", "", stageErr
	}
	if patch == "" {
		// Every gate gets a fresh sandbox and the sources are read-only.
		return base, base, nil
	}
	if stageErr := g.stage(ctx, rev, target, hidden, patch, candidate); stageErr != nil {
		return "", "", stageErr
	}
	return base, candidate, nil
}

func (g git) stage(ctx context.Context, rev, target, hidden, patch, tree string) error {
	if _, err := g.run(ctx, "", "read-tree", rev); err != nil {
		return err
	}
	if patch != "" {
		if _, err := g.run(ctx, patch, "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
			return errors.New("cannot apply candidate patch")
		}
		if err := g.changes(ctx, rev, ""); err != nil {
			return err
		}
	}
	if _, err := g.run(ctx, hidden, "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
		return errors.New("cannot apply hidden verifier")
	}
	if patch == "" {
		if err := g.changes(ctx, rev, target); err != nil {
			return err
		}
	}
	if _, err := g.run(ctx, "", "checkout-index", "--all", "--prefix="+tree+"/"); err != nil {
		return err
	}
	return checkLinks(tree)
}

// The oracle adds tests in the approved package. Candidates may add their
// own tests but must leave existing tests and dependency selection intact.
func (g git) changes(ctx context.Context, rev, oracleTarget string) error {
	out, err := g.run(ctx, "", "diff-index", "--cached", "--no-renames", "--name-status", "-z", rev, "--")
	if err != nil {
		return err
	}
	if oracleTarget != "" && out == "" {
		return errors.New("empty verifier change")
	}
	for out != "" {
		status, rest, ok := strings.Cut(out, "\x00")
		name, tail, found := strings.Cut(rest, "\x00")
		if !ok || !found {
			return errors.New("invalid git change")
		}
		out = tail
		added := status == "A"
		test := strings.HasSuffix(name, "_test.go")
		if oracleTarget != "" {
			if !added || !test || filepath.Dir(name) != filepath.Clean(oracleTarget) {
				return errors.New("expected hidden test addition in target package")
			}
		} else if test && !added || protected(name) {
			return errors.New("test fixture or dependency changed")
		}
	}
	return nil
}

func protected(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		switch part {
		case "go.mod", "go.sum", "go.work", "go.work.sum", "vendor", "testdata", ".gitattributes", ".gitmodules":
			return true
		}
	}
	return false
}

func checkLinks(tree string) error {
	root, err := os.OpenRoot(tree)
	if err != nil {
		return errors.New("cannot open staged source")
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if _, statErr := root.Stat(name); statErr != nil {
				return errors.New("unsafe link")
			}
		}
		return nil
	})
	if root.Close() != nil || err != nil {
		return errors.New("unreadable tree or unsafe source link")
	}
	return nil
}

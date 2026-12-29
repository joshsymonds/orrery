// Package portable transfers Git workspaces between authorized hosts.
package portable

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Location names a repository root on a host.
type Location struct {
	Host hostexec.Host
	Dir  string
}

// run batches local Git plumbing in a fixed Git alias. Neither paths nor revisions
// are shell source. Git changes directory before invoking aliases, so restore
// the exact directory the node authorized. Remote gives cancellation the entire
// process group, including pack-objects.
func (l Location) run(ctx context.Context, input []byte, script string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("portable: %w", err)
	}
	if l.Host == nil || !filepath.IsAbs(l.Dir) || filepath.Clean(l.Dir) != l.Dir {
		return nil, fmt.Errorf("portable: expected an absolute clean host path, got %q", l.Dir)
	}
	const setup = `
cd "$1"
shift
unset GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_PREFIX GIT_SHALLOW_FILE
fail() { echo "$*" >&2; exit 1; }
`
	call := hostexec.GitCall{
		Dir:    l.Dir,
		Remote: true,
		Stdin:  input,
		Env: []string{
			"GIT_NO_LAZY_FETCH=1",
			"GIT_NO_REPLACE_OBJECTS=1",
			"GIT_GRAFT_FILE=/dev/null",
			"GIT_OPTIONAL_LOCKS=0",
		},
		Args: append(
			[]string{
				"-c",
				"core.hooksPath=/dev/null",
				"-c",
				"core.fsmonitor=false",
				"-c",
				"submodule.recurse=false",
				"-c",
				"advice.graftFileDeprecated=false",
				"-c",
				"alias.orrery-transfer=!sh -eu -c",
				"orrery-transfer",
				setup + script,
				"portable",
				l.Dir,
			},
			args...),
	}
	out, err := l.Host.Git(ctx, call)
	if ctx.Err() != nil {
		return nil, fmt.Errorf("portable: %w", ctx.Err())
	}
	if err != nil {
		return nil, fmt.Errorf("portable in %s: %w", l.Dir, err)
	}
	return out, nil
}

// Copy installs revision in a fresh repository. An empty revision includes HEAD and local edits.
func Copy(ctx context.Context, from, to Location, revision string) error {
	if to.Host == nil || !filepath.IsAbs(to.Dir) || filepath.Clean(to.Dir) != to.Dir || to.Dir == "/" {
		return fmt.Errorf("portable: invalid destination %q", to.Dir)
	}
	source := scratch(from)
	snap, err := source.capture(ctx, revision, true)
	if err != nil {
		return err
	}
	defer source.discard(ctx)
	info, err := to.Host.Lstat(ctx, to.Dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("portable: destination occupied: %s", to.Dir)
		}
		return snap.verify(ctx, to)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect destination: %w", err)
	}
	return snap.install(ctx, source, to)
}

func (snap snapshot) install(ctx context.Context, source area, to Location) (err error) {
	const privateDir = 0700
	const sha256Length = 64
	parent := Location{Host: to.Host, Dir: filepath.Dir(to.Dir)}
	if err = to.Host.MkdirAll(ctx, parent.Dir, privateDir); err != nil {
		return fmt.Errorf("create destination parent: %w", err)
	}
	stage := Location{Host: to.Host, Dir: filepath.Join(parent.Dir, ".orrery-"+rand.Text())}
	format := "sha1"
	if len(snap.head) == sha256Length {
		format = "sha256"
	}
	if _, err = parent.run(ctx, nil, `mkdir -m 700 -- "$1"
 git init -q --template= --object-format="$2" "$1"`, stage.Dir, format); err != nil {
		return err
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			err = errors.Join(err, stage.Host.RemoveAll(ctx, stage.Dir))
		}
	}()
	target := scratch(stage)
	if transferErr := transfer(ctx, source, target, snap, true); transferErr != nil {
		return transferErr
	}
	if _, err = stage.run(ctx, nil, restore, snap.head, snap.index, snap.work, snap.tags); err != nil {
		return err
	}
	if verifyErr := snap.verify(ctx, stage); verifyErr != nil {
		return verifyErr
	}
	_, err = parent.run(ctx, nil, `mv -nT -- "$1" "$2"
 test ! -e "$1" || fail "destination occupied: $2"`, stage.Dir, to.Dir)
	return err
}

// Retain pins revision and its history in an existing repository without checking it out.
func Retain(ctx context.Context, from, to Location, revision string) error {
	if revision == "" {
		return errors.New("portable: retain requires a commit")
	}
	source := scratch(from)
	snap, err := source.capture(ctx, revision, false)
	if err != nil {
		return err
	}
	defer source.discard(ctx)
	if transferErr := transfer(ctx, source, scratch(to), snap, false); transferErr != nil {
		return transferErr
	}
	_, err = to.run(ctx, nil, rootCheck+complete+`
 complete "$1" || fail "incomplete history: $1"
 ref=refs/orrery/retained/$1
 old=$(git rev-parse --verify -q "$ref" || :)
 test "$old" = "$1" || git update-ref --no-deref "$ref" "$1" ""`, snap.head)
	return err
}

type snapshot struct{ head, index, work, tags string }

func (snap snapshot) verify(ctx context.Context, to Location) error {
	marker, err := to.Host.ReadRooted(ctx, to.Dir, ".git/orrery-copy")
	if err != nil {
		return fmt.Errorf("portable: verify destination %s: %w", to.Dir, err)
	}
	if string(marker) != strings.Join([]string{snap.head, snap.index, snap.work}, " ")+"\n" {
		return fmt.Errorf("portable: unrelated destination %s", to.Dir)
	}
	check := scratch(to)
	got, err := check.capture(ctx, "", true)
	if err != nil {
		return err
	}
	defer check.discard(ctx)
	if got != snap {
		return fmt.Errorf("portable: workspace changed in %s", to.Dir)
	}
	_, err = to.run(ctx, nil, complete+`complete "$1" || fail "incomplete history: $1"`, snap.head)
	return err
}

const restore = `
 if test "$4" != -; then
   git cat-file blob "$4" > .git/orrery-tags
   git update-ref --stdin < .git/orrery-tags
 fi
 git update-ref --no-deref HEAD "$1"
 git read-tree "$3"
 tmp=.git
 git ls-files -z > "$tmp/paths"
` + checkAttributes + `
 rm -- "$tmp/paths" "$tmp/attrs"
 git checkout-index --all
 git read-tree "$2"
 echo "$1 $2 $3" > .git/orrery-copy
`

// RetainBranch stages only the branch selected by a project's shipping
// policy. Never reset a divergent controller branch or follow a symbolic ref.
func RetainBranch(ctx context.Context, from, to Location, ref string) (string, error) {
	if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/remotes/") {
		return "", fmt.Errorf("expected a shipping branch, got %q", ref)
	}
	data, err := from.run(ctx, nil, `
 git check-ref-format "$1"
 git show-ref --verify --hash "$1"`, ref)
	if err != nil {
		return "", err
	}
	head := strings.TrimSpace(string(data))
	if _, err = to.run(ctx, nil, `git cat-file -e "$1^{commit}"`, head); err != nil {
		if failure := Retain(ctx, from, to, head); failure != nil {
			return "", failure
		}
	}
	return head, nil
}

// AdvanceBranch checks the expected fast-forward before agreement. Only
// publication of a committed agreement may move the shared reference.
func AdvanceBranch(ctx context.Context, to Location, ref, head string, publish bool) error {
	if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/remotes/") {
		return errors.New("invalid retained branch")
	}
	_, err := to.run(ctx, nil, `
 git check-ref-format "$1"
 old=$(git show-ref --verify --hash "$1" 2>/dev/null || :)
 if test -n "$old"; then
   git merge-base --is-ancestor "$old" "$2" || fail "shipping branch diverged: $1"
 fi
 if test "$3" = true; then git update-ref --no-deref "$1" "$2" "$old"; fi`, ref, head, fmt.Sprint(publish))
	return err
}

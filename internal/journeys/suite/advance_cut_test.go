package suite

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

type advanceCut struct {
	moved, release *os.File
}

type refAdvance struct{ from, to string }

// The private checkout has no inherited hooks. Hold Git *after* the
// compare-and-swap but before the caller can see update-ref return.
func armAdvance(repo, kind string) (*advanceCut, error) {
	cut, err := openCut(filepath.Join(repo, ".git", "hooks"))
	if err != nil {
		return nil, err
	}
	script := advanceHook
	if kind == batchCut {
		// Let the take finish. The next advance must be the integrator's
		// resolution as measured independently by the reviewer and reflog.
		script = strings.Replace(script, "# select", `if mkdir "$dir/taken" 2>/dev/null; then continue; fi`, 1)
	}
	if err := installRefHook(repo, script); err != nil {
		return nil, errors.Join(err, cut.close())
	}
	return cut, nil
}

// openCut makes the pipes a held Git hook reports to and waits on.
func openCut(dir string) (*advanceCut, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	open := func(name string) (*os.File, error) {
		path := filepath.Join(dir, name)
		if err := unix.Mkfifo(path, 0600); err != nil {
			return nil, err
		}
		return os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	}
	moved, err := open("moved")
	if err != nil {
		return nil, err
	}
	release, err := open("release")
	if err != nil {
		return nil, errors.Join(err, moved.Close())
	}
	return &advanceCut{moved, release}, nil
}

func installRefHook(repo, script string) error {
	hooks := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0700); err != nil {
		return err
	}
	hook, err := os.OpenFile(filepath.Join(hooks, "reference-transaction"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = hook.WriteString(strings.ReplaceAll(script, "CHANGE_REF", build.BranchRef(director.ChangeID)))
	return errors.Join(err, hook.Close())
}

const advanceHook = `#!/usr/bin/env bash
set -eu
[[ $1 == committed ]] || exit 0
dir=$(dirname "$0")
while read -r old new ref; do
    [[ $ref == CHANGE_REF && $old != "$new" && $old != 0000000000000000000000000000000000000000 ]] || continue
    [[ $new != 0000000000000000000000000000000000000000 ]] || continue
    # select
    mkdir "$dir/claimed" 2>/dev/null || exit 0
    exec 3<>"$dir/release"
    printf '%s %s\n' "$old" "$new" >"$dir/moved"
    read -r reply <&3
done
`

func (c *advanceCut) close() error {
	_, err := c.release.WriteString("continue\n")
	return errors.Join(err, c.release.Close(), c.moved.Close())
}

func (c *advanceCut) observe(ctx context.Context) (refAdvance, error) {
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(c.moved).ReadString('\n')
		done <- result{line, err}
	}()
	select {
	case <-ctx.Done():
		return refAdvance{}, ctx.Err()
	case r := <-done:
		parts := strings.Fields(r.line)
		if r.err != nil || len(parts) != 2 || !findingCommitID.MatchString(parts[0]) ||
			!findingCommitID.MatchString(parts[1]) || parts[0] == parts[1] {
			return refAdvance{}, errors.New("missing Git advance")
		}
		return refAdvance{parts[0], parts[1]}, nil
	}
}

func TestAdvanceCutAfterGitBeforeAcknowledgement(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: repo, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "--template=", "--initial-branch=main")
	cut, err := armAdvance(repo, takeCut)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cut != nil {
			if closeErr := cut.close(); closeErr != nil {
				t.Error(closeErr)
			}
		}
	}()
	commit := func(msg string) string {
		git(
			"-c",
			"user.name=Fixture",
			"-c",
			"user.email=fixture@example.invalid",
			"commit",
			"-qm",
			msg,
			"--allow-empty",
		)
		return git("rev-parse", "HEAD")
	}
	ref := build.BranchRef(director.ChangeID)
	from := commit("base")
	git("update-ref", ref, from)
	to := commit("upstream")
	finished := make(chan error, 1)
	go func() {
		_, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"update-ref", ref, to, from}})
		finished <- err
		cancel()
	}()
	got, err := cut.observe(ctx)
	if err != nil || got != (refAdvance{from, to}) || git("rev-parse", ref) != to {
		t.Fatalf("expected committed ref before acknowledgement, got %+v, %v", got, err)
	}
	if err = cut.close(); err != nil {
		t.Fatalf("release Git: %v", err)
	}
	cut = nil
	if err = <-finished; err != nil {
		t.Fatal(err)
	}
}

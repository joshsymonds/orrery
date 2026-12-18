package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
)

// fanoutHost runs git in the world at home as the fixture does: with the world's home and PATH, and no system or
// global configuration. go runs in this process's environment, which holds the Go toolchain's caches.
func fanoutHost(home string) *hostexec.Local {
	return &hostexec.Local{Environ: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	}}
}

func fanoutGitIn(ctx context.Context, host *hostexec.Local, dir string, args ...string) (string, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: dir, Args: args})
	return strings.TrimSpace(string(out)), err
}

// fanoutRecord enables rerere in the project at repo and records there a resolution of the dependents' exact
// conflict that keeps only fanoutFormal's line, then reports fanoutRecorded with the resolutions rerere holds.
func fanoutRecord(ctx context.Context, rec journeys.Recorder, repo string) error {
	host := fanoutHost(filepath.Dir(repo))
	err := fanoutRerere(ctx, host, repo)
	entries, countErr := fanoutResolutions(ctx, host, repo)
	data, encodeErr := json.Marshal(fanoutFact{Path: fanoutPath, Entries: entries})
	if err = errors.Join(err, countErr, encodeErr); err == nil && entries == 0 {
		err = errors.New("fanout: rerere recorded no resolution")
	}
	e := journeys.Event{Source: "observer", Kind: journeys.Command, Name: fanoutRecorded, Phase: "end", Data: data}
	e.Outcome = "ok"
	if err != nil {
		e.Outcome = "failed"
	}
	rec.Emit(e)
	return err
}

// fanoutRerere replays the dependents' conflict in a scratch worktree of repo: an empty table, then fanoutFormal's
// table merged into fanoutBrief's. It resolves the conflict to fanoutPrior, records that with git rerere, aborts the
// merge and removes the worktree, leaving only the resolution and the rerere configuration in repo.
func fanoutRerere(ctx context.Context, host *hostexec.Local, repo string) (err error) {
	for _, key := range []string{"rerere.enabled", "rerere.autoupdate"} {
		if _, err = fanoutGitIn(ctx, host, repo, "config", key, "true"); err != nil {
			return err
		}
	}
	scratch, err := os.MkdirTemp(filepath.Dir(repo), "fanout-rerere-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	dir := filepath.Join(scratch, "worktree")
	if _, err = fanoutGitIn(ctx, host, repo, "worktree", "add", "--quiet", "--detach", dir, "HEAD"); err != nil {
		return err
	}
	defer func() {
		_, removeErr := fanoutGitIn(ctx, host, repo, "worktree", "remove", "--force", dir)
		err = errors.Join(err, removeErr)
	}()
	git := func(args ...string) (string, error) { return fanoutGitIn(ctx, host, dir, args...) }
	write := func(content string) error {
		return os.WriteFile(filepath.Join(dir, fanoutPath), []byte(content), 0o600)
	}
	commit := func(content string) (string, error) {
		if writeErr := write(content); writeErr != nil {
			return "", writeErr
		}
		if _, addErr := git("add", "--", fanoutPath); addErr != nil {
			return "", addErr
		}
		if _, commitErr := git("commit", "--quiet", "--message", "Replay the audiences conflict"); commitErr != nil {
			return "", commitErr
		}
		return git("rev-parse", "HEAD")
	}
	base, err := commit(fanoutTable())
	if err != nil {
		return err
	}
	formal, err := commit(fanoutPrior())
	if err != nil {
		return err
	}
	if _, err = git("checkout", "--quiet", "--detach", base); err != nil {
		return err
	}
	if _, err = commit(fanoutTable(fanoutAudiences()[1].entry())); err != nil {
		return err
	}
	_, err = git("-c", "merge.conflictStyle=zdiff3", "merge", "--quiet", "--no-ff", "--no-commit", formal)
	var conflict *hostexec.GitError
	if !errors.As(err, &conflict) || conflict.ExitCode != 1 {
		return errors.Join(err, errors.New("fanout: the replayed merge did not conflict"))
	}
	if writeErr := write(fanoutPrior()); writeErr != nil {
		return writeErr
	}
	if _, err = git("rerere"); err != nil {
		return err
	}
	_, err = git("merge", "--abort")
	return err
}

// fanoutResolutions counts the resolutions in repo's rerere cache: its entries that hold a postimage.
func fanoutResolutions(ctx context.Context, host *hostexec.Local, repo string) (int, error) {
	common, err := fanoutGitIn(ctx, host, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return 0, err
	}
	cache := filepath.Join(common, "rr-cache")
	entries, err := os.ReadDir(cache)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, entry := range entries {
		if _, statErr := os.Stat(filepath.Join(cache, entry.Name(), "postimage")); statErr == nil {
			n++
		}
	}
	return n, nil
}

// fanoutOwner runs actor while the owner watches the dependents' writers: once both hold, it reports fanoutWriters
// met, which releases them; when actor ends first, it reports unmet.
func fanoutOwner(
	ctx context.Context, rec journeys.Recorder, actor func(context.Context, journeys.Recorder) error,
) error {
	watch, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		holds := 0
		_, err := rec.Await(watch, func(e journeys.Event) bool {
			if e.Kind == journeys.Barrier && e.Name == fanoutWriters && e.Phase == "hold" {
				holds++
			}
			return holds == len(fanoutDependents())
		})
		phase := "met"
		if err != nil {
			phase = "unmet"
		}
		rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: fanoutWriters, Phase: phase})
	}()
	err := actor(ctx, rec)
	stop()
	<-done
	return err
}

// fanoutCombine runs every Go test of the released revision in a fresh clone of origin's published branch and
// reports fanoutCombined with the tests that passed. It fails unless all of fanoutTests pass.
func fanoutCombine(ctx context.Context, rec journeys.Recorder, rt *runtime) error {
	r, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	rev := fulfilledRevision(r)
	if rev == "" {
		return errors.New("fanout: the delivery has no released revision")
	}
	passed, err := fanoutReleased(ctx, filepath.Dir(rt.Repo), rev)
	data, encodeErr := json.Marshal(fanoutFact{Commit: rev, Passed: passed})
	if err = errors.Join(err, encodeErr); err == nil && len(passed) != len(fanoutTests()) {
		err = fmt.Errorf("fanout: the released revision passes %v of %v", passed, fanoutTests())
	}
	e := journeys.Event{Source: "observer", Kind: journeys.Proof, Name: fanoutCombined, Phase: "end", Data: data}
	e.Outcome = "ok"
	if err != nil {
		e.Outcome = "failed"
	}
	rec.Emit(e)
	return err
}

// fanoutReleased clones origin's published branch afresh under home, requires its HEAD to be rev, runs go test there
// and returns which of fanoutTests passed. A failing run still reports the tests that passed.
func fanoutReleased(ctx context.Context, home, rev string) (passed []string, err error) {
	host := fanoutHost(home)
	dir, err := os.MkdirTemp(home, "fanout-released-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	clone := filepath.Join(dir, "checkout")
	if _, err = host.Git(ctx, hostexec.GitCall{Dir: dir, Remote: true, Args: []string{
		"clone", "-q", "--no-local", "--template=", "--branch", "published", "--",
		filepath.Join(home, "origin.git"), clone,
	}}); err != nil {
		return nil, err
	}
	head, err := fanoutGitIn(ctx, host, clone, "rev-parse", "HEAD")
	if err != nil || head != rev {
		return nil, errors.Join(err, errors.New("fanout: published is not the released revision"))
	}
	argv := []string{"go", "test", "-count=1", "-json", "."}
	out, err := host.Command(ctx, hostexec.CommandCall{Dir: clone, Argv: argv})
	// A failing test exits non-zero; the stream still says which tests passed, and the caller requires all of them.
	var failed *hostexec.CommandError
	if errors.As(err, &failed) {
		out, err = failed.Stdout, nil
	}
	if err != nil {
		return nil, err
	}
	for line := range bytes.Lines(out) {
		var event struct{ Action, Test string }
		if json.Unmarshal(line, &event) != nil || event.Action != "pass" {
			continue
		}
		if slices.Contains(fanoutTests(), event.Test) && !slices.Contains(passed, event.Test) {
			passed = append(passed, event.Test)
		}
	}
	return passed, nil
}

package suite

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The repair-review case's observer (findingCase): it runs each writer commit afresh, outside every participant, and
// reads the fulfilled delivery after publication.
const (
	// findingHome is the world's HOME, under which the observer exports each commit it runs.
	findingHome = "/work/home"
	// findingDirMode and findingFileMode are the least modes the observer's export is written with.
	findingDirMode  = 0o700
	findingFileMode = 0o600
)

var findingCommitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// observe runs the commit the writer's return raw names afresh and records the run as name.
func (f *findingPlay) observe(ctx context.Context, t *turn, name, base string, raw []byte) (findingRun, error) {
	var ret struct {
		Commit string `json:"commit"`
	}
	if err := json.Unmarshal(raw, &ret); err != nil {
		return findingRun{}, fmt.Errorf("finding: the writer's return: %w", err)
	}
	run, err := findingObserve(ctx, f.d.rt.Repo, base, ret.Commit)
	if err != nil {
		return findingRun{}, err
	}
	data, err := json.Marshal(run)
	if err != nil {
		return findingRun{}, err
	}
	t.rec.Emit(journeys.Event{
		Source: "observer", Kind: journeys.Proof, Name: name, Phase: "end", Outcome: "ok", Data: data,
	})
	return run, nil
}

// findingGitHost runs git with only the world's HOME and PATH, so no host configuration, identity or hook applies.
func findingGitHost() *hostexec.Local {
	return &hostexec.Local{Environ: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + findingHome,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	}}
}

// findingObserve exports commit from repo into a new directory outside every participant, runs the module's tests
// there and the program built there, and returns what it saw. A failed go test is a run whose Test is false; anything
// else that keeps the observation from completing is an error.
func findingObserve(ctx context.Context, repo, base, commit string) (run findingRun, err error) {
	if !findingCommitID.MatchString(base) || !findingCommitID.MatchString(commit) {
		return findingRun{}, errors.New("finding: the observed revisions are not full commit ids")
	}
	dir, err := os.MkdirTemp(findingHome, "finding-")
	if err != nil {
		return findingRun{}, fmt.Errorf("finding: observation directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("finding: remove the observation: %w", removeErr))
		}
	}()
	export, err := findingGitHost().Git(ctx, hostexec.GitCall{
		Dir: repo, Args: []string{"archive", "--format=tar", commit},
	})
	if err != nil {
		return findingRun{}, fmt.Errorf("finding: export %s: %w", commit, err)
	}
	checkout, bin := filepath.Join(dir, "checkout"), filepath.Join(dir, "greeting")
	if err := findingExtract(export, checkout); err != nil {
		return findingRun{}, err
	}
	host := hostexec.NewLocal()
	stream, err := host.Command(ctx, hostexec.CommandCall{
		Dir: checkout, Argv: []string{"go", "test", "-count=1", "-json", "."},
	})
	var failed *hostexec.CommandError
	if err != nil && (!errors.As(err, &failed) || ctx.Err() != nil) {
		return findingRun{}, fmt.Errorf("finding: go test at %s: %w", commit, err)
	}
	run = findingRun{Base: base, Commit: commit, Test: err == nil && findingPassed(stream)}
	if _, err = host.Command(ctx, hostexec.CommandCall{
		Dir: checkout, Argv: []string{"go", "build", "-buildvcs=false", "-o", bin, "."},
	}); err != nil {
		return findingRun{}, fmt.Errorf("finding: go build at %s: %w", commit, err)
	}
	printed, err := host.Command(ctx, hostexec.CommandCall{Dir: checkout, Argv: []string{bin}})
	if err != nil {
		return findingRun{}, fmt.Errorf("finding: run the program built at %s: %w", commit, err)
	}
	run.Output = string(printed)
	return run, nil
}

// findingExtract writes the files of export, a git archive tar, under dir, which it creates.
func findingExtract(export []byte, dir string) (err error) {
	if err = os.Mkdir(dir, findingDirMode); err != nil {
		return fmt.Errorf("finding: checkout directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("finding: checkout directory: %w", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("finding: close the checkout: %w", closeErr))
		}
	}()
	files := tar.NewReader(bytes.NewReader(export))
	for {
		h, nextErr := files.Next()
		if errors.Is(nextErr, io.EOF) {
			return nil
		}
		if nextErr != nil {
			return fmt.Errorf("finding: read the export: %w", nextErr)
		}
		name := filepath.FromSlash(strings.TrimSuffix(h.Name, "/"))
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeDir:
			err = root.MkdirAll(name, findingDirMode)
		case tar.TypeReg:
			err = root.MkdirAll(filepath.Dir(name), findingDirMode)
			if err == nil {
				var data []byte
				if data, err = io.ReadAll(files); err == nil {
					err = root.WriteFile(name, data, h.FileInfo().Mode().Perm()|findingFileMode)
				}
			}
		default:
			err = errors.New("it is neither a file nor a directory")
		}
		if err != nil {
			return fmt.Errorf("finding: export %s: %w", h.Name, err)
		}
	}
}

// findingPassed reports whether a go test -json stream shows TestGreeting passing.
func findingPassed(stream []byte) bool {
	for line := range bytes.Lines(stream) {
		var event struct {
			Action string `json:"Action"`
			Test   string `json:"Test"`
		}
		if json.Unmarshal(line, &event) == nil && event.Test == workflow.TestName && event.Action == "pass" {
			return true
		}
	}
	return false
}

// replaced reads the fulfilled delivery after publication: the released revision of the Change, the revision of each
// proof its verdicts cite, and whether the released revision contains the correcting commit.
func (f *findingPlay) replaced(ctx context.Context, rec journeys.Recorder) error {
	r, err := owner.Read(ctx, f.d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	f.mu.Lock()
	rep := findingReplacement{Seeded: f.seeded.Commit, Corrected: f.fixed.Commit}
	f.mu.Unlock()
	for _, change := range r.GetPlan().GetChanges() {
		if change.GetId() == director.ChangeID {
			rep.Released = change.GetReleasedRevision()
		}
	}
	for _, req := range r.GetRequirements() {
		for _, id := range req.GetVerdict().GetRuns() {
			found := false
			for _, p := range req.GetEvidence() {
				if p.GetRun() == id {
					rep.Cited, found = append(rep.Cited, p.GetRevision()), true
				}
			}
			if !found {
				rep.Cited = append(rep.Cited, "")
			}
		}
	}
	if rep.Descends, err = findingDescends(ctx, f.d.rt.Repo, rep.Corrected, rep.Released); err != nil {
		return err
	}
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{
		Source: "observer", Kind: journeys.Proof, Name: findingReplaced, Phase: "end", Outcome: "ok", Data: data,
	})
	return nil
}

// findingDescends reports whether released contains commit in repo. Either one missing contains nothing.
func findingDescends(ctx context.Context, repo, commit, released string) (bool, error) {
	if !findingCommitID.MatchString(commit) || !findingCommitID.MatchString(released) {
		return false, nil
	}
	_, err := findingGitHost().Git(ctx, hostexec.GitCall{
		Dir: repo, Args: []string{"merge-base", "--is-ancestor", commit, released},
	})
	var gitErr *hostexec.GitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &gitErr) && gitErr.ExitCode == 1:
		return false, nil
	}
	return false, fmt.Errorf("finding: whether %s contains %s: %w", released, commit, err)
}

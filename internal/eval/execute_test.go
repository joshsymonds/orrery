package eval

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/native"
)

func TestRealLinkedAssignment(t *testing.T) {
	repo := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(
			os.Environ(),
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=test",
			"GIT_COMMITTER_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.test",
			"GIT_COMMITTER_EMAIL=test@example.test",
		)
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, data, err)
		}
		return strings.TrimSpace(string(data))
	}
	git(repo, "init", "-q")
	git(repo, "commit", "--allow-empty", "-qm", "base")
	rev := git(repo, "rev-parse", "HEAD")
	var s study
	s.cfg.Trees = t.TempDir()
	s.cfg.Repos = map[string]string{"demo": repo}
	s.cfg.OwnedPaths = map[string][]string{"demo": {"result"}}
	s.data.Cases = []bench.Case{{Input: bench.Input{Repo: "demo", Revision: rev, Kind: "engineering"}}}
	s.run.Plans = []campaign.TrialPlan{{Agent: "eval-test", Trial: bench.Trial{Model: "test"}}}
	work := s.worker(
		t.Context(),
		campaign.Request{Job: campaign.Job{Prompt: "implement"}},
		func(_ context.Context, _ native.Config, j native.Job) (native.Result, error) {
			if j.Workspace == repo || j.Prompt != "implement" || j.Revision == rev || j.OwnedPaths[0] != "result" {
				t.Fatalf("bad job %+v", j)
			}
			if err := os.WriteFile(filepath.Join(j.Workspace, "result"), []byte("change\n"), 0600); err != nil {
				t.Fatal(err)
			}
			git(j.Workspace, "add", "result")
			git(j.Workspace, "commit", "-qm", "write file")
			return native.Result{Status: complete, StepID: "step"}, nil
		},
	)
	if work.Status != complete || !strings.Contains(work.Response.Patch, "+change") ||
		git(repo, "status", "--porcelain") != "" {
		t.Fatalf("%+v", work)
	}
	if git(work.Workspace, "rev-parse", "HEAD") == work.Revision {
		t.Fatal("lost commit")
	}
}

func TestConcurrentReplay(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "--allow-empty", "-qm", "base"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %s", err, out)
		}
	}
	rev, err := exec.CommandContext(t.Context(), "git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	var s study
	s.cfg.Trees = t.TempDir()
	s.cfg.Repos = map[string]string{"demo": repo}
	s.data.Cases = []bench.Case{
		{Input: bench.Input{Repo: "demo", Revision: strings.TrimSpace(string(rev)), Kind: "discovery"}},
	}
	s.run.Plans = []campaign.TrialPlan{{Agent: "eval-test", Trial: bench.Trial{Model: "test"}}}
	workers := make(chan campaign.Worker, 2)
	for range 2 {
		go func() {
			workers <- s.worker(t.Context(), campaign.Request{}, func(context.Context, native.Config, native.Job) (native.Result, error) {
				return native.Result{Status: complete}, nil
			})
		}()
	}
	first, second := <-workers, <-workers
	if first.Status != complete || second.Status != complete || first.Workspace == second.Workspace {
		t.Fatalf("replayed same cell: %+v %+v", first, second)
	}
}

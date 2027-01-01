package eval

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/native"
)

func specialistSource(t *testing.T) (string, string) {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "--template=")
	git("-c", "user.name=fixture", "-c", "user.email=a@example.test", "commit", "--allow-empty", "-qm", "hidden")
	return repo, git("rev-parse", "HEAD")
}

func runSpecialists(t *testing.T, ids []string) study {
	t.Helper()
	repo, revision := specialistSource(t)
	var s study
	s.cfg.Trees = t.TempDir()
	s.cfg.Config = campaign.Config{
		Host: "sandbox", Split: "development", Repeats: 1, Parallel: 2, TimeoutSeconds: 30, MaxSteps: 4,
		Repos: map[string]string{"demo": repo}, OwnedPaths: map[string][]string{"demo": {"writer-only"}},
	}
	for _, axis := range []string{"controls", "rigidity"} {
		s.cfg.Variants = append(s.cfg.Variants, campaign.Variant{
			Agent: "eval-test", Model: "tiny", Effort: "high", Harness: "muse", Pipeline: "specialist-" + axis,
		})
	}
	for _, id := range []string{"a", "b"} {
		s.data.Cases = append(s.data.Cases, bench.Case{
			ID:      id,
			Cluster: "design",
			Split:   s.cfg.Split,
			Input: bench.Input{Kind: "discovery", Repo: "demo", Revision: revision, Prompt: "brief " + id,
				Specialists: map[string]string{"controls": "controls " + id, "rigidity": "rigidity " + id}},
			Gold: bench.Gold{
				Notes:    "hidden notes",
				Evidence: []bench.Finding{{ID: id, Axis: "performance", Claim: "hidden evidence", Basis: "verified"}},
			},
		})
	}
	s.cfg.CaseIDs = ids
	plans, err := campaign.Plan(s.cfg.Config, s.data.Cases)
	if err != nil {
		t.Fatal(err)
	}
	s.run = campaign.Run{
		Dir:         filepath.Join(t.TempDir(), "out"),
		Fingerprint: "test",
		Config:      s.cfg.Config,
		Plans:       plans,
	}
	err = s.run.Execute(t.Context(), false, func(ctx context.Context, r campaign.Request) campaign.Worker {
		trial := plans[r.TrialIndex].Trial
		axis, ok := campaign.SpecialistAxis(trial.Pipeline)
		if !ok || r.WorkerIndex != 0 {
			t.Errorf("unexpected worker %d for %q", r.WorkerIndex, trial.Pipeline)
		}
		return s.worker(ctx, r, func(_ context.Context, _ native.Config, j native.Job) (native.Result, error) {
			if j.Kind != "discovery" || len(j.OwnedPaths) != 0 || !slices.Equal(j.Axes, []string{axis}) ||
				j.Prompt != axis+" "+trial.CaseID || j.Workspace == repo || j.Revision == revision {
				t.Errorf("incorrect specialist assignment: %+v", j)
			}
			// Identical cross-axis answers must still have distinct blind IDs.
			answer := bench.Response{
				Summary:  "hidden summary",
				Findings: []bench.Finding{{ID: "hidden id", Axis: "performance", Claim: "same report"}},
			}
			return native.Result{Status: complete, Rounds: 1, RoutedUSD: new(0.5), Response: answer}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, plan := range plans {
		rec, readErr := s.run.Read(i)
		if readErr != nil || len(rec.Workers) != 1 || !slices.Equal(rec.Workers[0].Axes, plan.Jobs[0].Axes) {
			t.Fatalf("lost worker attribution: %+v, %v", rec, readErr)
		}
	}
	return s
}

func TestSpecialistRows(t *testing.T) {
	for _, tc := range []struct {
		ids            []string
		suffix, prompt string
		packets        int
	}{
		{nil, "", "brief a\n\nbrief b", 2},
		{[]string{"a"}, "-packet", "brief a", 1},
	} {
		s := runSpecialists(t, tc.ids)
		rows, err := s.rows(t.Context(), false)
		if err != nil || len(rows) != 2 || rows[0].Trial.CaseID != rows[1].Trial.CaseID {
			t.Fatalf("expected paired rows: %+v, %v", rows, err)
		}
		var blind bytes.Buffer
		if err = s.blind(t.Context(), &blind, false, false); err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for i, row := range rows {
			trial := row.Trial
			if trial.Pipeline != s.cfg.Variants[i].Pipeline+tc.suffix || trial.Status != complete ||
				(trial.CaseID == "a") != (tc.packets == 1) || row.Rounds != 1 ||
				trial.RoutedUSD == nil || *trial.RoutedUSD != float64(tc.packets)*0.5 || trial.ObservedTokens != nil {
				t.Errorf("incorrect specialist trial: %+v", trial)
			}
			if row.Case.Input.Prompt != tc.prompt || len(row.Case.Gold.Evidence) != tc.packets ||
				len(row.Response.Findings) != tc.packets || row.Response.Findings[0].Axis != "performance" {
				t.Errorf("incorrect pooled content: %+v", row)
			}
			id, idErr := s.id(row)
			if idErr != nil || ids[id] || !strings.Contains(blind.String(), id) {
				t.Errorf("expected distinct blind ID: %q, %v", id, idErr)
			}
			ids[id] = true
		}
		for _, private := range []string{"hidden", "specialist-", "controls", "rigidity", "tiny", "sandbox", "eval-test"} {
			if strings.Contains(blind.String(), private) {
				t.Errorf("exposed %q in blind export", private)
			}
		}
	}
}

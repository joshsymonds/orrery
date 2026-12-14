//go:build proofreplay

package integration_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/releasestep"
)

func releaseHistory(t *testing.T) {
	build := buildCutover(t)
	cases := map[string]CutoverCase{}
	for _, c := range replayManifest(t) {
		cases[c.ID] = c
	}
	for _, defect := range []string{"compile", "lint"} {
		t.Run(defect, func(t *testing.T) {
			c := reviewedChange(t, matchedTree(t, cases["merge-"+defect], build.pin))
			git := func(args ...string) string { return replayGit(t, c.Repository, args...) }
			remote := func(want string) {
				if got := git("ls-remote", "origin", "refs/heads/main"); got != want+"\trefs/heads/main" {
					t.Fatalf("origin %s want %s", got, want)
				}
				t.Logf("independent origin/main=%s", want)
			}
			side := newReplaySide(t)
			observe := func(c CutoverCase) CutoverReduction {
				t.Logf("source=%s base=%s candidate=%s", c.Input.Source, c.Base, c.Candidate)
				marker := map[string]string{"compile": "place.host, ado.id, clearTimeout)", "lint": "func validateFleet("}[defect]
				if strings.Contains(git("show", c.Candidate+":subject/merge.go"), marker) != c.Input.Repair {
					t.Fatalf("unexpected source for %s", marker)
				}
				t.Logf("repair marker %q present=%t", marker, c.Input.Repair)
				private := c
				private.ID = traceProducer
				st, path, rows := releasePlan(t, []CutoverCase{private})
				publishChange(t, st, path, build, private, rows[0], "historical")
				start := len(side.Journal)
				o, err := side.RunBaseline(t.Context(), c)
				traceCheck(t, err)
				return reduceBatch(t, newReplayOracle(c), c, o, side.Journal[start:])
			}
			broken := observe(c)
			if len(broken.RunLinks["!"+defect]) != 1 {
				t.Fatal(broken)
			}
			remote(c.Base)
			git("switch", "-qc", "upstream", c.Base)
			pkg := map[string]string{"compile": "holder", "lint": "cli"}[defect]
			replayWrite(t, c.Repository, "subject/advance.go", "package "+pkg+"\nconst Upstream = 1\n")
			git("add", "subject/advance.go")
			git("commit", "-qm", "advance main")
			advance := git("rev-parse", "HEAD")
			git("switch", "--detach", c.Candidate)
			git("merge", "-q", "--no-ff", "-m", "include upstream", advance)
			fixed := cases[defect+"-fixed"]
			fixed.Repository, fixed.Base, fixed.Delivery = c.Repository, c.Base, c.Delivery
			mutateReplay(t, c.Repository, fixed.Input)
			git("commit", "-qam", "repair "+defect)
			fixed.Candidate = git("rev-parse", "HEAD")
			for i := range fixed.Delivery {
				fixed.Delivery[i].Candidate = fixed.Candidate
			}
			repaired := observe(fixed)
			if len(repaired.RunLinks[defect]) != 1 || len(repaired.Regressions) != 0 {
				t.Fatal(repaired)
			}
			t.Logf("independent %s failure runs=%v repaired runs=%v", defect, broken.RunLinks, repaired.RunLinks)
			remote(c.Base)
			// Advance to an intermediate ancestor: a plain fast-forward would still succeed.
			git("push", "-q", "origin", advance+":main")
			remote(advance)
			t.Chdir(c.Repository)
			t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			args := releasestep.Argv(
				releasestep.KindPushMain,
				releasestep.Params{Branch: "main"},
				fixed.Candidate,
				"repair",
			)
			var out bytes.Buffer
			code := releasestep.Main(t.Context(), append(args[2:], "-expected-origin", c.Base), &out, &out)
			if code != 1 || !strings.Contains(out.String(), "moved from proved "+c.Base) {
				t.Fatalf("stale push exit %d %s", code, out.String())
			}
			t.Logf("stale push refused despite fast-forward ancestry: %s", out.String())
			remote(advance)
		})
	}
}

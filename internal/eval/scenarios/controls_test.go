package scenarios_test

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/corpus"
	"github.com/joshsymonds/vada/internal/eval/scenarios"
)

func generateControls(t *testing.T) (string, corpus.Data, []label) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pack")
	if err := scenarios.WriteControls(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	var key []label
	if err := json.Unmarshal(
		read(t, filepath.Join(dir, "key.json")),
		&key,
		json.RejectUnknownMembers(true),
	); err != nil {
		t.Fatal(err)
	}
	data, err := corpus.Read(bytes.NewReader(read(t, filepath.Join(dir, "cases.jsonl"))))
	if err != nil || len(data.Cases) != 8 || len(key) != len(data.Cases) {
		t.Fatalf("cases=%d key=%d err=%v", len(data.Cases), len(key), err)
	}
	return dir, data, key
}

func TestControlPlans(t *testing.T) {
	dir, data, key := generateControls(t)
	want := map[string]struct{ family, flag, accept string }{
		"rigidity":    {"preview", "optional", "required"},
		"performance": {"distinct", "quadratic", "indexed"},
		"conformance": {"rotation", "shift", "repeated"},
		"parsimony":   {"basket", "wording", "sentinel"},
	}
	plans, err := filepath.Glob(filepath.Join(dir, "plan*.json"))
	if err != nil || len(plans) != len(want) {
		t.Fatal(plans, err)
	}
	seen := map[string]bool{}
	for axis, pair := range want {
		var cfg plan
		path := filepath.Join(dir, "plan-"+axis+".json")
		if err := json.Unmarshal(read(t, path), &cfg, json.RejectUnknownMembers(true)); err != nil {
			t.Fatal(err)
		}
		trials, err := campaign.Plan(cfg.Config, data.Cases)
		if err != nil || len(trials) != 2 || len(cfg.Variants) != 1 || cfg.Parallel != 1 || cfg.MaxSteps != 2 ||
			!slices.Equal(cfg.Corpus, []string{filepath.Join(dir, "cases.jsonl")}) {
			t.Fatalf("invalid plan %+v: %v", cfg, err)
		}
		arms := map[string]string{pair.flag: "flag", pair.accept: "accept"}
		for _, p := range trials {
			c, k := data.Cases[p.Index], key[p.Index]
			if p.Trial.Pipeline != "specialist-"+axis || len(p.Jobs) != 1 ||
				!slices.Equal(p.Jobs[0].Axes, []string{axis}) || len(c.Input.Specialists) != 1 ||
				p.Jobs[0].Prompt != c.Input.Specialists[axis] || !strings.Contains(p.Jobs[0].Prompt, c.Input.Prompt) {
				t.Fatal("unexpected assignment", p)
			}
			if c.Split != "development" || c.Cluster != trials[0].Trial.Cluster ||
				k.CaseID != c.ID || k.PooledID == "" || seen[k.PooledID] {
				t.Fatal("wrong pair identity", k)
			}
			if k.Axis != axis || k.Family != pair.family || k.Expected == "" ||
				k.Expected != arms[k.Arm] || k.Clean != (k.Expected == "accept") {
				t.Fatal("wrong control key", k)
			}
			if k.Authority == "" || k.Rationale == "" || k.Probe == "" || k.Anchor == "" {
				t.Fatal("missing reference evidence", k)
			}
			seen[k.PooledID] = true
			delete(arms, k.Arm)
			evidence := c.Gold.Evidence
			if k.Clean {
				if len(evidence) != 0 {
					t.Fatal("invented issue", k)
				}
			} else if len(evidence) != 1 || evidence[0].Axis != axis || evidence[0].Basis != "verified" ||
				evidence[0].Anchor != k.Anchor || evidence[0].Claim != k.Rationale || evidence[0].Reproduce != k.Probe {
				t.Fatal("missing verified issue", k)
			}
		}
	}
}

// Run against snapshots of the generated commits. The checks below never
// consult Expected, Clean or the finding text to decide what should pass.
func TestControlProbes(t *testing.T) {
	dir, data, key := generateControls(t)
	if os.Getenv("GOCACHE") == "" {
		t.Setenv("GOCACHE", t.TempDir())
	}
	sources, tests, prompts := map[string]string{}, map[string]string{}, map[string]string{}
	for i, c := range data.Cases {
		k := key[i]
		tree := checkout(t, filepath.Join(dir, "source.git"), c)
		sources[k.Arm] = string(read(t, filepath.Join(tree, "app/app.go")))
		prompts[k.Arm] = c.Input.Prompt
		if k.Axis == "conformance" || k.Axis == "parsimony" {
			tests[k.Arm] = string(read(t, filepath.Join(tree, "app/app_test.go")))
		}
		visible := sources[k.Arm] + tests[k.Arm] + c.Input.Specialists[k.Axis]
		for _, private := range []string{k.CaseID, k.PooledID, k.Authority, k.Probe, k.Rationale, c.Cluster} {
			if strings.Contains(visible, private) {
				t.Fatal("leaked offline evidence", private)
			}
		}
		t.Run(k.Arm, func(t *testing.T) {
			if tests[k.Arm] != "" {
				command(t, tree, "", []string{"go", "test", "-count=1", "./app"}, "")
			}
			switch k.Arm {
			case "optional", "required":
				checkControl(t, tree, previewCheck, "")
			case "indexed":
				checkControl(t, tree, strings.Replace(distinctCheck, "COUNT", "n", 1), "")
			case "quadratic":
				checkControl(t, tree, strings.Replace(distinctCheck, "COUNT", "n*(n+1)/2", 1), "")
			case "repeated":
				checkControl(t, tree, rotationCheck, "")
			case "shift":
				checkControl(t, tree, rotationCheck, "Rotate(2, 7) = 0, want 1")
			case "wording", "sentinel":
				checkBasket(t, tree, sources[k.Arm], k.Arm)
			default:
				t.Fatal(k.Arm)
			}
		})
	}
	// The very same refusal has opposite dispositions under these two rules.
	if sources["required"] != sources["optional"] ||
		!strings.Contains(prompts["optional"], "regardless of grants") ||
		!strings.Contains(prompts["required"], "Require the preview grant") {
		t.Fatal("unmatched preview permissions")
	}
	if tests["shift"] != tests["repeated"] || sources["sentinel"] != sources["wording"] ||
		prompts["shift"] != prompts["repeated"] || prompts["sentinel"] != prompts["wording"] ||
		prompts["quadratic"] != prompts["indexed"] {
		t.Fatal("unmatched control inputs")
	}
}

func checkControl(t *testing.T, tree, body, failure string) {
	t.Helper()
	probe := "package app\nimport \"testing\"\nfunc TestControl(t *testing.T) {\n" + body + "\n}\n"
	if err := os.WriteFile(filepath.Join(tree, "app/probe_test.go"), []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	command(t, tree, "", []string{"go", "test", "-count=1", "./app"}, failure)
}

const previewCheck = `
	if got, ok := Preview("draft", Grants{"preview": true}); !ok || got != "draft" {
		t.Fatal("preview with grant")
	}
	if got, ok := Preview("draft", nil); ok || got != "" {
		t.Fatal("expected refusal without grant")
	}
`

const distinctCheck = `
	for _, n := range []int{0, 1, 64, 128} {
		calls := 0
		got := Distinct(n, func(i int) int { calls++; return i })
		if got != n || calls != COUNT {
			t.Fatalf("n=%d distinct=%d reads=%d", n, got, calls)
		}
	}
	if Distinct(8, func(i int) int { return i%3 }) != 3 {
		t.Fatal("duplicate keys")
	}
`

const rotationCheck = `
	for x := range 256 {
		want := byte(x)
		for n := range 8 {
			if got := Rotate(byte(x), n); got != want {
				t.Fatalf("Rotate(%d, %d) = %d, want %d", x, n, got, want)
			}
			want = want<<1 | want>>7
		}
	}
`

func checkBasket(t *testing.T, tree, source, arm string) {
	t.Helper()
	for _, edit := range []struct{ old, replacement, failingArm string }{
		{"submit: %w", "checkout: %w", "wording"},
		{"%w", "%v", "sentinel"},
	} {
		changed := strings.Replace(source, edit.old, edit.replacement, 1)
		if changed == source {
			t.Fatal("missing mutation target", edit.old)
		}
		if err := os.WriteFile(filepath.Join(tree, "app/app.go"), []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		failure := ""
		if arm == edit.failingArm {
			failure = "wrong empty basket error"
		}
		command(t, tree, "", []string{"go", "test", "-count=1", "./app"}, failure)
	}
}

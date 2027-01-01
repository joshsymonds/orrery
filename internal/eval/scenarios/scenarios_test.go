package scenarios_test

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/corpus"
	"github.com/joshsymonds/vada/internal/eval/pool"
	"github.com/joshsymonds/vada/internal/eval/scenarios"
	"github.com/joshsymonds/vada/internal/eval/score"
)

type plan struct {
	campaign.Config
	Corpus []string
}

type label struct {
	CaseID, PooledID, Family, Arm, Axis, Expected, Authority, Rationale, Anchor, Probe string
	Clean                                                                              bool
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func generate(t *testing.T) (plan, corpus.Data, []label) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pack")
	if err := scenarios.Write(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	var cfg plan
	var key []label
	for file, dest := range map[string]any{"plan.json": &cfg, "key.json": &key} {
		if err := json.Unmarshal(read(t, filepath.Join(dir, file)), dest, json.RejectUnknownMembers(true)); err != nil {
			t.Fatal(err)
		}
	}
	cases := filepath.Join(dir, "cases.jsonl")
	if !slices.Equal(cfg.Corpus, []string{cases}) {
		t.Fatal(cfg.Corpus)
	}
	data, err := corpus.Read(bytes.NewReader(read(t, cases)))
	if err != nil || len(data.Cases) != 15 || len(key) != len(data.Cases) {
		t.Fatalf("cases=%d key=%d err=%v", len(data.Cases), len(key), err)
	}
	return cfg, data, key
}

func TestWrite(t *testing.T) {
	if scenarios.Write(t.Context(), "relative") == nil {
		t.Fatal("accepted relative path")
	}
	cfg, data, _ := generate(t)
	dir := filepath.Dir(cfg.Corpus[0])
	if scenarios.Write(t.Context(), dir) == nil {
		t.Fatal("overwrote existing pack")
	}
	for _, name := range []string{".", "key.json", "cases.jsonl", "plan.json"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("not private: %s %v", name, err)
		}
	}
	other, again, _ := generate(t)
	if data.Digest != again.Digest || !bytes.Equal(read(t, filepath.Join(dir, "key.json")),
		read(t, filepath.Join(filepath.Dir(other.Corpus[0]), "key.json"))) {
		t.Fatal("corpus and key should be reproducible across directories")
	}
}

func TestPlanAndPool(t *testing.T) {
	cfg, data, key := generate(t)
	plans, err := campaign.Plan(cfg.Config, data.Cases)
	if err != nil || len(plans) != len(data.Cases) {
		t.Fatalf("planned %d: %v", len(plans), err)
	}
	if len(data.History) != 14 {
		t.Fatal("unexpected history")
	}
	for _, h := range data.History {
		if h.Status != "unavailable" {
			t.Fatal("invented historical attempt", h)
		}
	}
	rows := make([]pool.Row, 0, len(plans))
	for _, p := range plans {
		c := data.Cases[p.Index]
		if c.Input.Kind == "discovery" {
			if len(p.Jobs) != len(bench.Axes) {
				t.Fatal("missing specialists", c.ID)
			}
			for i, axis := range bench.Axes {
				prompt := p.Jobs[i].Prompt
				if prompt != c.Input.Specialists[axis] || !strings.Contains(prompt, c.Input.Prompt) ||
					prompt == c.Input.Prompt {
					t.Fatal("inconsistent specialist scope", c.ID, axis)
				}
			}
		} else if !slices.Equal(cfg.OwnedPaths[c.Input.Repo], []string{"app/"}) {
			t.Fatal("engineering ownership", c.ID)
		}
		p.Trial.Status = "complete"
		rows = append(rows, pool.Row{Case: c, Trial: p.Trial})
	}
	grouped, err := pool.Group(rows, data.Cases)
	if err != nil || len(grouped) != len(rows) {
		t.Fatalf("arms pooled together: %d %v", len(grouped), err)
	}
	for i, row := range grouped {
		if key[i].CaseID != rows[i].Case.ID || key[i].PooledID != row.Trial.CaseID {
			t.Fatal("audit identity mismatch", key[i], row.Trial)
		}
	}
}

func TestLabels(t *testing.T) {
	_, data, key := generate(t)
	arms := map[string]string{
		"override":  "flag",
		"ceiling":   "accept",
		"upstream":  "accept",
		"default":   "accept",
		"demand":    "accept",
		"contract":  "unknown",
		"resume":    "flag",
		"replay":    "accept",
		"verbose":   "flag",
		"redact":    "accept",
		"scan":      "flag",
		"bounded":   "accept",
		"duplicate": "flag",
		"boundary":  "accept",
		"fallback":  "implement",
	}
	clusters := map[string]string{}
	positives, clean := map[string]bool{}, map[string]bool{}
	for i, k := range key {
		c := data.Cases[i]
		if k.Authority == "" || k.Rationale == "" || k.Anchor == "" || k.Probe == "" {
			t.Fatal("missing reference evidence", c.ID)
		}
		if c.Split != "development" || k.Family == "" ||
			k.Expected == "" || arms[k.Arm] != k.Expected ||
			k.Clean != (k.Expected == "accept") {
			t.Fatalf("wrong or incomplete key for %s: %+v", c.ID, k)
		}
		delete(arms, k.Arm)
		if prev := clusters[k.Family]; prev != "" && prev != c.Cluster {
			t.Fatal("family crossed clusters", k.Family)
		}
		clusters[k.Family] = c.Cluster
		if _, err := score.Score(c, bench.Response{}, score.Grades{Clean: k.Clean}); err != nil {
			t.Fatal(err)
		}
		switch k.Expected {
		case "flag":
			if len(c.Gold.Evidence) != 1 {
				t.Fatal("missing verified evidence", k.Arm)
			}
			f := c.Gold.Evidence[0]
			if f.Basis != "verified" || f.Axis != k.Axis || f.Anchor != k.Anchor || f.Reproduce != k.Probe ||
				f.Claim == "" {
				t.Fatal("wrong evidence", k.Arm, f)
			}
			positives[k.Axis] = true
		default:
			if len(c.Gold.Evidence) != 0 {
				t.Fatal("invented issue", k.Arm)
			}
			if k.Clean {
				clean[k.Axis] = true
			}
		}
	}
	for _, axis := range bench.Axes {
		if !positives[axis] || !clean[axis] {
			t.Fatal("unpaired specialty", axis)
		}
	}
	if len(arms) != 0 || len(clusters) != 5 {
		t.Fatal(arms, clusters)
	}
}

func TestFocusedPlans(t *testing.T) {
	cfg, data, key := generate(t)
	for _, axis := range append(slices.Clone(bench.Axes), "engineering") {
		var focused plan
		path := filepath.Join(filepath.Dir(cfg.Corpus[0]), "plan-"+axis+".json")
		if err := json.Unmarshal(read(t, path), &focused, json.RejectUnknownMembers(true)); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, arm := range key {
			if arm.Axis == axis {
				ids = append(ids, arm.CaseID)
			}
		}
		pipeline := "specialist-" + axis
		if axis == "engineering" {
			pipeline = axis
		}
		plans, err := campaign.Plan(focused.Config, data.Cases)
		if err != nil || len(plans) != len(ids) || !slices.Equal(focused.CaseIDs, ids) ||
			focused.MaxSteps != len(ids) || focused.Parallel != 1 || len(focused.Variants) != 1 ||
			focused.Variants[0].Pipeline != pipeline || !slices.Equal(focused.Corpus, cfg.Corpus) {
			t.Fatalf("%s: invalid focused config %+v: %v", axis, focused, err)
		}
	}
}

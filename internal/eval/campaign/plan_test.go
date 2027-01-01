package campaign

import (
	"slices"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func fixture() (Config, []bench.Case) {
	s := map[string]string{}
	for _, axis := range bench.Axes {
		s[axis] = "only " + axis
	}
	review := bench.Case{ID: "d", Cluster: "D1", Split: "development", Input: bench.Input{
		Kind: "discovery", Repo: "demo", Revision: "rev", Prompt: "neutral", Specialists: s},
		Gold: bench.Gold{Notes: "hidden"}}
	engineer := bench.Case{ID: "e", Cluster: "D1", Split: "development", Input: bench.Input{
		Kind: "engineering", Repo: "demo", Revision: "rev", Prompt: "fix"}}
	v := Variant{Agent: "eval-test", Model: "small", Harness: "muse", Effort: "high", Pipeline: "engineering"}
	cfg := Config{
		Host:           "node",
		Repos:          map[string]string{"demo": "/demo"},
		OwnedPaths:     map[string][]string{"demo": {"src/"}},
		Variants:       []Variant{v},
		Split:          "development",
		Repeats:        1,
		TimeoutSeconds: 100,
		Parallel:       2,
		MaxSteps:       10,
	}
	for _, p := range []string{"five", "three", "one"} {
		v.Pipeline = p
		cfg.Variants = append(cfg.Variants, v)
	}
	return cfg, []bench.Case{review, engineer}
}

func TestPairedPlan(t *testing.T) {
	cfg, cases := fixture()
	plans, err := Plan(cfg, cases)
	if err != nil || len(plans) != 4 {
		t.Fatalf("plans=%d err=%v", len(plans), err)
	}
	for i, n := range []int{5, 3, 1, 1} {
		p := plans[i]
		if len(p.Jobs) != n {
			t.Fatalf("got %d workers for %s", len(p.Jobs), p.Trial.Pipeline)
		}
		var axes []string
		for j, worker := range p.Jobs {
			expected := "neutral"
			if i == 0 {
				expected = "only " + bench.Axes[j]
			}
			if i == 3 {
				expected = "fix"
			}
			if worker.Prompt != expected {
				t.Fatalf("incorrect role prompt %q", worker.Prompt)
			}
			axes = append(axes, worker.Axes...)
		}
		if i != 3 {
			slices.Sort(axes)
			want := slices.Clone(bench.Axes)
			slices.Sort(want)
			if !slices.Equal(axes, want) {
				t.Fatal(axes)
			}
		}
	}
}

func TestRefuseBeforeDispatch(t *testing.T) {
	for _, change := range []func(*Config){
		func(c *Config) { c.MaxSteps = 9 },
		func(c *Config) { c.Variants = append(c.Variants, c.Variants[0]) },
		func(c *Config) { c.Split = "holdout" },
		func(c *Config) { c.CaseIDs = []string{"d", "unseen"} },
		func(c *Config) { c.Variants[0].Pipeline = "unknown" },
		func(c *Config) { c.OwnedPaths = nil },
		func(c *Config) { c.Variants[0].Agent = "production" },
		func(c *Config) { c.Repeats = 0 },
	} {
		cfg, cases := fixture()
		change(&cfg)
		if _, err := Plan(cfg, cases); err == nil {
			t.Errorf("accepted %+v", cfg)
		}
	}
}

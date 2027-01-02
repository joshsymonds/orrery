package campaign

import (
	"reflect"
	"slices"
	"strings"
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
	for _, p := range []string{"five", "three", "specialist-controls"} {
		v.Pipeline = p
		cfg.Variants = append(cfg.Variants, v)
	}
	return cfg, []bench.Case{review, engineer}
}

func TestSpecialistsMatchFiveWorkers(t *testing.T) {
	cfg, cases := fixture()
	cfg.OwnedPaths = nil
	cfg.Variants = cfg.Variants[1:2]
	cfg.Repeats = 2
	cfg.MaxSteps = (5 + len(bench.Axes)) * cfg.Repeats
	for _, axis := range bench.Axes {
		cases[0].Input.Specialists[axis] = "  only " + axis + "\n"
		v := cfg.Variants[0]
		v.Pipeline = "specialist-" + axis
		cfg.Variants = append(cfg.Variants, v)
	}
	plans, err := Plan(cfg, cases)
	if err != nil || len(plans) != len(cfg.Variants)*cfg.Repeats {
		t.Fatalf("plans=%d err=%v", len(plans), err)
	}
	for i, axis := range bench.Axes {
		for repeat := range cfg.Repeats {
			fivePlan := plans[repeat]
			p := plans[(i+1)*cfg.Repeats+repeat]
			want := fivePlan
			want.Trial.Pipeline = "specialist-" + axis
			want.Jobs = []Job{fivePlan.Jobs[i]}
			if !reflect.DeepEqual(p, want) || p.Trial.Repeat != repeat+1 ||
				p.Jobs[0].Prompt != cases[0].Input.Specialists[axis] || !slices.Equal(p.Jobs[0].Axes, []string{axis}) {
				t.Errorf("wrong trial for %s repeat %d: %+v", axis, repeat+1, p)
			}
		}
	}
	cfg.MaxSteps--
	if plans, err = Plan(cfg, cases); plans != nil || err == nil || !strings.Contains(err.Error(), "MaxSteps") {
		t.Fatalf("expected budget refusal, got %d plans and %v", len(plans), err)
	}
}

func TestSpecialistRequiresOnlySelectedPrompt(t *testing.T) {
	cfg, cases := fixture()
	cfg.Variants = cfg.Variants[:1]
	cfg.Variants[0].Pipeline = "specialist-controls"
	cfg.MaxSteps = 1
	cases[0].Input.Specialists = map[string]string{"controls": "only controls"}
	if plans, err := Plan(cfg, cases); err != nil || len(plans) != 1 || len(plans[0].Jobs) != 1 {
		t.Fatalf("single specialist: %+v, %v", plans, err)
	}
	for _, prompts := range []map[string]string{nil, {"rigidity": "other"}, {"controls": " \t\n"}} {
		cases[0].Input.Specialists = prompts
		plans, err := Plan(cfg, cases)
		if plans != nil || err == nil || !strings.Contains(err.Error(), "missing prompt") {
			t.Errorf("expected missing specialist prompt, got %+v, %v", plans, err)
		}
	}
}

func TestSpecialistRejectsInvalidAxes(t *testing.T) {
	cfg, cases := fixture()
	cfg.Variants = cfg.Variants[:1]
	for _, axis := range []string{"", "Controls", "controls ", "controls-packet", "controls,rigidity", "test-parsimony"} {
		cfg.Variants[0].Pipeline = "specialist-" + axis
		cases[0].Input.Specialists[axis] = "available but invalid"
		if plans, err := Plan(cfg, cases); err == nil || plans != nil {
			t.Errorf("accepted axis %q", axis)
		}
	}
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
			if i == 2 {
				expected = "only controls"
			}
			if i == 3 {
				expected = "fix"
			}
			if worker.Prompt != expected {
				t.Fatalf("incorrect role prompt %q", worker.Prompt)
			}
			axes = append(axes, worker.Axes...)
		}
		if i < 2 {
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

func TestNoGeneralist(t *testing.T) {
	cfg, cases := fixture()
	cfg.Variants = cfg.Variants[:1]
	cfg.Variants[0].Pipeline = "one"
	if plans, err := Plan(cfg, cases); err == nil || plans != nil {
		t.Fatal("planned generalist")
	}
}

package campaign

import (
	"strings"
	"testing"
)

func TestDaybreakPlan(t *testing.T) {
	cfg, cases := fixture()
	const selector = "gpt-6-sol+daybreak"
	v := Variant{Harness: "codex", Model: selector, Effort: "high", Pipeline: "specialist-controls"}
	named := v
	named.Agent, named.Model = "eval-sol", "gpt-6-sol"
	cfg.Variants = []Variant{v, named}
	plans, err := Plan(cfg, cases)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans %+v, error %v", plans, err)
	}
	p := plans[0]
	if p.Agent != "" || p.Trial.Route != "node/codex/"+selector || p.Trial.Model != selector ||
		p.Trial.Harness != "codex" || p.Trial.Effort != "high" || len(p.Jobs) != 1 ||
		p.Jobs[0].Prompt != "only controls" || plans[1].Trial.Route != "node/eval-sol" {
		t.Fatalf("unexpected plans %+v", plans)
	}

	for _, bad := range []Variant{
		{Agent: "eval-sol", Harness: "codex", Model: selector, Effort: "high"},
		{Harness: "codex", Model: "gpt-6-sol", Effort: "high"},
		{Harness: "codex", Model: "chatgpt/daybreak", Effort: "high"},
		{Harness: "muse", Model: selector, Effort: "high"},
		{Harness: "codex", Model: selector},
		{Harness: "codex", Model: selector, Effort: "-high"},
		{Harness: "codex", Model: selector, Effort: strings.Repeat("a", 65)},
		v,
	} {
		bad.Pipeline = v.Pipeline
		cfg.Variants = []Variant{v, bad}
		if plans, err := Plan(cfg, cases); err == nil || plans != nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

package score

import (
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func TestSupportOnUnresolvedDuplicate(t *testing.T) {
	c := packet(bench.Finding{ID: "x", Axis: "rigidity", Basis: "verified"})
	a := bench.Finding{ID: "a", Anchor: "anchor", Claim: "claim", Reproduce: "probe"}
	b := a
	b.ID = "b"
	grades := Grades{Findings: map[string]Judgment{
		"a": {Manual: &Verdict{Outcome: "match", ID: "x"}},
		"b": {Supported: new(false)},
	}}
	for _, fs := range [][]bench.Finding{{a, b}, {b, a}} {
		got := scored(t, c, bench.Response{Findings: fs}, grades)
		if got["supported_precision"] != 0 || got["supported_precision_denominator"] != 1 {
			t.Fatal(got)
		}
	}
}
func TestSummaryAloneNeedsAdjudication(t *testing.T) {
	a := bench.Response{Summary: "Block this until the timeout has a maximum."}
	got := scored(t, packet(), a, Grades{Clean: true})
	if got["clean_pass_unknown"] != 1 || got["unsupported_demand_unknown"] != 1 {
		t.Fatal(got)
	}
}

func scored(t *testing.T, c bench.Case, r bench.Response, g Grades) map[string]float64 {
	t.Helper()
	m, err := Score(c, r, g)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLostBothArms(t *testing.T) {
	ts := []bench.Trial{
		{
			Kind:     "discovery",
			CaseID:   "x",
			Cluster:  "f",
			Model:    "m",
			Split:    "development",
			Pipeline: "one",
			Status:   "complete",
			Repeat:   1,
		},
	}
	mate := ts[0]
	mate.CaseID = "y"
	ts = []bench.Trial{ts[0], mate, ts[0], mate}
	for i := 2; i < 4; i++ {
		ts[i].Status = "timeout"
		ts[i].Repeat = 2
	}
	arms := []*Counterfactual{
		{Family: "f", Arm: "flag", Correct: observed(true)},
		{Family: "f", Arm: "accept", Correct: observed(true)},
		nil,
		nil,
	}
	if err := ScorePairs(ts, arms); err != nil {
		t.Fatal(err)
	}
	if ts[0].Metrics["counterfactual"] != 1 || ts[2].Metrics["counterfactual_unknown"] != 1 {
		t.Fatal("lost incomplete pair")
	}
}

func TestSummaryDecision(t *testing.T) {
	r := bench.Response{Summary: "Block until a new rule is added."}
	for _, yes := range []bool{true, false} {
		v := scored(t, packet(), r, Grades{Clean: true, SummaryDemand: observed(yes)})
		if (v["unsupported_demand"] == 1) != yes || (v["clean_pass"] == 1) == yes {
			t.Fatal(v)
		}
	}
	if _, err := Score(packet(), bench.Response{}, Grades{Clean: true, SummaryDemand: observed(true)}); err == nil {
		t.Fatal("accepted grade without a summary")
	}
}

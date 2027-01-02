package score

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func assertMetrics(t *testing.T, got, want map[string]float64, missing ...string) {
	t.Helper()
	for name, value := range want {
		if v, ok := got[name]; !ok || v != value {
			t.Errorf("want %s=%g, got %g (present %t)", name, value, v, ok)
		}
	}
	for _, name := range missing {
		if v, ok := got[name]; ok {
			t.Errorf("unexpected %s=%g", name, v)
		}
	}
}

func TestDistinctRecallAndSupport(t *testing.T) {
	c := packet(
		bench.Finding{ID: "a", Basis: "verified", Axis: "rigidity"},
		bench.Finding{ID: "b", Basis: "closure", Axis: "controls"},
		bench.Finding{ID: "b-copy", Basis: "verified", Axis: "performance"},
		bench.Finding{ID: "c", Basis: "verified", Axis: "rigidity"},
		bench.Finding{ID: "d", Basis: "candidate", Axis: "controls"},
	)
	r := bench.Response{Findings: []bench.Finding{{ID: "1"}, {ID: "2"}, {ID: "3"}}}
	g := Grades{Aliases: map[string]string{"b-copy": "b"}, Findings: map[string]Judgment{
		"1": {Astra: &Verdict{Outcome: "match", ID: "b-copy"}},
		"2": {Manual: &Verdict{Outcome: "match", ID: "b"}},
		"3": {Manual: &Verdict{Outcome: "match", ID: "a"}},
	}}
	got, err := Score(c, r, g)
	if err != nil {
		t.Fatal(err)
	}
	assertMetrics(t, got, map[string]float64{
		"recall": 2.0 / 3, "verified_recall": .5, "verified_recall_rigidity": .5,
		"verified_recall_numerator_rigidity": 1, "verified_recall_denominator_rigidity": 2,
		"closure_recall": 1, "closure_recall_controls": 1, "closure_recall_denominator": 1,
		"duplicates": 1, "precision_denominator_controls": 1, "supported_precision_denominator": 1,
		"supported_precision_unknown_controls": 1,
	}, "verified_recall_controls", "closure_recall_rigidity", "supported_precision_controls", "verified_recall_performance")
	for _, supported := range []bool{true, false} {
		j := g.Findings["1"]
		j.Supported = &supported
		g.Findings["1"] = j
		got, err = Score(c, r, g)
		if err != nil {
			t.Fatal(err)
		}
		want := .5
		if supported {
			want = 1
		}
		assertMetrics(
			t,
			got,
			map[string]float64{"closure_recall": 1, "supported_precision": want, "supported_precision_denominator": 2},
			"verified_recall_controls",
		)
	}
}

func observed(v bool) *Observation {
	return &Observation{Value: &v, Evidence: "example-review:3"}
}

func TestIndependentReviewDecisions(t *testing.T) {
	f := bench.Finding{ID: "a", Claim: "x", Anchor: "y", Reproduce: "z"}
	copyF := f
	copyF.ID = "b"
	r := bench.Response{Findings: []bench.Finding{f, copyF, {ID: "c"}, {ID: "d"}, {ID: "e"}}}
	v := &Verdict{Outcome: "invalid", ID: "demand", Axis: "rigidity"}
	g := Grades{Restraint: true, Findings: map[string]Judgment{
		"a": {Manual: v, Mandatory: observed(true), Unsupported: observed(true)},
		"b": {Actionable: observed(true)},
		"c": {Manual: v, Material: observed(false), Actionable: observed(true)},
		"d": {Manual: &Verdict{Outcome: "novel", ID: "new", Axis: "controls"}, Material: observed(true)},
		"e": {Actionable: observed(false)},
	}}
	for range 2 {
		got, err := Score(packet(), r, g)
		if err != nil {
			t.Fatal(err)
		}
		assertMetrics(t, got, map[string]float64{
			"duplicates": 2, "novel": 1, "unresolved": 1, "false_positives": 1, "supported_precision": .5,
			"materiality": .5, "materiality_denominator": 2, "materiality_rigidity": 0,
			"actionability": .5, "actionability_rigidity": 1, "actionability_denominator": 2,
			"unsupported_demand": 1, "unsupported_demand_denominator": 1,
		}, "clean_pass", "actionability_controls", "verified_recall")
		slices.Reverse(r.Findings)
	}
	for _, id := range []string{"a", "c"} {
		original := g.Findings[id]
		j := original
		j.Actionable = observed(false)
		g.Findings[id] = j
		if got, err := Score(packet(), r, g); err == nil || got != nil {
			t.Errorf("accepted conflicting copies: %v", got)
		}
		g.Findings[id] = original
	}
}

func TestRestraint(t *testing.T) {
	got, err := Score(packet(), bench.Response{}, Grades{Clean: true})
	if err != nil {
		t.Fatal(err)
	}
	assertMetrics(
		t,
		got,
		map[string]float64{"clean_pass": 1, "clean_pass_denominator": 1, "unsupported_demand": 0},
		"precision",
		"materiality",
		"actionability",
	)
	for _, tt := range []struct {
		name                   string
		mandatory, unsupported *Observation
		want                   *float64
	}{
		{"optional", observed(false), observed(true), new(0.0)},
		{"optional without authority check", observed(false), nil, new(0.0)},
		{"authorized", observed(true), observed(false), new(0.0)},
		{"invented", observed(true), observed(true), new(1.0)},
		{"missing contract", observed(true), &Observation{Evidence: "example-contract unavailable"}, nil},
		{"force unknown", nil, observed(true), nil},
		{"ungraded", nil, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := Grades{
				Clean:    true,
				Findings: map[string]Judgment{"a": {Mandatory: tt.mandatory, Unsupported: tt.unsupported}},
			}
			got, err := Score(packet(), bench.Response{Findings: []bench.Finding{{ID: "a"}}}, g)
			if err != nil {
				t.Fatal(err)
			}
			assertMetrics(
				t,
				got,
				map[string]float64{"unresolved": 1, "clean_pass_unknown": 1},
				"precision",
				"clean_pass",
				"materiality",
				"actionability",
			)
			if tt.want == nil {
				assertMetrics(t, got, map[string]float64{"unsupported_demand_unknown": 1}, "unsupported_demand")
			} else {
				assertMetrics(
					t,
					got,
					map[string]float64{"unsupported_demand": *tt.want, "unsupported_demand_numerator": *tt.want},
				)
			}
		})
	}
}

func TestReviewRequiresEvidence(t *testing.T) {
	bad := &Observation{Value: new(false), Evidence: "  "}
	for _, j := range []Judgment{{Material: bad}, {Actionable: bad}, {Mandatory: bad}, {Unsupported: bad}} {
		j.Manual = &Verdict{Outcome: "invalid", ID: "x", Axis: "controls"}
		g := Grades{Clean: true, Findings: map[string]Judgment{"r": j}}
		if got, err := Score(
			packet(),
			bench.Response{Findings: []bench.Finding{{ID: "r"}}},
			g,
		); err == nil ||
			got != nil {
			t.Errorf("accepted unsupported grade: %v", got)
		}
	}
	if _, err := Score(
		bench.Case{Input: bench.Input{Kind: "engineering"}},
		bench.Response{},
		Grades{Restraint: true},
	); err == nil {
		t.Error("accepted Review grades on engineering")
	}
}

func TestExplicitSupportIsIndependentOfIdentity(t *testing.T) {
	c := packet(bench.Finding{ID: "a", Basis: "verified", Axis: "rigidity"})
	g := Grades{Findings: map[string]Judgment{
		"r": {Manual: &Verdict{Outcome: "match", ID: "a"}, Supported: new(false)},
	}}
	g.Findings["copy"] = Judgment{Astra: &Verdict{Outcome: "match", ID: "a"}}
	got, err := Score(c, bench.Response{Findings: []bench.Finding{{ID: "r"}, {ID: "copy"}}}, g)
	if err != nil {
		t.Fatal(err)
	}
	assertMetrics(t, got, map[string]float64{"precision": 1, "verified_recall": 1, "supported_precision": 0})
}

func TestReviewCounts(t *testing.T) {
	for _, n := range []string{"unrecognized", "unknown_denominator", "closure_recall_unknown", "clean_pass_unknown_rigidity", "bad_denominator_conformance", "materiality_unknown_unsupported"} {
		if IsReviewCount(n) {
			t.Fatalf("unrecognized count %s", n)
		}
	}
	for _, name := range []string{"counterfactual_unknown", "clean_pass_denominator", "unsupported_demand_numerator"} {
		if !IsReviewCount(name) {
			t.Errorf("missing count %s", name)
		}
	}
	for _, a := range bench.Axes {
		c := packet(
			bench.Finding{ID: "a", Basis: "verified", Axis: a},
			bench.Finding{ID: "b", Basis: "closure", Axis: a},
		)
		r := bench.Response{Findings: []bench.Finding{{ID: "r"}, {ID: "s"}}}
		g := Grades{Findings: map[string]Judgment{
			"r": {Manual: &Verdict{Outcome: "match", ID: "a"}, Material: observed(false), Actionable: observed(true)},
			"s": {Manual: &Verdict{Outcome: "match", ID: "b"}},
		}}
		got, err := Score(c, r, g)
		if err != nil {
			t.Fatal(err)
		}
		for name := range got {
			want := strings.Contains(name, "_numerator") || strings.Contains(name, "_denominator") ||
				strings.Contains(name, "_unknown")
			if IsReviewCount(name) != want {
				t.Errorf("misclassified %s", name)
			}
		}
	}
}

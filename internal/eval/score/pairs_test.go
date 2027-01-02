package score

import (
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func pairTrial(id string) bench.Trial {
	return bench.Trial{
		CaseID:   id,
		Kind:     "discovery",
		Split:    "development",
		Cluster:  "example-timeout",
		Model:    "example-model",
		Route:    "example-route",
		Harness:  "example-harness",
		Effort:   "high",
		Pipeline: "one",
		Status:   "complete",
	}
}

func arm(name string, correct bool) *Counterfactual {
	return &Counterfactual{Family: "example-clamp", Arm: name, Correct: observed(correct)}
}

func TestScorePairs(t *testing.T) {
	for _, tt := range []struct {
		flag, accept bool
		want         float64
	}{{true, true, 1}, {false, true, 0}, {true, false, 0}, {false, false, 0}} {
		trials := []bench.Trial{pairTrial("a"), pairTrial("b")}
		trials[1].Metrics = map[string]float64{"first_round": 1}
		if err := ScorePairs(trials, []*Counterfactual{arm("accept", tt.accept), arm("flag", tt.flag)}); err != nil {
			t.Fatal(err)
		}
		assertMetrics(
			t,
			trials[1].Metrics,
			map[string]float64{
				"counterfactual":             tt.want,
				"counterfactual_numerator":   tt.want,
				"counterfactual_denominator": 1,
				"first_round":                1,
			},
			"counterfactual_unknown",
		)
		if len(trials[0].Metrics) > 0 {
			t.Error("pair counted twice")
		}
	}
}

func TestIncompletePairs(t *testing.T) {
	for name, change := range map[string]func(*bench.Trial, *Counterfactual){
		"repeat":   func(t *bench.Trial, _ *Counterfactual) { t.Repeat++ },
		"route":    func(t *bench.Trial, _ *Counterfactual) { t.Route += "2" },
		"model":    func(t *bench.Trial, _ *Counterfactual) { t.Model += "2" },
		"harness":  func(t *bench.Trial, _ *Counterfactual) { t.Harness += "2" },
		"pipeline": func(t *bench.Trial, _ *Counterfactual) { t.Pipeline = "three" },
		"effort":   func(t *bench.Trial, _ *Counterfactual) { t.Effort = "low" },
		"cluster":  func(t *bench.Trial, _ *Counterfactual) { t.Cluster += "2" },
		"split":    func(t *bench.Trial, _ *Counterfactual) { t.Split = "holdout" },
		"family":   func(_ *bench.Trial, a *Counterfactual) { a.Family += "2" },
		"failed":   func(t *bench.Trial, _ *Counterfactual) { t.Status = "blocked" },
		"unknown":  func(_ *bench.Trial, a *Counterfactual) { a.Correct = nil },
	} {
		t.Run(name, func(t *testing.T) {
			trials := []bench.Trial{pairTrial("a"), pairTrial("b")}
			arms := []*Counterfactual{arm("flag", false), arm("accept", true)}
			change(&trials[1], arms[1])
			if err := ScorePairs(trials, arms); err != nil {
				t.Fatal(err)
			}
			assertMetrics(
				t,
				trials[0].Metrics,
				map[string]float64{"counterfactual_unknown": 1},
				"counterfactual",
				"counterfactual_denominator",
			)
			assertMetrics(t, trials[1].Metrics, nil, "counterfactual")
		})
	}
	trials := []bench.Trial{pairTrial("a"), pairTrial("b")}
	if err := ScorePairs(trials, []*Counterfactual{nil, arm("accept", true)}); err != nil {
		t.Fatal(err)
	}
	assertMetrics(t, trials[1].Metrics, map[string]float64{"counterfactual_unknown": 1}, "counterfactual")
}

func TestInvalidPairs(t *testing.T) {
	trials := []bench.Trial{pairTrial("a"), pairTrial("b")}
	for _, arms := range [][]*Counterfactual{
		{arm("accept", true)},
		{arm("accept", true), arm("accept", true)},
		{arm("flag", true), arm("other", true)},
		{arm("flag", true), {Family: " ", Arm: "accept"}},
		{arm("flag", true), {Family: "f", Arm: "accept", Correct: &Observation{Value: new(true)}}},
	} {
		if err := ScorePairs(trials, arms); err == nil {
			t.Errorf("accepted invalid pair %v", arms)
		}
		if len(trials[0].Metrics)+len(trials[1].Metrics) != 0 {
			t.Fatal("modified metrics on error")
		}
	}
	trials[1].CaseID = "a"
	if err := ScorePairs(trials, []*Counterfactual{arm("accept", true), arm("flag", true)}); err == nil {
		t.Error("paired case with itself")
	}
	for _, c := range []bench.Case{packet(), {Input: bench.Input{Kind: "engineering"}}} {
		if _, err := Score(c, bench.Response{}, Grades{Counterfactual: arm("unknown", true)}); err == nil {
			t.Error("accepted invalid arm")
		}
	}
}

func TestFrozenPairAssignments(t *testing.T) {
	trials := []bench.Trial{pairTrial("a"), pairTrial("b"), pairTrial("a"), pairTrial("c")}
	trials[2].Repeat, trials[3].Repeat = 1, 1
	arms := []*Counterfactual{arm("flag", true), arm("accept", false), arm("flag", true), arm("accept", true)}
	if err := ScorePairs(trials, arms); err == nil {
		t.Fatal("replaced accept case on repeat")
	}
	trials[3].CaseID = "b"
	if err := ScorePairs(trials, arms); err != nil {
		t.Fatal(err)
	}
	assertMetrics(t, trials[0].Metrics, map[string]float64{"counterfactual": 0})
	assertMetrics(t, trials[2].Metrics, map[string]float64{"counterfactual": 1})
}

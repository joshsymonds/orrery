package score

import (
	"maps"
	"math"
	"slices"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func packet(evidence ...bench.Finding) bench.Case {
	return bench.Case{Input: bench.Input{Kind: "discovery"}, Gold: bench.Gold{Evidence: evidence}}
}

func check(t *testing.T, c bench.Case, r bench.Response, g Grades, want map[string]float64) {
	t.Helper()
	got, err := Score(c, r, g)
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("Score = %v, %v, want %v", got, err, want)
	}
}

// Include the full set of additional fields in the exact map comparisons.
func expectFraction(want map[string]float64, name, suffix string, yes, total float64) {
	want[name+suffix] = yes / total
	want[name+"_numerator"+suffix] = yes
	want[name+"_denominator"+suffix] = total
}

func expectReports(want map[string]float64, suffix string, valid, judged, unknown float64) {
	if judged > 0 {
		expectFraction(want, "precision", suffix, valid, judged)
		expectFraction(want, "supported_precision", suffix, valid, judged)
	}
	if unknown > 0 {
		want["supported_precision_unknown"+suffix] = unknown
	}
	want["actionability_unknown"+suffix] = judged + unknown
	want["materiality_unknown"+suffix] = judged + unknown
}

func TestDiscoveryUnion(t *testing.T) {
	c := packet(
		bench.Finding{ID: "a", Axis: "protective-controls", Basis: "verified"},
		bench.Finding{ID: "alias", Axis: "rigidity", Basis: "closure"},
		bench.Finding{ID: "b", Axis: "controls", Basis: "closure"},
		bench.Finding{ID: "c", Axis: "performance", Basis: "verified"},
		bench.Finding{ID: "d", Axis: "conformance", Basis: "candidate"},
	)
	r := bench.Response{Findings: []bench.Finding{
		{ID: "1", Axis: "rigidity", Claim: "first wording"},
		{ID: "2", Claim: "second wording"},
		{ID: "3"}, {ID: "4"}, {ID: "5"}, {ID: "6"}, {ID: "7"},
		{ID: "8", Claim: "x", Anchor: "y", Reproduce: "z"},
		{ID: "9", Claim: "x", Anchor: "y", Reproduce: "z"},
	}}
	g := Grades{
		Aliases: map[string]string{"alias": "a"},
		Findings: map[string]Judgment{
			"1": {Manual: &Verdict{Outcome: "match", ID: "a"}},
			"2": {Astra: &Verdict{Outcome: "match", ID: "alias"}},
			"3": {Manual: &Verdict{Outcome: "novel", ID: "n", Axis: "test_parsimony"}},
			"4": {Manual: &Verdict{Outcome: "novel", ID: "n", Axis: "parsimony"}},
			"5": {Manual: &Verdict{Outcome: "invalid", ID: "f", Axis: "controls"}},
			"6": {Manual: &Verdict{Outcome: "invalid", ID: "f", Axis: "controls"}},
			"8": {Manual: &Verdict{Outcome: "invalid", ID: "g", Axis: "rigidity"}},
		},
	}
	want := map[string]float64{
		"duplicates": 4, "unresolved": 1, "novel": 1, "false_positives": 2, "omissions": 2,
		"precision": .5, "precision_controls": .5, "precision_parsimony": 1, "precision_rigidity": 0,
		"recall": 1.0 / 3, "recall_controls": .5, "recall_performance": 0,
	}
	expectFraction(want, "verified_recall", "", 1, 2)
	expectFraction(want, "verified_recall", "_controls", 1, 1)
	expectFraction(want, "verified_recall", "_performance", 0, 1)
	expectFraction(want, "closure_recall", "", 0, 1)
	expectFraction(want, "closure_recall", "_controls", 0, 1)
	expectReports(want, "", 2, 4, 1)
	expectReports(want, "_controls", 1, 2, 0)
	expectReports(want, "_parsimony", 1, 1, 0)
	expectReports(want, "_rigidity", 0, 1, 0)
	check(t, c, r, g, want)
	slices.Reverse(r.Findings)
	slices.Reverse(c.Gold.Evidence)
	check(t, c, r, g, want)
}

func TestCandidateFieldsCannotEstablishTruth(t *testing.T) {
	f := bench.Finding{ID: "k", Claim: "x", Anchor: "y", Reproduce: "z", Basis: "verified", Axis: "performance"}
	r := bench.Response{Findings: []bench.Finding{f, {ID: "r", Claim: "x"}}}
	want := map[string]float64{
		"duplicates": 0, "unresolved": 2, "novel": 0, "false_positives": 0,
		"recall": 0, "recall_performance": 0, "omissions": 1,
	}
	expectFraction(want, "verified_recall", "", 0, 1)
	expectFraction(want, "verified_recall", "_performance", 0, 1)
	expectReports(want, "", 0, 0, 2)
	check(t, packet(f), r, Grades{}, want)
}

func TestCleanControls(t *testing.T) {
	g := Grades{Clean: true}
	want := map[string]float64{
		"duplicates":      0,
		"unresolved":      0,
		"novel":           0,
		"false_positives": 0,
		"omissions":       0,
		"clean_pass":      1,
	}
	expectFraction(want, "clean_pass", "", 1, 1)
	expectFraction(want, "unsupported_demand", "", 0, 1)
	check(t, packet(), bench.Response{}, g, want)
	r := bench.Response{Findings: []bench.Finding{{ID: "r"}}}
	for _, name := range []string{"clean_pass", "unsupported_demand"} {
		delete(want, name)
		delete(want, name+"_numerator")
		delete(want, name+"_denominator")
		want[name+"_unknown"] = 1
	}
	expectReports(want, "", 0, 0, 1)
	want["unresolved"] = 1
	check(t, packet(), r, g, want)
	g.Findings = map[string]Judgment{"r": {Manual: &Verdict{Outcome: "invalid", ID: "f", Axis: "conformance"}}}
	delete(want, "clean_pass_unknown")
	delete(want, "supported_precision_unknown")
	expectFraction(want, "clean_pass", "", 0, 1)
	expectReports(want, "", 0, 1, 0)
	expectReports(want, "_conformance", 0, 1, 0)
	want["unresolved"], want["false_positives"] = 0, 1
	want["precision"], want["precision_conformance"], want["clean_pass"] = 0, 0, 0
	check(t, packet(), r, g, want)
	g.Findings["r"] = Judgment{Manual: &Verdict{Outcome: "novel", ID: "n", Axis: "conformance"}}
	delete(want, "clean_pass")
	delete(want, "clean_pass_numerator")
	delete(want, "clean_pass_denominator")
	want["clean_pass_unknown"] = 1
	expectReports(want, "", 1, 1, 0)
	expectReports(want, "_conformance", 1, 1, 0)
	want["novel"], want["false_positives"] = 1, 0
	want["precision"], want["precision_conformance"] = 1, 1
	check(t, packet(), r, g, want)
}

func TestBridge(t *testing.T) {
	c := packet(
		bench.Finding{ID: "a", Basis: "verified", Axis: "controls"},
		bench.Finding{ID: "b", Basis: "verified", Axis: "performance"},
	)
	r := bench.Response{Findings: []bench.Finding{{ID: "r"}}}
	high, low := new(.9), new(.1)
	decisive := map[string]*float64{"alias": high, "b": low}
	matchA := &Verdict{Outcome: "match", ID: "a"}
	matchB := &Verdict{Outcome: "match", ID: "b"}
	abstain := &Verdict{Outcome: "unresolved"}
	for _, tc := range []struct {
		name          string
		probs         map[string]*float64
		supported     *bool
		astra, manual *Verdict
		axis          string
	}{
		{"boundaries", decisive, new(true), nil, nil, "controls"},
		{"missing support", decisive, nil, nil, nil, ""},
		{"unsupported", decisive, new(false), nil, nil, ""},
		{"ambiguous", map[string]*float64{"a": high, "b": high}, new(true), nil, nil, ""},
		{"uncertain alternative", map[string]*float64{"a": high, "b": new(.11)}, new(true), nil, nil, ""},
		{"weak", map[string]*float64{"a": new(.89), "b": low}, new(true), nil, nil, ""},
		{"all different", map[string]*float64{"a": low, "b": low}, new(true), nil, nil, ""},
		{"incomplete", map[string]*float64{"a": high}, new(true), nil, nil, ""},
		{"null", map[string]*float64{"a": high, "b": nil}, new(true), nil, nil, ""},
		{"astra override", decisive, new(true), matchB, nil, "performance"},
		{"astra without support", decisive, nil, matchB, nil, "performance"},
		{"manual override", decisive, new(false), matchB, matchA, "controls"},
		{"explicit abstention", decisive, new(true), matchB, abstain, ""},
		{"astra abstention", decisive, new(true), abstain, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := Grades{
				Aliases:    map[string]string{"alias": "a"},
				Thresholds: &Thresholds{Reject: .1, Accept: .9},
				Findings: map[string]Judgment{"r": {
					Probabilities: tc.probs, Supported: tc.supported, Manual: tc.manual, Astra: tc.astra,
				}},
			}
			want := map[string]float64{
				"duplicates":         0,
				"novel":              0,
				"false_positives":    0,
				"unresolved":         1,
				"omissions":          2,
				"recall":             0,
				"recall_controls":    0,
				"recall_performance": 0,
			}
			if tc.axis != "" {
				want["unresolved"], want["omissions"], want["recall"] = 0, 1, .5
				want["recall_"+tc.axis], want["precision_"+tc.axis], want["precision"] = 1, 1, 1
				expectReports(want, "", 1, 1, 0)
				expectReports(want, "_"+tc.axis, 1, 1, 0)
				if tc.supported != nil && !*tc.supported {
					expectFraction(want, "supported_precision", "", 0, 1)
					expectFraction(want, "supported_precision", "_"+tc.axis, 0, 1)
				}
			} else {
				expectReports(want, "", 0, 0, 1)
			}
			expectFraction(want, "verified_recall", "", 2*want["recall"], 2)
			for _, suffix := range []string{"_controls", "_performance"} {
				expectFraction(want, "verified_recall", suffix, want["recall"+suffix], 1)
			}
			check(t, c, r, g, want)
		})
	}
}

func TestEngineering(t *testing.T) {
	c := bench.Case{
		Input: bench.Input{Kind: "engineering"},
		Gold:  bench.Gold{Oracle: &bench.Oracle{Patch: "same", Check: []string{"unused"}}},
	}
	r := bench.Response{Patch: "same", Summary: "passes"}
	if _, err := Score(c, r, Grades{Clean: true}); err == nil {
		t.Error("accepted discovery grades on engineering case")
	}
	check(t, c, r, Grades{}, map[string]float64{})
	g := Grades{Behavior: new(true), Scope: new(0.0), Tests: new(1.0), Maintainability: new(.5)}
	want := map[string]float64{"behavior": 1, "scope": 0, "tests": 1, "maintainability": .5}
	check(t, c, r, g, want)
	g.Preservation = new(false)
	want["preservation"], want["success"] = 0, 0
	check(t, c, r, g, want)
	g.Preservation = new(true)
	want["preservation"], want["success"] = 1, 1
	check(t, c, bench.Response{Patch: "different"}, g, want)
	for _, v := range []float64{-1, 1.2, math.NaN(), math.Inf(1)} {
		if _, err := Score(c, r, Grades{Tests: &v}); err == nil {
			t.Errorf("accepted grade %v", v)
		}
	}
}

func TestInvalidInputs(t *testing.T) {
	f := bench.Finding{ID: "a", Basis: "verified", Axis: "controls"}
	c := packet(f)
	r := bench.Response{Findings: []bench.Finding{{ID: "one"}, {ID: "two"}}}
	thresholds := &Thresholds{Reject: .1, Accept: .9}
	for name, g := range map[string]Grades{
		"alias cycle":         {Aliases: map[string]string{"a": "b", "b": "a"}},
		"clean with evidence": {Clean: true},
		"dangling grade":      {Findings: map[string]Judgment{"missing": {}}},
		"engineering":         {Behavior: new(false)},
		"reversed thresholds": {Thresholds: &Thresholds{Reject: .9, Accept: .1}},
		"no thresholds":       {Findings: map[string]Judgment{"one": {Probabilities: map[string]*float64{"a": new(.99)}}}},
		"invalid probability": {Thresholds: thresholds, Findings: map[string]Judgment{"one": {Probabilities: map[string]*float64{"a": new(math.NaN())}}}},
		"repeated target":     {Aliases: map[string]string{"b": "a"}, Thresholds: thresholds, Findings: map[string]Judgment{"one": {Probabilities: map[string]*float64{"a": new(.99), "b": new(.1)}}}},
		"untrusted match":     {Findings: map[string]Judgment{"one": {Manual: &Verdict{Outcome: "match", ID: "missing"}}}},
		"known as novel":      {Aliases: map[string]string{"b": "a"}, Findings: map[string]Judgment{"one": {Manual: &Verdict{Outcome: "novel", ID: "b", Axis: "rigidity"}}}},
		"missing canonical":   {Findings: map[string]Judgment{"one": {Manual: &Verdict{Outcome: "novel", Axis: "controls"}}}},
		"conflicting reviews": {Findings: map[string]Judgment{
			"one": {Manual: &Verdict{Outcome: "novel", ID: "n", Axis: "rigidity"}},
			"two": {Manual: &Verdict{Outcome: "invalid", ID: "n", Axis: "rigidity"}},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := Score(c, r, g); err == nil || got != nil {
				t.Errorf("accepted invalid grades: %v", got)
			}
		})
	}
	for _, bad := range []bench.Case{{}, packet(f, f), packet(bench.Finding{ID: "x", Axis: "unknown", Basis: "closure"}), packet(bench.Finding{ID: "x", Basis: "unknown"})} {
		if _, err := Score(bad, r, Grades{}); err == nil {
			t.Error("accepted invalid case")
		}
	}
	r.Findings[1].ID = "one"
	if _, err := Score(c, r, Grades{}); err == nil {
		t.Error("accepted repeated finding ID")
	}
}

func TestConflictingCopiesAndMalformedOverrides(t *testing.T) {
	c := packet(bench.Finding{ID: "a", Basis: "verified", Axis: "controls"})
	f := bench.Finding{ID: "r", Claim: "x", Anchor: "y", Reproduce: "z"}
	r := bench.Response{Findings: []bench.Finding{f, f}}
	r.Findings[1].ID = "s"
	for _, v := range []Verdict{
		{Outcome: "invalid", ID: "f", Axis: "controls"}, // conflicts with the identical matched report
		{Outcome: "novel", ID: "n", Axis: "unknown"},
		{Outcome: "unresolved", ID: "a"},
		{Outcome: "unknown"},
	} {
		g := Grades{Findings: map[string]Judgment{
			"r": {Manual: &Verdict{Outcome: "match", ID: "a"}},
			"s": {Manual: &v},
		}}
		if _, err := Score(c, r, g); err == nil {
			t.Errorf("accepted verdict %+v", v)
		}
	}
}

func TestOverrideCannotHideInvalidComparison(t *testing.T) {
	c := packet(bench.Finding{ID: "known", Basis: "verified", Axis: "controls"})
	r := bench.Response{Findings: []bench.Finding{{ID: "claim"}}}
	g := Grades{
		Thresholds: &Thresholds{Reject: .1, Accept: .9},
		Findings: map[string]Judgment{"claim": {
			Manual:        &Verdict{Outcome: "match", ID: "known"},
			Probabilities: map[string]*float64{"known": new(1.1)},
		}},
	}
	if got, err := Score(c, r, g); err == nil || got != nil {
		t.Fatalf("invalid comparison with manual override returned %v, %v", got, err)
	}
}

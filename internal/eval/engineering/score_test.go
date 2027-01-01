package engineering

import (
	"encoding/json/v2"
	"maps"
	"testing"
)

func check(t *testing.T, g Grades, want map[string]float64) {
	t.Helper()
	got, err := Score(g)
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("Score = %v, %v, want %v", got, err, want)
	}
}

func TestObligations(t *testing.T) {
	check(t, Grades{}, nil)
	g := Grades{Obligations: map[string]Decision{
		"override":  {"yes", "check-1"},
		"fallback":  {"yes", "check-2"},
		"zero":      {"no", "check-3"},
		"reload":    {"unknown", "missing-log"},
		"migration": {"na", "contract"},
	}}
	check(t, g, map[string]float64{
		"obligation_yes": 2, "obligation_no": 1, "obligation_unknown": 1, "obligation_na": 1,
		"specification": 2.0 / 3, "specification_coverage": .75,
	})
	g.Obligations = map[string]Decision{"reload": {"unknown", "gap"}}
	check(t, g, map[string]float64{
		"obligation_yes": 0, "obligation_no": 0, "obligation_unknown": 1, "obligation_na": 0,
		"specification_coverage": 0,
	})
	g.Obligations["reload"] = Decision{"na", "brief"}
	check(t, g, map[string]float64{
		"obligation_yes": 0, "obligation_no": 0, "obligation_unknown": 0, "obligation_na": 1,
	})
}

func TestSeparateDimensionsAndSupplementalChecks(t *testing.T) {
	yes := &Decision{"yes", "diff-1"}
	no := &Decision{"no", "diff-2"}
	check(t, Grades{
		Reuse: yes, Idiom: no, Architecture: yes, Simplicity: yes, Scope: no,
		BehaviorFocused: no, Deterministic: yes, IncidentalCoupling: yes,
		Performance: &Decision{"unknown", "no-load-run"}, Controls: &Decision{"na", "brief"},
		StrictBlockedByTestEdit: &Decision{"yes", "verifier-1"},
		Package:                 &Decision{"yes", "all-tests-1"}, ProductionBehavior: yes, ProductionPreservation: no,
	}, map[string]float64{
		"reuse": 1, "idiom": 0, "architecture": 1, "simplicity": 1, "engineering_scope": 0,
		"behavior_focused": 0, "deterministic": 1, "incidental_coupling": 1,
		"reuse_coverage": 1, "idiom_coverage": 1, "architecture_coverage": 1, "simplicity_coverage": 1,
		"engineering_scope_coverage": 1, "behavior_focused_coverage": 1,
		"deterministic_coverage": 1, "incidental_coupling_coverage": 1, "performance_coverage": 0,
		"strict_blocked_by_test_edit": 1, "strict_blocked_by_test_edit_coverage": 1,
		"package_pass": 1, "package_pass_coverage": 1,
		"production_behavior": 1, "production_behavior_coverage": 1,
		"production_preservation": 0, "production_preservation_coverage": 1,
	})
}

func TestRestrictionNeedsChoiceAndAuthority(t *testing.T) {
	for _, tc := range []struct {
		lost, authorized string
		want             *float64
	}{
		{"no", "na", new(0.0)},
		{"yes", "yes", new(0.0)},
		{"yes", "no", new(1.0)},
		{"yes", "unknown", nil},
		{"unknown", "no", nil},
	} {
		g := Grades{
			ChoiceLost:            &Decision{tc.lost, "acceptance"},
			RestrictionAuthorized: &Decision{tc.authorized, "contract"},
		}
		got, err := Score(g)
		v, ok := got["invented_restriction"]
		if err != nil || ok != (tc.want != nil) || ok && (v != *tc.want || got["invented_restriction_coverage"] != 1) {
			t.Errorf("%+v: %v, %v", tc, got, err)
		}
	}
	check(t, Grades{ChoiceLost: &Decision{"yes", "lost"}}, map[string]float64{
		"choice_lost": 1, "choice_lost_coverage": 1, "invented_restriction_coverage": 0,
	})
}

func TestInvalidEvidence(t *testing.T) {
	for _, g := range []Grades{
		{Obligations: map[string]Decision{" ": {"yes", "check"}}},
		{Obligations: map[string]Decision{"x": {"no", " "}}},
		{Obligations: map[string]Decision{"x": {"likely", "check"}}},
		{Controls: &Decision{"unknown", ""}},
		{Performance: &Decision{"na", "\t"}},
		{Scope: &Decision{"maybe", "review"}},
		{Package: &Decision{"yes", ""}},
	} {
		if m, err := Score(g); err == nil || m != nil {
			t.Errorf("accepted %+v: %v, %v", g, m, err)
		}
	}
}

func TestRejectSummaryAsHistory(t *testing.T) {
	for _, input := range []string{
		`{"TDD":{"Summary":"red before green"}}`,
		`{"TDD":{"Outcome":"yes","Ref":"summary"}}`,
		`{"TDD":true}`, `{"Behavior":true}`,
		`{"Obligations":{"x":{"Outcome":"yes","Ref":"a"},"x":{"Outcome":"no","Ref":"b"}}}`,
	} {
		var g Grades
		if err := json.Unmarshal([]byte(input), &g, json.RejectUnknownMembers(true)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

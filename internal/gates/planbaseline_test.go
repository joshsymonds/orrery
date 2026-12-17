package gates

import "testing"

func TestPlanBaselineOptIn(t *testing.T) {
	t.Parallel()
	const gate = "[gates.check]\nargv=['scripts/check']\nlimit=60\n"
	const opt = "plan_baseline=true\n"
	for _, on := range []bool{false, true} {
		source := gate
		if on {
			source += opt
		}
		gs, err := ParseProject(testPath, []byte(source))
		if err != nil || len(gs) != 1 || gs[0].PlanBaseline != on {
			t.Fatalf("project opt-in %t: %v %v", on, gs, err)
		}
	}
	if _, err := ParseFile(testPath, []byte(gate+opt)); err == nil {
		t.Fatal("user config opted a project in")
	}
	for _, source := range []string{gate + "always=true\n", "[gates.review]\nagent='reviewer'\nlimit=60\nmust=['checked']\n"} {
		if _, err := ParseProject(testPath, []byte(source+opt)); err == nil {
			t.Fatal("shared an independent gate")
		}
	}
}

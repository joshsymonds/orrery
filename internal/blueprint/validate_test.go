package blueprint

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func demonstration() *v1.EpicContract {
	return &v1.EpicContract{
		Requirements: []*v1.EpicRequirement{{Id: "R1"}, {Id: "R2"}},
		Blueprints: []*v1.DesignBlueprint{{
			Id: "stage", Title: "On stage", Revision: 1,
			References: []*v1.EvidenceSource{{Path: "refs/Stage 1.svg", Commit: strings.Repeat("a", 40)}},
			Scenarios: []*v1.BlueprintScenario{
				{
					Id:           "pause",
					Stimulus:     "Pause",
					Expected:     "Freeze",
					Simulated:    "clock",
					Requirements: []string{"R1", "R2"},
				},
				{Id: "room", Open: "Measure latency in the room"},
			},
		}},
	}
}

func TestValidateBlueprints(t *testing.T) {
	t.Parallel()
	c := demonstration()
	if err := Validate(c); err != nil {
		t.Fatal(err)
	}
	c.Requirements = nil
	b := c.Blueprints[0]
	b.References[0].Commit = strings.Repeat("0a", 32)
	b.Scenarios = b.Scenarios[1:]
	if err := Validate(c); err != nil {
		t.Fatalf("entirely open: %v", err)
	}
	if err := Validate(&v1.EpicContract{Requirements: []*v1.EpicRequirement{nil}}); err != nil {
		t.Fatalf("unrelated contract: %v", err)
	}
}

func TestRefuseBlueprints(t *testing.T) {
	t.Parallel()
	type example struct {
		contract  *v1.EpicContract
		blueprint *v1.DesignBlueprint
		scenario  *v1.BlueprintScenario
	}
	for _, tc := range []struct {
		name, field string
		change      func(example)
	}{
		{"duplicate", "blueprints[1].id", func(e example) { e.contract.Blueprints = append(e.contract.Blueprints, e.blueprint) }},
		{"empty", "id", func(e example) { e.blueprint.Id = " " }},
		{"title", "title", func(e example) { e.blueprint.Title = "" }},
		{"revision", "revision", func(e example) { e.blueprint.Revision = 0 }},
		{"no files", "references", func(e example) { e.blueprint.References = nil }},
		{"no scenarios", "scenarios", func(e example) { e.blueprint.Scenarios = nil }},
		{"blank scenario", "scenarios[0].id", func(e example) { e.scenario.Id = "" }},
		{"reused scenario", "scenarios[1].id", func(e example) { e.scenario.Id = "room" }},
		{"open owner observation", "open", func(e example) { e.blueprint.Scenarios[1].OwnerJudgment = true }},
		{"open claim", "open", func(e example) { e.scenario.Open = "Unsure" }},
		{"open simulation", "open", func(e example) { e.blueprint.Scenarios[1].Simulated = "clock" }},
		{"missing stimulus", "stimulus", func(e example) { e.scenario.Stimulus = " " }},
		{"missing result", "expected", func(e example) { e.scenario.Expected = "" }},
		{"unmapped", "requirements", func(e example) { e.scenario.Requirements = nil }},
		{"unknown", "R3", func(e example) { e.scenario.Requirements[1] = "R3" }},
		{"duplicate mapping", "requirements[1]", func(e example) { e.scenario.Requirements[1] = "R1" }},
		{"duplicate requirement", "requirements[1]", func(e example) { e.contract.Requirements[1].Id = "R1" }},
		{"noncanonical", "R01", func(e example) { e.contract.Requirements[0].Id, e.scenario.Requirements[0] = "R01", "R01" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := demonstration()
			b := c.Blueprints[0]
			tc.change(example{c, b, b.Scenarios[0]})
			if err := Validate(c); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("got %v, want error naming %s", err, tc.field)
			}
		})
	}
}

func TestRefuseBlueprintPins(t *testing.T) {
	t.Parallel()
	c := demonstration()
	r := c.Blueprints[0].References[0]
	for _, name := range []string{"", ".", "..", "/absolute", "../up", "a/../b", "a/./b", "a//b", "a/", "a\x00", "a\nb", `..\x`, "C:/x", ".git/config"} {
		r.Path = name
		if err := Validate(c); err == nil || !strings.Contains(err.Error(), "references[0].path") {
			t.Errorf("path %q: %v", name, err)
		}
	}
	r.Path = "file"
	for _, commit := range []string{"HEAD", "abc1234", strings.Repeat("A", 40), strings.Repeat("z", 64), strings.Repeat("a", 41)} {
		r.Commit = commit
		if err := Validate(c); err == nil || !strings.Contains(err.Error(), "references[0].commit") {
			t.Errorf("commit %q: %v", commit, err)
		}
	}
}

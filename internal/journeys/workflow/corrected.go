package workflow

import (
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/planner"
)

// FarewellRemembered is a farewell writer's plausible mistake. It keeps the greeting so it is asked only once, and
// appends to what it kept. The first farewell is right, so every test that takes leave once passes. Each later one
// says goodbye again.
const FarewellRemembered = `package main

// parting keeps the greeting between farewells.
var parting string

// farewell returns the line the program says on leaving.
func farewell() string {
	if parting == "" {
		parting = greeting()
	}
	parting += ", goodbye"
	return parting
}
`

// RepeatedWitness is FarewellTestFile as the correction leaves it. It fails on FarewellRemembered.
const RepeatedWitness = `package main

import "testing"

func TestFarewell(t *testing.T) {
	want := greeting() + ", goodbye"
	for i := range 2 {
		if got := farewell(); got != want {
			t.Errorf("farewell %d = %q, want %q", i+1, got, want)
		}
	}
}
`

// ShippedWitnessPasses is what the shipped test shows on the shipped defect, so the correction's baseline succeeds.
const ShippedWitnessPasses = "--- PASS: " + FarewellTest

// CorrectionPlanner plans the released farewell's correction. The shipped test passes at the base, so only the
// stronger test, reproduced there, can show the defect.
func CorrectionPlanner() ([]byte, error) {
	task := &planner.Task{
		Writer:       Writer,
		WriterReason: "One expression and one stronger test fit a bounded edit at the implementer's cost.",
		Title:        "Say the same farewell every time",
		Deliverable: "farewell() returns greeting() followed by \", goodbye\" on every call and keeps nothing between " +
			"calls. The greeting still says hello. " + FarewellTest + " takes leave twice.",
		Files:        []string{FarewellFile, FarewellTestFile},
		TestChanges:  []string{FarewellTestFile},
		Requirements: []string{Requirement, FarewellRequirement},
		Contributes:  []string{},
		Gate:         Gate,
		Evidence: evidence.Item{
			Kind: evidence.KindTest, Tests: []string{FarewellTestFile},
			Capture: captureCommand(FarewellTest), Limit: captureLimit, Judge: Judge,
			Artifacts: []string{}, Supplied: []string{},
			Conclusion:    "The capture exits 0 and its -v output shows --- PASS: " + FarewellTest + ".",
			BaselineShows: ShippedWitnessPasses,
		},
	}
	return taskPlan(
		task, FarewellRequirement,
		"One task replaces the remembered text and strengthens the test that missed it.",
		"The stronger "+FarewellTest+" fails at the released base, where the second farewell says goodbye twice.",
		nil,
	)
}

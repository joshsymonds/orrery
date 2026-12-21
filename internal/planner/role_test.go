package planner

import (
	"regexp"
	"strings"
	"testing"
)

// TestRoleNamesTheTaskGateAndEvidenceItem asserts that the role text tells the planner a task names a gate and an
// evidence item, and the parts of that item: capture, supplied, conclusion and judge.
func TestRoleNamesTheTaskGateAndEvidenceItem(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, word := range []string{"gate", "evidence", "capture", "supplied", "conclusion", "judge"} {
		pattern := regexp.MustCompile(`\b` + word + `\b`)
		if !pattern.MatchString(role) {
			t.Errorf("role text does not name %q", word)
		}
	}
}

// TestRoleSaysTheCheckSendsBackAnUnknownGateOrJudge asserts that the paragraph on the check's send-back names an
// unknown gate and a judge that does not resolve.
func TestRoleSaysTheCheckSendsBackAnUnknownGateOrJudge(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{"sends back", "an unknown gate", "a judge that does not resolve"} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}

// TestRoleNoLongerAsksForACheckCommand asserts that the role text no longer asks a task for a check command.
func TestRoleNoLongerAsksForACheckCommand(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	if strings.Contains(role, "check command") {
		t.Errorf("role text still asks for a check command")
	}
}

// TestRoleNamesTheEvidenceKindAndItsThreeValues asserts that the role text names the kind of an evidence item and says
// it is test, capture or supplied.
func TestRoleNamesTheEvidenceKindAndItsThreeValues(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	pattern := regexp.MustCompile(`\bkind is test, capture or supplied\b`)
	if !pattern.MatchString(role) {
		t.Errorf("role text does not say the evidence kind is test, capture or supplied")
	}
}

// TestRoleNamesTheTestsOfATestItem asserts that the role text names the tests field and the test item that lists it.
func TestRoleNamesTheTestsOfATestItem(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, pattern := range []string{`\btests\b`, `\btest item\b`} {
		if !regexp.MustCompile(pattern).MatchString(role) {
			t.Errorf("role text does not match %q", pattern)
		}
	}
}

// TestRoleSaysEachRequirementIsClaimedByExactlyOneTask asserts that the role text says a Requirement is claimed by
// exactly one task.
func TestRoleSaysEachRequirementIsClaimedByExactlyOneTask(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	if !strings.Contains(role, "claimed by exactly one task") {
		t.Errorf("role text does not say each Requirement is claimed by exactly one task")
	}
}

// TestRoleNamesContributes asserts that the role text names contributes, the list of Requirements a task advances
// without claiming.
func TestRoleNamesContributes(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	if !regexp.MustCompile(`\bcontributes\b`).MatchString(role) {
		t.Errorf("role text does not name contributes")
	}
}

// TestRoleSaysOutcomeCompleteNeedsEveryRequirementClaimed asserts that the role text ties outcome complete to every
// Requirement of the contract being claimed.
func TestRoleSaysOutcomeCompleteNeedsEveryRequirementClaimed(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	if !strings.Contains(role, "complete when every Requirement needing a task is claimed") {
		t.Errorf("role text does not say outcome complete needs every Requirement claimed")
	}
}

// TestRoleNamesTheUnclaimedRequirementsSection asserts that the role text names the prompt section that lists each
// Requirement no live task claims, under the heading the prompt renders it with.
func TestRoleNamesTheUnclaimedRequirementsSection(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	if !strings.Contains(role, "Unclaimed requirements") {
		t.Errorf("role text does not name the Unclaimed requirements section")
	}
}

// TestRoleSaysALedgerTriggerCorrectsItsFindingsAndNothingElse asserts that the role text names a ledger trigger, says to
// correct each listed finding and nothing else.
func TestRoleSaysALedgerTriggerCorrectsItsFindingsAndNothingElse(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{`"ledger:"`, "correct each listed finding", "nothing else"} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}

// TestRoleSaysWhatParksWakeThePlannerAndWhatItDoesAboutEach asserts that the role text says a park may name a branch
// or a ref move, names the ref guard, and says the planner answers a park with hand_over when the choice is the owner's.
func TestRoleSaysWhatParksWakeThePlannerAndWhatItDoesAboutEach(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{"checked out elsewhere", "ref guard", "hand_over"} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}

// TestRoleNamesTestChangesAndNoTaskSkipsItsEvidence asserts that the role text names test_changes, says each of its files
// must be one of the task's files, and says a task never skips its own evidence test.
func TestRoleNamesTestChangesAndNoTaskSkipsItsEvidence(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{"test_changes", "one of the task's files", "a task never skips its own evidence test"} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}

func TestRoleBriefCarriesTaskDecisionsInTheDeliverable(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, text := range []string{role, brief} {
		for _, want := range []string{
			"Put the constraints the engineer must follow in the deliverable",
			"split descendants, change_approach and reopen_design",
			"send_back reasons that reach an engineer",
			"Keep verifier-only fields and verdict instructions out of engineer assignments",
			"Put the measurement in the evidence capture",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("role text lacks %q", want)
			}
		}
	}
}

// TestRoleDeliverableStatesOutcomesAndChecksRuntimeFacts asserts that the role text says a deliverable states outcomes,
// and that a runtime fact it names is either checked, with the command or file:line that showed it at the base, or
// marked unchecked in the deliverable's own words.
func TestRoleDeliverableStatesOutcomesAndChecksRuntimeFacts(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	t.Run(
		"the planner role says a deliverable states outcomes and checks or marks its runtime facts",
		func(t *testing.T) {
			t.Parallel()
			for _, want := range []string{
				"a deliverable states outcomes",
				"the command or file:line that showed it at the base",
				"marked unchecked in the deliverable's own words",
			} {
				if !strings.Contains(role, want) {
					t.Errorf("role text lacks %q", want)
				}
			}
		},
	)
}

// TestRoleEvidenceShown: the role text says how the evidence judge reads a capture, so a conclusion is a list of what
// the output shows.
func TestRoleEvidenceShown(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	t.Run("the planner role says the judge reads the capture's exit and output strictly", func(t *testing.T) {
		t.Parallel()
		want := "The evidence judge reads the capture's exit and output strictly and fails any clause they do not " +
			"visibly show"
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	})
}

// TestRoleTellsThePlannerWhatFailsATaskBeforeItsCodeDoes: the role text names the plan mistakes that fail a task whose
// code is right: a conclusion that holds at the base, a test item for a change of tests only, a spent line tried again,
// and a deliverable that forbids the change its gate needs. A test item on tests only is the planner's call, which no
// check refuses, so the role states no such refusal.
func TestRoleTellsThePlannerWhatFailsATaskBeforeItsCodeDoes(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{
		"identify an observable difference that exposes the defect",
		"If it already satisfies the claim, reassess the work.",
		"So a task that only adds tests for behavior the base already has, rewrites a test, or fixes a flake takes " +
			"kind capture with no tests.",
		"A further try of a spent line is your judgment",
		"Ask the owner a catastrophe question only to give up on the change or to change its scope",
		"So a deliverable never forbids such a change.",
		"its implementer declares its changes as gate-needed, and the Change's conformance review reads that " +
			"declaration.",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
	if absent := "The check refuses kind test"; strings.Contains(role, absent) {
		t.Errorf("role text states a refusal no check makes: %q", absent)
	}
}

// TestRoleMakesReconcilingWithOriginThePlannersJob: the role text tells the planner that a conflict with origin's main,
// or origin's changes breaking the Change, is the planner's to reconcile by a task or an evidence amendment, and that it
// asks only when reconciling would drop content from a Requirement.
func TestRoleMakesReconcilingWithOriginThePlannersJob(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{
		"When a merge with origin's default branch conflicts, or origin's changes break the Change's tasks, gates or " +
			"evidence, " +
			"reconciling is your job, not the owner's",
		"plan a task that reconciles the Change with origin's default branch",
		"When a Requirement's evidence no longer runs on the new base, use the proof route in the planner brief",
		"If reconciling would drop content from a Requirement, flag the threat to the Director",
		"For a planned Change, never return amend_evidence",
		"Read the exact canonical claim and proof with plan_get",
		"return a question to the steering Director",
		"plan_decide revise",
		"Only on older work without a Plan",
		"Never call plan_decide as planner",
		"meaningfully changed or threatened",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}

// TestRoleInterfaceWave asserts that the prompt tells the planner to return the Change's interfaces and stubs as design
// tasks, and that a plan with no interfaces returns no design task and says why in a decision.
func TestRoleInterfaceWave(t *testing.T) {
	t.Parallel()
	prompt := promptOf(t, syntheticEpic(), 2, syntheticTriggers())
	for _, want := range []string{
		"Return the Change's interfaces and stubs as design tasks",
		"With no interfaces to define, omit design tasks. Explain a non-obvious choice in decisions.",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

// TestRoleDependsOn asserts that the prompt describes depends_on, with each entry a T<n> or the exact title of another
// task in the return, says a task starts once every task it depends on is integrated, and no longer carries the
// start-now rule or the rule against naming an open task's file.
func TestRoleDependsOn(t *testing.T) {
	t.Parallel()
	prompt := promptOf(t, syntheticEpic(), 2, syntheticTriggers())
	for _, want := range []string{
		"depends_on: a JSON array of strings written as a string",
		"Each entry is T<n> for a task of an earlier turn, or the exact title of another task in this return",
		"starts once every task it depends on is integrated",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	for _, gone := range []string{
		"Plan only tasks that can start now",
		"Never name a file that an open task already owns",
	} {
		if strings.Contains(prompt, gone) {
			t.Errorf("prompt still contains %q", gone)
		}
	}
}

package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestEpicRowsTypedPromptShowsFailureVerbBeforeResponse: a failure with a verb has its response led by the verb, so the
// planner reads the verb before the response.
func TestEpicRowsTypedPromptShowsFailureVerbBeforeResponse(t *testing.T) {
	t.Parallel()
	epic := syntheticEpic()
	epic.Failures = []store.EpicFailure{
		{ID: "F1", Text: "a file owned twice", Rating: "serious", Verb: "reduce", Response: "R5 caps the retries"},
	}
	inOrder(t, promptOf(t, epic, 2, syntheticTriggers()),
		"- F1 [serious]: a file owned twice", "  response: reduce: R5 caps the retries", "Care: serious")
}

// TestEpicRowsTypedPromptShowsPremiseSurvivalBeforeIfWrong: a premise that says whether what the owner asked for
// survives it being wrong has its if-wrong clause led by survives or cannot survive, in the order the premises were
// given.
func TestEpicRowsTypedPromptShowsPremiseSurvivalBeforeIfWrong(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	epic := syntheticEpic()
	epic.Premises = []store.EpicPremise{
		{ID: "P1", Text: "the step runs in process", IfWrong: "use the service", Survives: &yes},
		{ID: "P2", Text: "the export runs once", IfWrong: "stop the export", Survives: &no},
	}
	inOrder(t, promptOf(t, epic, 2, syntheticTriggers()),
		"- P1: the step runs in process", "  if wrong: survives: use the service",
		"- P2: the export runs once", "  if wrong: cannot survive: stop the export",
		"Must Not Ship:")
}

// TestEpicRowsTypedPromptPrintsContractNamingNeitherAsBefore: a failure with no verb and a premise with no survival
// print their response and if-wrong clauses exactly as the contract wrote them, with no verb or survival led.
func TestEpicRowsTypedPromptPrintsContractNamingNeitherAsBefore(t *testing.T) {
	t.Parallel()
	epic := syntheticEpic()
	epic.Failures = []store.EpicFailure{
		{ID: "F1", Text: "a file owned twice", Rating: "serious", Response: "R4 a plain response"},
	}
	epic.Premises = []store.EpicPremise{
		{ID: "P1", Text: "the step runs in process", IfWrong: "use the service"},
	}
	prompt := promptOf(t, epic, 2, syntheticTriggers())
	inOrder(t, prompt,
		"- F1 [serious]: a file owned twice", "  response: R4 a plain response", "Care: serious",
		"- P1: the step runs in process", "  if wrong: use the service", "Must Not Ship:")
	if strings.Contains(prompt, "survives: ") {
		t.Errorf("prompt names a survival for a premise that says none")
	}
}

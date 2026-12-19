package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// A new Change has no failed task, review, park or release to recover. Only the private
// delivery's creation turn can omit those instructions. The rest of its input, including
// the tool guide, agreement and verification selection, must reach it unchanged.
func TestOrdinaryCreationOmitsRecoveryGuidance(t *testing.T) {
	t.Parallel()
	epic := promptSizeEpic()
	epic.Phase = "accepted"
	epic.Turns = []store.EpicTurn{{Seq: 1, State: "running"}}
	created := []store.EpicTrigger{{ID: "created", Cause: "epic created", State: "claimed", Turn: 1}}
	held := Held{Writers: []string{"feature: shared work"}}
	public, err := Prompt(epic, 1, created, nil, nil, held, store.ParkHistory{})
	if err != nil {
		t.Fatal(err)
	}
	held.ordinary = true
	initial, err := Prompt(epic, 1, created, nil, nil, held, store.ParkHistory{})
	if err != nil {
		t.Fatal(err)
	}
	const reading = "\n## Reading the Change\n"
	if strings.Contains(public, "<!-- recovery -->") || strings.Contains(initial, "<!-- recovery -->") {
		t.Fatal("role annotations reached the planner")
	}
	full, body, found := strings.Cut(public, reading)
	if !found || !strings.HasSuffix(initial, reading+body+selectionSection(true, epic)) {
		t.Fatal("ordinary planning lost or changed the turn context or verification selection")
	}
	t.Logf("ordinary creation omits %d role bytes", len(public)+len(selectionSection(true, epic))-len(initial))
	for _, guidance := range []string{
		"Each turn, call every open question",
		"A failure carries the judge's reason",
		`A ledger trigger is one whose id starts with "ledger:".`,
		`A gap trigger is one whose id starts with "gap:".`,
		"A task planned for a ledger trigger",
		"When a listed finding should not be corrected by a code change",
		"A release trigger is one",
		"A stopped release is the planner's to recover",
		"A verifying release is one",
		"A park may say that the Change's branch",
		"A failing task is never replaced",
		"A prompt fault is",
		"A failed task wakes you",
	} {
		if !strings.Contains(full, guidance) || strings.Contains(initial, guidance) {
			t.Errorf("want recovery instructions only in full role: %q", guidance)
		}
	}
	for _, guidance := range []string{
		"You are the planner for one Change.",
		"you write nothing",
		"Read the exact Requirement and its evidence with change_get",
		"Never call plan_decide as planner",
		"meaningfully changed or threatened",
		"Creating epics in parallel with interfaces and structures first",
		"retry_task", "rerun_review", "A wait holds the Change", "question_calls",
		"A task's gate is the name of a command gate", "writer_reason", "additional_evidence",
		"a task never skips its own evidence test", "Only the owner can drop scope",
	} {
		if !strings.Contains(initial, guidance) {
			t.Errorf("ordinary creation lost %q", guidance)
		}
	}
}

func TestOrdinaryRecoveryKeepsFullRole(t *testing.T) {
	t.Parallel()
	created := []store.EpicTrigger{{ID: "created"}}
	for _, tc := range []struct {
		name     string
		turn     int64
		triggers []store.EpicTrigger
		epic     store.ChangeRow
		waiting  bool
	}{
		{"correction", 2, []store.EpicTrigger{{ID: "answer:Q1"}}, store.ChangeRow{Phase: phaseCorrecting}, false},
		{"review ledger", 1, []store.EpicTrigger{{ID: "ledger:review"}}, store.ChangeRow{}, false},
		{"gap", 1, []store.EpicTrigger{{ID: "gap:review"}}, store.ChangeRow{}, false},
		{"mixed wake", 1, []store.EpicTrigger{{ID: "created"}, {ID: "park:1"}}, store.ChangeRow{}, false},
		{"retry of failed first turn", 2, created, store.ChangeRow{}, false},
		{"park after claim", 1, created, store.ChangeRow{Parked: "branch moved"}, false},
		{"open question", 1, created, store.ChangeRow{Questions: []store.EpicQuestion{{State: "open"}}}, false},
		{"existing work", 1, created, store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1}}}, false},
		{"standing wait", 1, created, store.ChangeRow{}, true},
	} {
		held := Held{ordinary: true, Waiting: tc.waiting}
		prompt, err := Prompt(tc.epic, tc.turn, tc.triggers, nil, nil, held, store.ParkHistory{})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(prompt, role) || !strings.HasSuffix(prompt, selectionSection(true, tc.epic)) {
			t.Errorf("%s: want full role and verification selection", tc.name)
		}
	}
}

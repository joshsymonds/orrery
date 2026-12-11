package build

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// requirePlannerPark fails unless the epic of f is parked as class with reason, with no open question and no tell, and
// a pending trigger whose cause is the whole reason wakes the planner, since the planner answers a planner park.
func requirePlannerPark(t *testing.T, f *passFixture, class store.ParkClass, reason string) {
	t.Helper()
	epic := f.epic()
	if epic.Parked != reason || epic.ParkClass != class {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, class, reason)
	}
	for _, question := range epic.Questions {
		if question.State == store.QuestionOpen {
			t.Errorf("question %d = %+v, want none open: the planner answers the park", question.Seq, question)
		}
	}
	entries, err := f.store.Attention(f.ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	idx := slices.IndexFunc(entries, func(entry store.EpicAttention) bool { return entry.Epic == passEpic })
	if idx >= 0 && len(entries[idx].Tells) != 0 {
		t.Errorf("tells = %+v, want none: a planner park tells no one", entries[idx].Tells)
	}
	triggers, err := f.store.TurnTriggers(f.ctx, passEpic, 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	var woken []string
	for _, trigger := range triggers {
		if trigger.State == "pending" && strings.HasPrefix(trigger.ID, "park:") && trigger.Cause == reason {
			woken = append(woken, trigger.ID)
		}
	}
	if len(woken) != 1 {
		t.Errorf("pending park triggers with the whole reason = %v, want one", woken)
	}
}

// TestCatastropheParkBuildWakesThePlannerForBranchAndRefMove checks that the build runner's branch park, an epic branch
// that already exists, and its ref_move park, a task whose implementer moved main onto its commit, drive their park
// through the pass and leave the planner the park: no question and no tell, and a pending trigger that wakes it with
// the whole reason.
func TestCatastropheParkBuildWakesThePlannerForBranchAndRefMove(t *testing.T) {
	t.Parallel()
	t.Run("epic branch exists", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		elsewhere := buildObject(t, f.repo, f.base)
		buildRun(t, f.repo, "update-ref", BranchRef(passEpic), elsewhere)
		f.pass()
		requirePlannerPark(t, f, store.ParkClassBranch, "epic/epic exists")
	})
	t.Run("implementer moved main", func(t *testing.T) {
		t.Parallel()
		f := newImplementerFixture(t)
		moved := buildObject(t, f.repo, f.base)
		detachStep(t, f, moved)
		f.setStep(passStep(StageImplement, 1, 0), "done", `{"summary":"done","commit":"`+moved+`"}`)
		buildRun(t, f.repo, "update-ref", "refs/heads/main", moved)
		f.pass()
		requirePlannerPark(t, f, store.ParkClassRefMove,
			fmt.Sprintf("T1 implementer moved refs/heads/main (%s to %s)", f.base, moved))
	})
}

package interpret

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// requirePlannerPark fails unless the test epic is parked as class with reason, with no open question and no tell, and
// a pending trigger whose cause is the whole reason wakes the planner, since the planner answers a planner park.
func requirePlannerPark(t *testing.T, s *store.Store, class store.ParkClass, reason string) {
	t.Helper()
	ctx := context.Background()
	epic := epicOf(t, s)
	if epic.Parked != reason || epic.ParkClass != class {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, class, reason)
	}
	for _, question := range epic.Questions {
		if question.State == store.QuestionOpen {
			t.Errorf("question %d = %+v, want none open: the planner answers the park", question.Seq, question)
		}
	}
	entries, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	idx := slices.IndexFunc(entries, func(entry store.EpicAttention) bool { return entry.Epic == runEpic })
	if idx >= 0 && len(entries[idx].Tells) != 0 {
		t.Errorf("tells = %+v, want none: a planner park tells no one", entries[idx].Tells)
	}
	triggers, err := s.TurnTriggers(ctx, runEpic, 0)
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

// requireQuestionPark fails unless the test epic is parked as class with reason, its open questions are the one park question
// with reason, its untold tells are the one tell with reason, which carries that question, and no pending trigger is a
// planner park trigger.
func requireQuestionPark(t *testing.T, s *store.Store, class store.ParkClass, reason string) {
	t.Helper()
	ctx := context.Background()
	epic := epicOf(t, s)
	if epic.Parked != reason || epic.ParkClass != class {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, class, reason)
	}
	entries, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	idx := slices.IndexFunc(entries, func(entry store.EpicAttention) bool { return entry.Epic == runEpic })
	if idx < 0 {
		t.Fatalf("Attention = %+v, want an entry for %s", entries, runEpic)
	}
	entry := entries[idx]
	if len(entry.Open) != 1 || entry.Open[0].Label != store.ParkLabel || entry.Open[0].Text != reason {
		t.Fatalf("open questions = %+v, want one park question with text %q", entry.Open, reason)
	}
	if len(entry.Tells) != 1 || entry.Tells[0].Text != reason || entry.Tells[0].Question == nil ||
		entry.Tells[0].Question.Seq != entry.Open[0].Seq {
		t.Errorf("tells = %+v, want one untold tell %q that carries the park question", entry.Tells, reason)
	}
	triggers, err := s.TurnTriggers(ctx, runEpic, 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	for _, trigger := range triggers {
		if strings.HasPrefix(trigger.ID, "park:") {
			t.Errorf("trigger %s = %+v, want no planner park trigger", trigger.ID, trigger)
		}
	}
}

// catastropheParkInterpretOpensParkQuestion checks the interpreter's catastrophe parks. An integrate batch whose epic
// branch moved or is checked out elsewhere parks as a branch park, which the planner answers: it opens no question and
// adds no tell, and wakes the planner with its whole reason. A pinned workflow that does not load opens its
// orchestrator park question and its tell, and adds no planner park trigger.
func catastropheParkInterpretOpensParkQuestion(images *worldImages) func(t *testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		t.Run("integrate branch moved", func(t *testing.T) {
			t.Parallel()
			w, _ := images.integrateWorld(t, atCaptured)
			moved := w.commit(w.base, "e.go", "moved\n")
			w.git("update-ref", integrateBranch, moved)
			w.pass()
			requirePlannerPark(t, w.s, store.ParkClassBranch,
				fmt.Sprintf("epic/epic-runner moved: at %s, not the stored base %s", moved, w.base))
		})
		t.Run("integrate branch checked out elsewhere", func(t *testing.T) {
			t.Parallel()
			w, _ := images.integrateWorld(t, atCaptured)
			worktree := filepath.Join(t.TempDir(), "epic")
			w.git("worktree", "add", "-q", worktree, nodeBranchName)
			w.pass()
			requirePlannerPark(t, w.s, store.ParkClassBranch,
				"epic/epic-runner is checked out in a worktree, so it was not moved")
		})
		t.Run("pinned workflow does not load", func(t *testing.T) {
			t.Parallel()
			original := builtinPin(t)
			tampered := strings.Replace(original.Text, "id: build", "id: bulid", 1)
			s := openRunStore(t)
			createRunEpic(t, s, pinnedText(original, tampered, original.SHA256))
			newRunner(s, &fakePlanner{known: []string{runEpic}}, &fakeBuilder{}).Pass(context.Background())
			requireQuestionPark(t, s, store.ParkClassOrchestrator,
				"workflow epic: text sha256 "+sha256Hex(tampered)+" does not match the pinned "+original.SHA256)
		})
	}
}

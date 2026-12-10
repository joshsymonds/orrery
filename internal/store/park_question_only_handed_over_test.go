package store

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// parkClassCase is one row of the park class table: the constant of class as park.go names it, or "" for the empty
// class, and the answers ParkClass gives for it. opensQuestion, held and holdsTask are what OpensQuestion,
// HeldFromPlanner and HoldsTask must return.
type parkClassCase struct {
	name          string
	class         ParkClass
	opensQuestion bool
	held          bool
	holdsTask     bool
}

// parkClassCases is the table of every park class and the empty class of a park stored before 00050_park_class.sql.
// Only handed_over and the empty class open a park question; release_owner_stop and orchestrator are held for the owner
// or the steerer with a tell and no question; the planner classes wake the planner; and a task park holds only its
// task.
func parkClassCases() []parkClassCase {
	return []parkClassCase{
		{"ParkClassReleaseOwnerStop", ParkClassReleaseOwnerStop, false, true, false},
		{"ParkClassOrchestrator", ParkClassOrchestrator, false, true, false},
		{"ParkClassHandedOver", ParkClassHandedOver, true, true, false},
		{"ParkClassNode", ParkClassNode, false, false, false},
		{"ParkClassTask", ParkClassTask, false, false, true},
		{"ParkClassLoop", ParkClassLoop, false, false, false},
		{"ParkClassNotBuilt", ParkClassNotBuilt, false, false, false},
		{"ParkClassStall", ParkClassStall, false, false, false},
		{"ParkClassReleaseStep", ParkClassReleaseStep, false, false, false},
		{"ParkClassBranch", ParkClassBranch, false, false, false},
		{"ParkClassRefMove", ParkClassRefMove, false, false, false},
		{"empty class", "", true, true, false},
	}
}

// declaredParkClassNames returns the names of the constants of type ParkClass that internal/store/park.go declares,
// read from the file with go/parser.
func declaredParkClassNames(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "park.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse park.go: %v", err)
	}
	var names []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if typ, ok := value.Type.(*ast.Ident); !ok || typ.Name != "ParkClass" {
				continue
			}
			for _, name := range value.Names {
				names = append(names, name.Name)
			}
		}
	}
	return names
}

// TestParkQuestionOnlyHandedOverClassAnswers checks the answers OpensQuestion, HeldFromPlanner and HoldsTask give for
// each park class, and fails when park.go declares a ParkClass constant that has no row of the table.
func TestParkQuestionOnlyHandedOverClassAnswers(t *testing.T) {
	t.Parallel()
	cases := parkClassCases()
	for _, name := range declaredParkClassNames(t) {
		if !slices.ContainsFunc(cases, func(c parkClassCase) bool { return c.name == name }) {
			t.Errorf("park.go declares %s, which has no row of the park class table", name)
		}
	}
	for _, c := range cases {
		if got := c.class.OpensQuestion(); got != c.opensQuestion {
			t.Errorf("ParkClass(%q).OpensQuestion() = %v, want %v", c.class, got, c.opensQuestion)
		}
		if got := c.class.HeldFromPlanner(); got != c.held {
			t.Errorf("ParkClass(%q).HeldFromPlanner() = %v, want %v", c.class, got, c.held)
		}
		if got := c.class.HoldsTask(); got != c.holdsTask {
			t.Errorf("ParkClass(%q).HoldsTask() = %v, want %v", c.class, got, c.holdsTask)
		}
	}
}

// TestParkQuestionOnlyHandedOverStoredThroughTheStore parks an epic with each class through the store and checks what
// the park stores: a park question opens only for handed_over and the empty class, and release_owner_stop keeps its one
// tell, for the owner, and opens no question.
func TestParkQuestionOnlyHandedOverStoredThroughTheStore(t *testing.T) {
	t.Parallel()
	for _, c := range parkClassCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			const reason = "the park's reason"
			if err := s.ParkEpic(ctx, claimEpic, c.class, reason, claimedAt()); err != nil {
				t.Fatalf("ParkEpic as %q: %v", c.class, err)
			}

			epic := closeRow(t, s, claimEpic)
			if epic.Parked != reason || epic.ParkClass != c.class {
				t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, c.class, reason)
			}
			open, err := s.OpenQuestions(ctx, claimEpic)
			if err != nil {
				t.Fatalf("OpenQuestions: %v", err)
			}
			var parks []EpicQuestion
			for _, question := range open {
				if question.Label == ParkLabel {
					parks = append(parks, question)
				}
			}
			if c.opensQuestion {
				if len(parks) != 1 || parks[0].Text != reason {
					t.Errorf("open park questions = %+v, want one with text %q", parks, reason)
				}
			} else if len(parks) != 0 {
				t.Errorf("open park questions = %+v, want none for class %q", parks, c.class)
			}

			if c.class != ParkClassReleaseOwnerStop {
				return
			}
			history, err := s.EpicHistory(ctx, claimEpic)
			if err != nil {
				t.Fatalf("EpicHistory: %v", err)
			}
			if len(history.Tells) != 1 || history.Tells[0].Audience != TellOwner ||
				history.Tells[0].Text != reason || history.Tells[0].Question != nil {
				t.Errorf("tells = %+v, want one tell for the owner that gives %q and carries no question",
					history.Tells, reason)
			}
		})
	}
}

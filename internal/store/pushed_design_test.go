package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDesignPushRowReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")

	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	reopen := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatalf("Close before reopen: %v", err)
		}
		reopened, openErr := Open(ctx, path, noSync())
		if openErr != nil {
			t.Fatalf("Open after close: %v", openErr)
		}
		s = reopened
	}
	wantRows := func(stage string, want []PushedRow) {
		t.Helper()
		got, err := s.Pushed(ctx)
		if err != nil {
			t.Fatalf("Pushed %s: %v", stage, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Pushed %s: got %+v, want %+v", stage, got, want)
		}
	}

	// Design rows differ in one design field each, so each is a row of its own: a design row keeps its design fields.
	epic := PushedRow{Epic: "epic-a", Time: 1_700_000_015}
	alert := PushedRow{Alert: "disk-full", Time: 1_700_000_040}
	designEpic := PushedRow{Design: "design-a", DesignEpic: "epic-a", Time: 1_700_000_100}
	designContract := PushedRow{Design: "design-a", DesignContract: "contract-a", Time: 1_700_000_110}
	designQuestion := PushedRow{Design: "design-a", DesignQuestion: "Q1", Time: 1_700_000_120}
	designStep := PushedRow{Design: "design-a", DesignStep: "step-a", Time: 1_700_000_130}
	otherDesignStep := PushedRow{Design: "design-b", DesignStep: "step-a", Time: 1_700_000_140}

	for _, row := range []PushedRow{designEpic, alert, designStep, epic, otherDesignStep, designQuestion, designContract} {
		if err := s.PutPushed(ctx, row); err != nil {
			t.Fatalf("PutPushed %+v: %v", row, err)
		}
	}
	// Epic and alert rows list first, as before; design rows follow the alert rows, ordered by their design fields.
	wantRows("after puts", []PushedRow{
		epic, alert, designStep, designQuestion, designContract, designEpic, otherDesignStep,
	})

	reopen()
	wantRows("after reopen", []PushedRow{
		epic, alert, designStep, designQuestion, designContract, designEpic, otherDesignStep,
	})

	// Putting a design row again replaces its time; it does not add a second row.
	designQuestion.Time = 1_700_000_500
	if err := s.PutPushed(ctx, designQuestion); err != nil {
		t.Fatalf("PutPushed %+v again: %v", designQuestion, err)
	}
	wantRows("after design row replaced", []PushedRow{
		epic, alert, designStep, designQuestion, designContract, designEpic, otherDesignStep,
	})

	reopen()
	wantRows("after design row replaced and reopen", []PushedRow{
		epic, alert, designStep, designQuestion, designContract, designEpic, otherDesignStep,
	})

	// Deleting one design row removes only that row; a design key that is not stored is not an error.
	if err := s.DeletePushedDesign(ctx, "design-a", "", "", "Q1", ""); err != nil {
		t.Fatalf("DeletePushedDesign question: %v", err)
	}
	if err := s.DeletePushedDesign(ctx, "design-a", "epic-missing", "", "", ""); err != nil {
		t.Fatalf("DeletePushedDesign of absent design key: got %v, want nil", err)
	}
	wantRows("after deleting design row", []PushedRow{
		epic, alert, designStep, designContract, designEpic, otherDesignStep,
	})

	reopen()
	wantRows("after deleting design row and reopen", []PushedRow{
		epic, alert, designStep, designContract, designEpic, otherDesignStep,
	})
}

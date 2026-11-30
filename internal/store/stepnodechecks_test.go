package store_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// stepCheck returns a check of the agent gate step with id step, asked for by its round 1, with no epic: the test run
// a gate started with no epic asks for.
func stepCheck(id, step string) store.NodeCheck {
	return store.NodeCheck{
		ID: id, Step: step, Path: "step " + step + " round 1", Revision: "rev-1",
		Argv: []string{"sh", "-c", "go test ./..."}, Limit: 60,
	}
}

// TestStepNodeChecksListTheChecksOfOneStep: a check that belongs to a step is stored with its step, read back with it,
// and listed by its step in add order, apart from the checks of other steps and of epics.
func TestStepNodeChecksListTheChecksOfOneStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openCheckStore(t)
	const step, other = "step-gate-1", "step-gate-2"
	for i, check := range []store.NodeCheck{
		stepCheck("id-step-b", step),
		stepCheck("id-step-other", other),
		runningCheck("id-epic-check"),
		stepCheck("id-step-a", step),
	} {
		if err := s.AddNodeCheck(ctx, check, checkTime(int64(i))); err != nil {
			t.Fatalf("AddNodeCheck %s: %v", check.ID, err)
		}
	}

	got, err := s.StepNodeChecks(ctx, step)
	if err != nil {
		t.Fatalf("StepNodeChecks: %v", err)
	}
	ids := make([]string, 0, len(got))
	for _, check := range got {
		ids = append(ids, check.ID)
	}
	if want := []string{"id-step-b", "id-step-a"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("StepNodeChecks(%s) = %v, want %v", step, ids, want)
	}
	want := stepCheck("id-step-b", step)
	want.State = store.NodeRunning
	want.Created = checkTime(0)
	requireNodeCheck(t, s, "id-step-b", want)

	if none, err := s.StepNodeChecks(ctx, ""); err != nil || len(none) != 0 {
		t.Errorf("StepNodeChecks of no step = %+v, %v, want none: an epic's checks belong to no step", none, err)
	}
}

package observe

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestMeasuredStagesKeepFailureAndTeardown(t *testing.T) {
	t.Parallel()
	rec := New()
	stopped := errors.New("stage failure")
	sc := Measure(journeys.Scenario{
		Setup:   func(context.Context, journeys.Recorder) error { return nil },
		Actor:   func(context.Context, journeys.Recorder) error { return stopped },
		Cleanup: func(context.Context) error { return nil },
	}, rec)
	if err := sc.Setup(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if err := sc.Actor(t.Context(), rec); !errors.Is(err, stopped) {
		t.Fatal("lost original failure")
	}
	if err := sc.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	events := rec.Snapshot()
	if len(events) != 6 {
		t.Fatal("missing raw events")
	}
	for i, name := range []string{"setup", "work", "teardown"} {
		start, end := events[2*i], events[2*i+1]
		if start.Name != name || end.Name != name || start.Phase != "start" || end.Phase != "end" ||
			end.Cause != start.ID ||
			end.Elapsed < start.Elapsed {
			t.Errorf("bad span %s", name)
		}
		if end.Outcome != []string{"ok", "failed", "ok"}[i] {
			t.Errorf("bad outcome %s", name)
		}
	}
}

func TestMeasurementCannotSupplyAMissingStage(t *testing.T) {
	t.Parallel()
	sc := Measure(journeys.Scenario{}, New())
	if sc.Setup != nil || sc.Actor != nil || sc.Cleanup != nil {
		t.Error("measurement masked a missing operation")
	}
}

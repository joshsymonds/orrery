package observe

import (
	"context"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Measure brackets the real stages, including a failed setup or cleanup.
// An interruption leaves the start unmatched. Never infer a finish time.
func Measure(s journeys.Scenario, rec journeys.Recorder) journeys.Scenario {
	setup, actor, cleanup := s.Setup, s.Actor, s.Cleanup
	if setup != nil {
		s.Setup = func(ctx context.Context, r journeys.Recorder) error {
			return measure(rec, "setup", func() error { return setup(ctx, r) })
		}
	}
	if actor != nil {
		s.Actor = func(ctx context.Context, r journeys.Recorder) error {
			return measure(rec, "work", func() error { return actor(ctx, r) })
		}
	}
	if cleanup != nil {
		s.Cleanup = func(ctx context.Context) error {
			return measure(rec, "teardown", func() error { return cleanup(ctx) })
		}
	}
	return s
}

func measure(rec journeys.Recorder, name string, run func() error) error {
	e := journeys.Event{Source: "runner", Kind: journeys.Process, Name: name, Phase: "start"}
	start := rec.Emit(e)
	err := run()
	e.Phase, e.Cause, e.Outcome = "end", start.ID, "ok"
	if err != nil {
		e.Outcome = "failed"
	}
	rec.Emit(e)
	return err
}

package suite

import (
	"context"
	"sync"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// R8 reports each fleet case's wait and recovery as the run's timing.stages, which the timeline totals from completed
// spans named for a delivery stage. withIntervals records those spans from events the case already records and its
// verdict already orders: a span starts beside the event that opens it and ends, its Cause naming the start, beside
// the first later event that closes it. A bound never recorded leaves the span unstarted or open, so the timeline
// reports that interval unavailable, never zero. The spans' own Source is matched by no verdict.
const (
	intervalSource = "interval"
	stageQueue     = "queue"
	stageRecovery  = "recovery"
)

// interval is one span a case reports: its timeline stage and the events that open and close it.
type interval struct {
	stage    string
	from, to func(journeys.Event) bool
}

// withIntervals has s's Setup and Actor record through one meter. A span may open in one and close in the other, since
// the peers and fixture that Setup starts keep its recorder for the whole run.
func withIntervals(s journeys.Scenario, spans ...interval) journeys.Scenario {
	m := &intervalMeter{spans: spans, starts: make([]string, len(spans)), ended: make([]bool, len(spans))}
	setup, actor := s.Setup, s.Actor
	if setup != nil {
		s.Setup = func(ctx context.Context, rec journeys.Recorder) error {
			return setup(ctx, intervalRecorder{Recorder: rec, meter: m})
		}
	}
	if actor != nil {
		s.Actor = func(ctx context.Context, rec journeys.Recorder) error {
			return actor(ctx, intervalRecorder{Recorder: rec, meter: m})
		}
	}
	return s
}

// intervalMeter holds each span's recorded start ID, once it has opened, and whether it has ended.
type intervalMeter struct {
	spans []interval

	mu     sync.Mutex
	starts []string
	ended  []bool
}

// intervalRecorder records through its Recorder and measures each recorded event against the meter's spans.
type intervalRecorder struct {
	journeys.Recorder
	meter *intervalMeter
}

// Emit records e, then each span start or end it bounds. The meter's lock covers all of them, so bounds emitted
// concurrently are measured in the order they were recorded and each span event follows its bound. A span's start
// names its bound as Cause; its end carries the closing bound's Outcome.
func (r intervalRecorder) Emit(e journeys.Event) journeys.Event {
	m := r.meter
	m.mu.Lock()
	defer m.mu.Unlock()
	got := r.Recorder.Emit(e)
	for i, s := range m.spans {
		span := journeys.Event{Source: intervalSource, Kind: journeys.Process, Name: s.stage}
		switch {
		case m.starts[i] == "" && s.from(got):
			span.Phase, span.Cause = "start", got.ID
			m.starts[i] = r.Recorder.Emit(span).ID
		case m.starts[i] != "" && !m.ended[i] && s.to(got):
			span.Phase, span.Cause, span.Outcome = "end", m.starts[i], got.Outcome
			r.Recorder.Emit(span)
			m.ended[i] = true
		}
	}
	return got
}

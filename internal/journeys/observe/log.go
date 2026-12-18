// Package observe records a journey's events in one process. It measures elapsed offsets on its own monotonic clock
// at the moment of each Emit and keeps per-source sequences; it never orders events from different processes by
// their clocks.
package observe

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Log is a concurrency-safe journeys.Recorder. Recorded events are owned by the log and never change after Emit, so
// readers may copy them outside the lock.
type Log struct {
	start time.Time

	mu      sync.Mutex
	events  []journeys.Event
	ids     map[string]bool
	seq     map[string]uint64
	next    uint64
	changed chan struct{} // closed and replaced by each Emit to wake every waiter
}

// New starts a log whose elapsed offsets count from now.
func New() *Log {
	return &Log{
		start:   time.Now(),
		ids:     make(map[string]bool),
		seq:     make(map[string]uint64),
		changed: make(chan struct{}),
	}
}

// Emit records e and returns the recorded copy. It assigns Seq within e.Source, Elapsed from the log's clock and a
// unique synthetic ID when e has none. Logical and every other given field are kept as given.
func (l *Log) Emit(e journeys.Event) journeys.Event {
	e = clone(e)
	l.mu.Lock()
	// Read under the lock so offsets never decrease in recording order.
	e.Elapsed = time.Since(l.start)
	if e.ID == "" {
		e.ID = l.syntheticID()
	}
	l.ids[e.ID] = true
	l.seq[e.Source]++
	e.Seq = l.seq[e.Source]
	l.events = append(l.events, e)
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
	return clone(e)
}

// Snapshot returns a copy of every recorded event in recording order.
func (l *Log) Snapshot() []journeys.Event {
	recorded, _ := l.since(0)
	out := make([]journeys.Event, len(recorded))
	for i, e := range recorded {
		out[i] = clone(e)
	}
	return out
}

// Await returns the first recorded event, past or future, for which match is true. It calls match outside the lock
// with a private copy, so match may emit to or read the log. If ctx ends first, its error wraps ctx.Err().
func (l *Log) Await(ctx context.Context, match func(journeys.Event) bool) (journeys.Event, error) {
	seen := 0
	for {
		pending, changed := l.since(seen)
		for _, e := range pending {
			if match(clone(e)) {
				return clone(e), nil
			}
		}
		seen += len(pending)
		// changed was taken with pending, so any event recorded after them has already closed it.
		select {
		case <-changed:
		case <-ctx.Done():
			return journeys.Event{}, fmt.Errorf("await event: %w", ctx.Err())
		}
	}
}

// syntheticID returns the next counter-based ID no recorded event uses. Callers hold l.mu.
func (l *Log) syntheticID() string {
	for {
		l.next++
		id := "event-" + strconv.FormatUint(l.next, 10)
		if !l.ids[id] {
			return id
		}
	}
}

// since returns the events recorded from index from onward and the channel the next Emit closes. The returned slice
// shares recorded events, which are immutable; its capacity is clipped so a caller cannot append into the log.
func (l *Log) since(from int) ([]journeys.Event, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.events)
	return l.events[from:n:n], l.changed
}

// clone deep-copies the mutable fields of e.
func clone(e journeys.Event) journeys.Event {
	e.Data = bytes.Clone(e.Data)
	if e.Logical != nil {
		logical := *e.Logical
		e.Logical = &logical
	}
	return e
}

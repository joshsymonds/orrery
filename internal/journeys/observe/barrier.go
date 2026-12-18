package observe

import (
	"context"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Barrier phases recorded on a log.
const (
	PhaseHold    = "hold"
	PhaseRelease = "release"
)

// barrierSource is the Source of every barrier event, so barrier holds and releases share one local sequence.
const barrierSource = "barrier"

// Barrier holds participants at a named point until a scenario releases it. Its state lives entirely in the log's
// events: Hold records an arrival before waiting, Held awaits an arrival and Release records the release, so a
// release before any arrival still lets later holds through.
type Barrier struct {
	log     *Log
	name    string
	release sync.Once
}

// NewBarrier returns a barrier recording its events on l under name.
func NewBarrier(l *Log, name string) *Barrier {
	return &Barrier{log: l, name: name}
}

// Hold records an arrival and waits until the barrier is released. An abandoned hold stays recorded without a
// release, and the error names the barrier and wraps ctx.Err().
func (b *Barrier) Hold(ctx context.Context) error {
	b.log.Emit(journeys.Event{Source: barrierSource, Kind: journeys.Barrier, Name: b.name, Phase: PhaseHold})
	if _, err := b.log.Await(ctx, b.phase(PhaseRelease)); err != nil {
		return fmt.Errorf("barrier %q not released: %w", b.name, err)
	}
	return nil
}

// Held returns the first recorded arrival at the barrier, waiting for one if none has happened. The error names the
// barrier and wraps ctx.Err().
func (b *Barrier) Held(ctx context.Context) (journeys.Event, error) {
	e, err := b.log.Await(ctx, b.phase(PhaseHold))
	if err != nil {
		return journeys.Event{}, fmt.Errorf("barrier %q never held: %w", b.name, err)
	}
	return e, nil
}

// Release lets every current and future hold through. Only the first call records an event.
func (b *Barrier) Release() {
	b.release.Do(func() {
		b.log.Emit(journeys.Event{Source: barrierSource, Kind: journeys.Barrier, Name: b.name, Phase: PhaseRelease})
	})
}

func (b *Barrier) phase(phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Kind == journeys.Barrier && e.Name == b.name && e.Phase == phase
	}
}

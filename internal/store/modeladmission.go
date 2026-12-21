package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"golang.org/x/sync/semaphore"
)

// ErrChangePaused means a model launch must be left for resume.
var ErrChangePaused = errors.New("change is paused")

// The controller shares one Store. Hold a reader from the last pause check
// through launch and registration. A pause takes all readers before opening
// its transaction, so it never owns a database writer while waiting on a
// launch that needs that writer. A queued pause blocks later launches.
type modelAdmissions struct {
	mu      sync.Mutex
	changes map[string]*modelGate
}

type modelGate struct {
	turn  *semaphore.Weighted
	users int
}

func (a *modelAdmissions) acquire(ctx context.Context, change string, weight int64) (func(), error) {
	a.mu.Lock()
	if a.changes == nil {
		a.changes = make(map[string]*modelGate)
	}
	g := a.changes[change]
	if g == nil {
		g = &modelGate{turn: semaphore.NewWeighted(math.MaxInt64)}
		a.changes[change] = g
	}
	g.users++
	a.mu.Unlock()

	drop := func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		g.users--
		if g.users == 0 {
			delete(a.changes, change)
		}
	}
	if err := g.turn.Acquire(ctx, weight); err != nil {
		drop()
		return nil, fmt.Errorf("wait for model admission of %s: %w", change, err)
	}
	return func() {
		g.turn.Release(weight)
		drop()
	}, nil
}

// ModelWork distinguishes a fresh launch from completion of an admitted step.
// A usage limit holds new units. Only an owner pause also stops existing work.
type ModelWork int

// NewModelWork waits through any pause. ExistingStep may finish during a usage limit.
const (
	NewModelWork ModelWork = iota
	ExistingStep
)

// AdmitModel checks the durable pause at launch, including after a restart.
// Release before waiting for a model result or stopping a step. Steps may
// carry an arbitrary label without a stored Change.
func (s *Store) AdmitModel(ctx context.Context, change string, work ModelWork) (func(), error) {
	if change == "" {
		return func() {}, nil
	}
	release, err := s.models.acquire(ctx, change, 1)
	if err != nil {
		return nil, err
	}
	var paused bool
	err = s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM epics WHERE id=$1 AND paused<>0
		AND (pause_source <> $2 OR NOT $3))`, change, pauseLimit, work == ExistingStep).Scan(&paused)
	if err != nil || paused {
		release()
		if err != nil {
			return nil, fmt.Errorf("read pause of %s: %w", change, err)
		}
		return nil, fmt.Errorf("%s: %w", change, ErrChangePaused)
	}
	return release, nil
}

// BeginPauseDrain holds off an owner resume until the pause has stopped
// its snapshot. Use a separate gate so loops can finish or see the pause
// while the controller waits for them. Due resets cannot clear owner pauses.
func (s *Store) BeginPauseDrain(ctx context.Context, change string) (func(), error) {
	return s.drains.acquire(ctx, change, math.MaxInt64)
}

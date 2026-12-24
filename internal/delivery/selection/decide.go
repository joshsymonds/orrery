package selection

import (
	"errors"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

var errUnimplemented = errors.New("selection: not implemented") //nolint:gochecknoglobals // stub for the failing run

// Targets lists the targets that the Designs name.
func Targets(_ []*v1.Design) []Target { return nil }

// Decide projects the queue and selects the next batch.
func Decide(_ Input) (Decision, State, error) { return Decision{}, State{}, errUnimplemented }

// Validate checks timing before an effect.
func Validate(_ Input, _ Effect) error { return nil }

// Finish ends the frozen batch.
func Finish(_ State, _ string, _ Outcome) (State, error) { return State{}, errUnimplemented }

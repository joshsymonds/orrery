package store

import (
	"context"
	"errors"
)

// errReplaceReleaseStepsNotImplemented is what ReplaceReleaseSteps returns until its write is built.
var errReplaceReleaseStepsNotImplemented = errors.New("store: replacing release steps is not implemented yet")

// ReplaceReleaseSteps replaces the epic's release steps and its release then in one write.
func (s *Store) ReplaceReleaseSteps(ctx context.Context, epic string, steps []EpicReleaseStep, then string) error {
	return errReplaceReleaseStepsNotImplemented
}

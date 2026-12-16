package main

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// origin reads the authorized origin from the generation current for this
// call. Configure hands this method to the work readers in place of the
// first generation's origin, which rejects once its policy has rotated.
func (s InstalledServices) origin(ctx context.Context, name string) (fleet.Authority, hostexec.Host, error) {
	return s.generation().Work.Origin(ctx, name)
}

// ceiling reads the transfer ceiling from the generation current for this
// call, like origin. The receiver is the copy Configure bound before it replaced
// Work.Ceiling, so the read never returns to this method. A generation without a
// ceiling fails closed on the protected read instead of granting nothing silently.
func (s InstalledServices) ceiling(ctx context.Context, commit string) ([]fi.TransferRule, error) {
	read := s.generation().Work.Ceiling
	if read == nil {
		return nil, errors.New("missing installed transfer ceiling")
	}
	return read(ctx, commit)
}

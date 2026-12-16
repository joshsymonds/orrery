package main

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// origin reads the authorized origin from the generation current for this
// call. Configure hands this method to the work readers in place of the
// first generation's origin, which rejects once its policy has rotated.
func (s InstalledServices) origin(ctx context.Context, name string) (fleet.Authority, hostexec.Host, error) {
	return s.generation().Work.Origin(ctx, name)
}

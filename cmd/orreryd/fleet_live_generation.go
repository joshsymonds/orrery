package main

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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

// publish publishes through the occurrence publisher of the generation current for this call, like origin. The receiver
// is the copy bound before Configure replaced Work.Publish, so the call never returns to this method. A generation
// without a publisher fails closed instead of dropping the publication silently.
func (s InstalledServices) publish(
	ctx context.Context,
	binding fleet.Binding,
	req *fv.FleetRequest,
	original []byte,
) error {
	write := s.generation().Work.Publish
	if write == nil {
		return errors.New("missing occurrence publisher")
	}
	return write(ctx, binding, req, original)
}

// bindPublish late-binds the configured publisher to publish, as Configure binds origin and ceiling. An unconfigured
// service keeps its nil publisher, so no late binding is installed for it.
func (s InstalledServices) bindPublish() InstalledServices {
	if s.Work.Publish != nil {
		s.Work.Publish = s.publish
	}
	return s
}

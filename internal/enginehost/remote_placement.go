package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

type placementReader interface {
	Epic(context.Context, string) (store.ChangeRow, error)
}

// Placement is opt-in, never inferred from examples or prose. A recorded
// decision can tighten an existing Change without editing its signed-off text.
func remoteOnly(row store.ChangeRow) bool {
	for line := range strings.Lines(row.Checks) {
		if strings.TrimSpace(line) == "placement: remote-only" {
			return true
		}
	}
	return slices.ContainsFunc(row.Decisions, func(d store.EpicDecision) bool {
		return d.Question == 0 && d.ID == "placement-remote-only"
	})
}

// Resolve at dispatch, including on restart. Deployment commands retain their
// configured targets. Verification commands from the release step use the
// same placement as task gates, captures and reproductions.
func (run gateRun) restrictPlacement(ctx context.Context, pools PoolCommands, req *grants.Request) error {
	if run.placement == nil || req.Epic == "" || releaseStepArgv(req.Command) {
		return nil
	}
	row, err := run.placement.Epic(ctx, req.Epic)
	if errors.Is(err, store.ErrNoEpic) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read placement for %s: %w", req.Epic, err)
	}
	if !remoteOnly(row) {
		return nil
	}
	req.RemoteOnly = true
	if len(req.Routes) > 0 || FleetRuled(pools) {
		return nil
	}
	// A reproduction and an implicit local capture normally have no routes.
	req.Routes, err = baseRoutes(ctx, run.Host, row, req.Command)
	if err != nil {
		return err
	}
	if len(req.Routes) == 0 {
		return fmt.Errorf("remote-only Change %s has no machine runner", req.Epic)
	}
	return nil
}

// Check again before launch, even on a restored grant or an admission override. A managed grant (with a reservation)
// is judged by its authenticated destination, which has no public address, and never by a fabricated one. A legacy
// runner placement needs the candidate's address and a matching executable route.
func (c *gateCourse) checkDestination(place grants.Candidate) error {
	if !c.req.RemoteOnly {
		return nil
	}
	if place.Machine == "" || place.Machine == c.req.Host || place.Runner == "" {
		return fmt.Errorf("remote-only Change %s requires a remote destination and runner", c.req.Epic)
	}
	if c.reservation != nil {
		return c.checkManagedDestination()
	}
	if place.Address == "" {
		return fmt.Errorf("remote-only Change %s requires a remote destination and runner", c.req.Epic)
	}
	if !slices.ContainsFunc(c.req.Routes, func(route grants.Route) bool {
		return route.Runner == place.Runner && route.MachineEnv != "" && supportsPlacement(route, place)
	}) {
		return fmt.Errorf("remote-only Change %s lacks a matching machine route", c.req.Epic)
	}
	return nil
}

// checkManagedDestination refuses a reserved destination that is the origin itself. The reservation's exact machine,
// route, adapter and class are checked where the grant is placed (see gateCourse.place).
func (c *gateCourse) checkManagedDestination() error {
	dest := c.reservation.Use.Placement.Destination
	if dest.GetMachineId() == "" || proto.Equal(dest, c.req.Fleet.Binding.Origin) {
		return fmt.Errorf("remote-only Change %s cannot run on its origin", c.req.Epic)
	}
	return nil
}

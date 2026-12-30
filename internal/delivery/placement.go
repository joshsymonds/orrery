package delivery

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/hostrelay"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

const placementSelected = "selected"

func (c *Controller) initialPlacement() *v1.DesignPlacement {
	if name := c.steps.DeliveryDefault(); name != "" {
		return &v1.DesignPlacement{Host: name, Reason: "hosts.toml default", Status: placementSelected}
	}
	return &v1.DesignPlacement{Host: c.host, Reason: "Controller (no default configured)", Status: placementSelected}
}

func (c *Controller) placementHost(s *state) string {
	if host := s.Placement.GetHost(); host != "" {
		return host
	}
	return c.host
}

func (c *Controller) placementFiles(name string) (hostexec.Host, error) {
	if name == c.host {
		return hostexec.NewLocal(), nil
	}
	h, err := c.steps.DeliveryHost(name)
	if err != nil {
		return nil, fmt.Errorf("resolve delivery host %q: %w", name, err)
	}
	return h, nil
}

func (c *Controller) move(ctx context.Context, s *state, name string, out *v1.ControlResponse) error {
	if name == "" {
		return invalid("name a configured host")
	}
	if _, err := c.placementFiles(name); err != nil {
		return invalid(err.Error())
	}
	if name != c.placementHost(s) {
		if err := c.canMove(ctx, s); err != nil {
			return err
		}
	}
	if s.Placement.GetHost() != name {
		s.Placement = &v1.DesignPlacement{
			Host:         name,
			Reason:       "Owner move",
			Status:       placementSelected,
			ObservedHost: s.Placement.GetObservedHost(),
		}
	}
	out.Placement = s.Placement
	return nil
}

// Verify the conversation or commissioned step on its current host.
// Owner controls continue to require a local peer.
func (c *Controller) authorizeRole(ctx context.Context, h http.Header, actor string) error {
	host := hostrelay.VerifiedSessionHost(ctx, h, actor)
	if host == "" {
		return c.authorize(ctx, actor)
	}
	if !protocol.DeliverySession(actor) {
		_, err := c.conversation(ctx, h)
		return err
	}
	row, err := c.db.Step(ctx, actor)
	if err != nil || row.Host != host || row.End != "" {
		return denied("use the assigned execution on its host")
	}
	return nil
}

func (c *Controller) placementFailure(ctx context.Context, s *state, err error) error {
	if errors.Is(err, errTransferSuperseded) {
		return err
	}
	reason := "waiting for workspace transfer. Restore host access or checkout. " + capture.Summary(err.Error())
	switch {
	case errors.Is(err, enginehost.ErrHostUnreachable), errors.Is(err, context.Canceled):
		reason = "waiting for host contact. Reconnect the node or move the idle Design"
	case errors.Is(err, enginehost.ErrBadDir):
		reason = "waiting for workspace. Restore the checkout or move the idle Design. " + capture.Summary(err.Error())
	case errors.Is(err, errImport):
		reason = "waiting to retain committed work. Restore the original host and checkout. " + capture.Summary(
			err.Error(),
		)
	case errors.Is(err, enginehost.ErrUnknownHost), errors.Is(err, hostexec.ErrUnknownHost):
		reason = "host no longer configured. Restore the host or move the idle Design"
	}
	if p := s.Placement; p != nil && p.Status != reason {
		p.Status = reason
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	}
	return err
}

func (c *Controller) canMove(ctx context.Context, s *state) error {
	for _, i := range s.Invocations {
		if i.State == running {
			return stale("stop or finish execution " + i.Id + " before moving")
		}
		if i.State == queued {
			if _, err := c.db.Step(ctx, i.Id); !errors.Is(err, store.ErrNoStep) {
				return stale("wait for step recovery before moving " + i.Id)
			}
		}
	}
	for _, a := range s.Attempts {
		if a.Origin == prepareRole && a.Ended == 0 {
			return stale("wait for role preparation " + a.Id + " before moving")
		}
	}
	return nil
}

package fleetagent

import (
	"context"
	"errors"
	"net"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// errNoLinks is the error a host with no HostWork, or no LinkDial, answers a link Work with.
var errNoLinks = connect.NewError(connect.CodeUnimplemented, errors.New("this host runs no holder links"))

// isLink reports whether work is one of the kinds that run over a holder link: attach, gate_attach or gone.
func isLink(work *fleetv1.Work) bool {
	switch work.GetKind().(type) {
	case *fleetv1.Work_Attach, *fleetv1.Work_GateAttach, *fleetv1.Work_Gone:
		return true
	default:
		return false
	}
}

// startLink records work, a link Work, as started, and carries it out on a goroutine of its own, so that the Take stream goes
// on past it. The Result that the link answers with names this host's build, and is stored and reported as settle does. Its
// dial is cfg.LinkDial for the Work's id. A host with no HostWork or no LinkDial answers the Work with a failed Result, as
// errNoLinks describes. runs keeps the settled marks of the follows, as settle needs.
func startLink(ctx context.Context, cfg Config, runs *hostRuns, work *fleetv1.Work) error {
	id := work.GetId()
	if err := writeStarted(cfg.StateDir, work); err != nil {
		return err
	}
	go func() {
		if _, err := settle(ctx, cfg, runs, id, runLink(ctx, cfg, work)); err != nil {
			cfg.Logger.WarnContext(ctx, "fleetagent: link result not sent", "id", id, "error", err)
		}
	}()
	return nil
}

// runLink runs work over the holder link that cfg.LinkDial dials for it, through cfg.HostWork, and returns the Result
// that answers the Work, with the host's build set.
func runLink(ctx context.Context, cfg Config, work *fleetv1.Work) *fleetv1.Result {
	id := work.GetId()
	if cfg.HostWork == nil || cfg.LinkDial == nil {
		return failedResult(id, cfg.Build, errNoLinks)
	}
	dial := func(ctx context.Context) (net.Conn, error) { return cfg.LinkDial(ctx, id) }
	result := cfg.HostWork.Link(ctx, work, dial)
	result.Build = cfg.Build
	return result
}

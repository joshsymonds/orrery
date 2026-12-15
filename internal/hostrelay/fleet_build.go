package hostrelay

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// BuildClient shares the recovered worker session. Each operation has an
// independent stream and must finish on the same authenticated connection.
func (r *Relay) BuildClient(pin FixedPeer, release fleetinstall.RuntimeReader) fleetinstall.BuildClient {
	client := r.Worker(pin)
	return fleetinstall.BuildClient{
		Builder: client.peer.Binding,
		Runtime: release,
		Exchange: func(ctx context.Context, call fleetinstall.BuildCall) (fleetinstall.BuildReply, error) {
			var reply fleetinstall.BuildReply
			req := call.Request
			wire := workerRequest{
				Tools:         call.Operation,
				Request:       req.Scope.Request,
				Fence:         req.Fence,
				Commit:        req.Scope.Commit,
				BindingSHA256: req.Scope.BindingSHA256,
				Class:         req.Route.Class,
				Route:         req.Route.Name,
			}
			if err := client.call(ctx, "/tools", wire, &reply, nil); err != nil {
				return fleetinstall.BuildReply{}, err
			}
			return reply, nil
		},
	}
}

func (s WorkerService) buildOperation(
	ctx context.Context,
	path string,
	call workerRequest,
	pins fleet.ExecutionPins,
) (any, error) {
	if call.Request == nil {
		return nil, errFixed
	}
	request := fleetinstall.BuildRequest{
		Scope: fleetinstall.BuildScope{
			Builder:       s.binding,
			Request:       call.Request,
			Commit:        call.Commit,
			BindingSHA256: call.BindingSHA256,
			Pins:          pins,
		},
		Fence: call.Fence,
		Route: fleet.Route{Class: call.Class, Name: call.Route},
	}
	if path == "/tools" && s.Tools != nil {
		return s.Tools(ctx, fleetinstall.BuildCall{Operation: call.Tools, Request: request})
	}
	if path == "/build" && s.Build != nil && call.Fence != nil {
		return s.Build(ctx, request)
	}
	return nil, errFixed
}

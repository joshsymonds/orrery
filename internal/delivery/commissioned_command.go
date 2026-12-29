package delivery

import (
	"context"
	"maps"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Always read through Inspect. A replayed Act receipt identifies the original
// attempt but does not establish the caller's current access to its evidence.
func (c *Controller) commissionedCommand(
	ctx context.Context,
	r *connect.Request[v1.RunCommandRequest],
) (*connect.Response[v1.RunCommandResponse], error) {
	q := r.Msg
	actor := r.Header().Get(protocol.HeaderSession)
	if q.DesignId == "" && q.Generation == 0 && protocol.DeliverySession(actor) {
		if err := c.authorizeRole(ctx, r.Header(), actor); err != nil {
			return nil, err
		}
		id, gen, err := c.commandCommission(ctx, actor)
		if err != nil {
			return nil, err
		}
		q = proto.CloneOf(q)
		q.DesignId, q.Generation = id, gen
	}
	if !validID(q.DesignId) || !validID(q.OperationId) {
		return nil, invalid("supply stable Design and operation identifiers")
	}
	if q.OwnerInstruction != "" {
		return nil, invalid("project setup is only for ordinary conversations")
	}
	if q.Directory != "" {
		return nil, invalid("omit directory; the commission selects the working directory")
	}
	if q.Cancel || len(q.Argv) != 0 {
		act := connect.NewRequest(commissionedAction(q, actor))
		maps.Copy(act.Header(), r.Header())
		if _, err := c.Act(ctx, act); err != nil {
			return nil, err
		}
	}

	read := connect.NewRequest(&v1.InspectRequest{
		DesignId: q.DesignId, Part: attemptPart, Id: q.OperationId, Await: q.Await,
	})
	maps.Copy(read.Header(), r.Header())
	view, err := c.Inspect(ctx, read)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(commissionedResult(q.OperationId, view.Msg)), nil
}

func commissionedResult(operation string, view *v1.InspectResponse) *v1.RunCommandResponse {
	a, o := view.Attempt, view.Observation
	out := &v1.RunCommandResponse{
		OperationId: operation, Attempt: a, Observation: o,
		Host: a.Host, Execution: a.Execution, Placement: a.Placement, Phase: a.Status.GetPhase(),
	}
	if a.Cancel != "" && a.Ended == 0 {
		out.Phase = "canceling"
	}
	if o != nil {
		out.Output, out.Limitation = o.Evidence.GetText(), o.Evidence.GetLimitations()
		out.ExitCode, out.Redacted, out.Truncated = o.ExitCode, o.Redacted, o.Truncated
	} else if !inProgress(a.Status) {
		out.Limitation = a.Status.GetCondition().GetReason()
	}
	return out
}

func commissionedAction(q *v1.RunCommandRequest, actor string) *v1.ActRequest {
	m := &v1.ActRequest{DesignId: q.DesignId, Generation: q.Generation, OperationId: q.OperationId}
	if q.Cancel {
		// Stop is a separate, replayable decision even at the operation ID length limit.
		m.OperationId = "cancel-" + digestOf([]any{actor, q.Generation, q.OperationId})
		m.Action = &v1.ActRequest_StopAttempt{StopAttempt: q.OperationId}
		return m
	}
	// Waiting is a read option, independent of submission identity. The experimental
	// Reviewer alone must run synchronously under its existing commission.
	m.Action = &v1.ActRequest_Capture{Capture: &v1.Capture{
		Argv:        q.Argv,
		Host:        q.Host,
		Schedule:    q.Schedule,
		Async:       !q.Await || protocol.DeliveryRoleHint(actor) != experiment,
		Revision:    q.Revision,
		Blueprints:  q.Blueprints,
		Readback:    q.Readback,
		Release:     q.Release,
		Destination: q.Destination,
	}}
	return m
}

// Resolve the session even during recovery, before the invocation index is warm.
// Act and Inspect still check the current assignment on each request.
func (c *Controller) commandCommission(ctx context.Context, actor string) (string, int64, error) {
	if _, indexed := c.executions.Load(actor); !indexed && !c.Allowed(ctx, actor) {
		return "", 0, denied("use the active commission")
	}
	value, _ := c.executions.Load(actor)
	id, ok := value.(string)
	if !ok {
		return "", 0, denied("use the active commission")
	}
	s, err := c.snapshot(ctx, id)
	if err != nil {
		return "", 0, err
	}
	return id, s.invocation(actor).GetGeneration(), nil
}

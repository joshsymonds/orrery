package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// WakeCommandScope reports whether a registered operation depends on Director
// authority. The link survives pause and restart. It grants no access to a
// result, even one already cached by an aggregate wait.
func (c *Controller) WakeCommandScope(ctx context.Context, actor, operation string) (bool, error) {
	j, _, err := c.wakeCommand(ctx, actor, operation)
	return j != nil && j.directorLink(actor, operation), err
}

// WakeCommandResult reads phase and finish time from the same committed
// consumer. A reused result counts when this caller received it. An absent
// or unverifiable end time stays unknown across retries. FailedPrecondition
// holds a registered wait until the Design changes. PermissionDenied retires it.
func (c *Controller) WakeCommandResult(ctx context.Context, actor, operation string) (string, time.Time, error) {
	j, plan, err := c.wakeCommand(ctx, actor, operation)
	if err != nil {
		return "", time.Time{}, err
	}
	if plan != nil {
		return plan.wakePhase(), commandEnded(plan.Attempt.Ended), nil
	}
	if j.directorLink(actor, operation) {
		return c.directorCommandResult(ctx, j, actor, operation)
	}
	id := j.Attempt.Execution
	out, ended, err := commandViewResult(c.planDir(id), id, operation, j.Attempt.Host)
	if err != nil {
		return "", time.Time{}, err
	}
	if out.Phase == canceling {
		return running, time.Time{}, nil
	}
	return out.Phase, ended, nil
}

// Resolve exactly one session-owned request or scheduled plan.
func (c *Controller) wakeCommand(ctx context.Context, actor, operation string) (*job, *sessionPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("lookup session command: %w", err)
	}
	if actor == "" || operation == "" || protocol.DeliverySession(actor) {
		return nil, nil, invalid("supply a session command")
	}
	id := sessionCommandID(actor, operation)
	dir := c.planDir(id)
	if exists(dir, planFile) {
		p, err := readRecord[sessionPlan](dir, planFile)
		if err != nil {
			return nil, nil, err
		}
		if p.Attempt.GetActor() != actor || p.Request.GetOperationId() != operation {
			return nil, nil, denied("use the submitting session")
		}
		return nil, p, nil
	}
	j, err := readRecord[job](dir, "request")
	if err != nil {
		return nil, nil, err
	}
	if !j.sessionCommand(actor, operation, id) && !j.directorLink(actor, operation) {
		return nil, nil, denied("use the submitting session")
	}
	return j, nil, nil
}

func commandEnded(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis)
}

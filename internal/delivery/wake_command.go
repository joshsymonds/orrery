package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// WakeCommandResult reads phase and finish time from the same committed
// consumer. A reused result counts when this caller received it. An absent
// or unverifiable end time stays unknown across retries.
func (c *Controller) WakeCommandResult(ctx context.Context, actor, operation string) (string, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return "", time.Time{}, fmt.Errorf("lookup session command: %w", err)
	}
	if actor == "" || operation == "" || protocol.DeliverySession(actor) {
		return "", time.Time{}, invalid("supply a session command")
	}
	id := sessionCommandID(actor, operation)
	dir := c.planDir(id)
	if exists(dir, planFile) {
		return scheduledCommandResult(dir, actor, operation)
	}
	j, err := readRecord[job](dir, "request")
	if err != nil {
		return "", time.Time{}, err
	}
	if j.Attempt.GetOrigin() == directorCommand {
		return c.directorCommandResult(ctx, j, actor, operation)
	}
	if !j.sessionCommand(actor, operation, id) {
		return "", time.Time{}, denied("use the submitting session")
	}
	out, ended, err := commandViewResult(dir, id, operation, j.Attempt.Host)
	if err != nil {
		return "", time.Time{}, err
	}
	if out.Phase == canceling {
		return running, time.Time{}, nil
	}
	return out.Phase, ended, nil
}

func scheduledCommandResult(dir, actor, operation string) (string, time.Time, error) {
	p, err := readRecord[sessionPlan](dir, planFile)
	if err != nil {
		return "", time.Time{}, err
	}
	if p.Attempt.GetActor() != actor || p.Request.GetOperationId() != operation {
		return "", time.Time{}, denied("use the submitting session")
	}
	return p.wakePhase(), commandEnded(p.Attempt.Ended), nil
}

func commandEnded(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis)
}

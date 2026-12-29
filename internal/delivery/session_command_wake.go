package delivery

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/joshsymonds/orrery/internal/protocol"
)

func sessionCommandID(actor, operation string) string {
	return fmt.Sprintf("run-%x", sha256.Sum256([]byte(actor+"\x00"+operation)))
}

// WakeCommand reads the caller's committed consumer, never the physical run
// (which can be shared). It does not place, await, or acknowledge anything.
func (c *Controller) WakeCommand(ctx context.Context, actor, operation string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if actor == "" || operation == "" || protocol.DeliverySession(actor) {
		return "", invalid("supply a session command")
	}
	id := sessionCommandID(actor, operation)
	dir := c.planDir(id)
	if exists(dir, planFile) {
		p, err := readRecord[sessionPlan](dir, planFile)
		if err != nil {
			return "", err
		}
		a := p.Attempt
		if a.GetActor() != actor || p.Request.GetOperationId() != operation {
			return "", denied("use the submitting session")
		}
		phase := a.Status.GetPhase()
		if a.Ended == 0 {
			if phase == running {
				return running, nil
			}
			// A placement waiting for a grant is still outstanding.
			return pending, nil
		}
		switch phase {
		case passed, failed, stopped, uncertain:
			return phase, nil
		default:
			return uncertain, nil
		}
	}
	j, err := readRecord[job](dir, "request")
	if err != nil {
		return "", err
	}
	a := j.Attempt
	if a.GetOrigin() != ordinary || a.Actor != actor || a.Id != operation || a.Execution != id {
		return "", denied("use the submitting session")
	}
	out, err := commandView(dir, id, operation, a.Host)
	if err != nil {
		return "", err
	}
	if out.Phase == "canceling" {
		return running, nil
	}
	return out.Phase, nil
}

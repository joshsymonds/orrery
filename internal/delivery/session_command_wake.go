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
		return "", fmt.Errorf("lookup session command: %w", err)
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
		return p.wakePhase(), nil
	}
	j, err := readRecord[job](dir, "request")
	if err != nil {
		return "", err
	}
	if !j.sessionCommand(actor, operation, id) {
		return "", denied("use the submitting session")
	}
	out, err := commandView(dir, id, operation, j.Attempt.Host)
	if err != nil {
		return "", err
	}
	if out.Phase == canceling {
		return running, nil
	}
	return out.Phase, nil
}

func (p *sessionPlan) wakePhase() string {
	a := p.Attempt
	phase := a.Status.GetPhase()
	if a.Ended == 0 {
		if phase == running {
			return running
		}
		// A placement waiting for a grant is still outstanding.
		return pending
	}
	switch phase {
	case passed, failed, stopped, uncertain:
		return phase
	default:
		return uncertain
	}
}

const registeredFile = "wake-registered"

// The request and Notify commit together. Under the command gate, register
// before dispatch (including immediate reuse) and acknowledge only success.
// A crash between those writes retries the same session and operation.
func (c *Controller) trackCommand(ctx context.Context, id, actor, operation string, notify, scheduled bool) error {
	dir := c.planDir(id)
	if exists(dir, "settled") {
		return nil
	}
	c.liveCommands.Store(id, scheduled)
	if !notify || c.CommandPending == nil || exists(dir, registeredFile) {
		return nil
	}
	if actor == "" || operation == "" || sessionCommandID(actor, operation) != id || protocol.DeliverySession(actor) {
		return denied("use the submitting session")
	}
	err := c.CommandPending(ctx, actor, operation)
	if err == nil {
		err = markOnce(dir, registeredFile)
	}
	if err != nil {
		// Use the controller's existing recovery backoff even if the
		// submitting RPC has gone away before dispatch.
		select {
		case c.retryScan <- struct{}{}:
		default:
		}
	}
	return err
}

// The kick is a hint to recheck durable registrations, never a second event.
// Leave recovery armed until the terminal state is visible and the kick sent.
func (c *Controller) settleCommand(id, actor string) error {
	dir := c.planDir(id)
	if !exists(dir, "settled") {
		if actor != "" && c.CommandChanged != nil {
			c.CommandChanged()
		}
		if err := markOnce(dir, "settled"); err != nil {
			return err
		}
	}
	c.liveCommands.Delete(id)
	return nil
}

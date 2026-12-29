package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/protocol"
)

func sessionCommandID(actor, operation string) string {
	return fmt.Sprintf("run-%x", sha256.Sum256([]byte(actor+"\x00"+operation)))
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

// A failed marker read proves neither presence nor absence. Keep the
// command recoverable even at startup or before its first registration.
func (c *Controller) commandMarker(id, name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(c.planDir(id), name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		c.liveCommands.LoadOrStore(id, true)
		c.retryCommandScan()
		return false, fmt.Errorf("read command marker: %w", err)
	}
	return true, nil
}

func (c *Controller) retryCommandScan() {
	select {
	case c.retryScan <- struct{}{}:
	default:
	}
}

// The request and Notify commit together. Under the command gate, register
// before dispatch (including immediate reuse) and acknowledge only success.
// A crash between those writes retries the same session and operation.
func (c *Controller) trackCommand(ctx context.Context, id, actor, operation string, notify, scheduled bool) error {
	settled, err := c.commandMarker(id, "settled")
	if err != nil || settled {
		return err
	}
	c.liveCommands.Store(id, scheduled)
	if !notify || c.CommandPending == nil {
		return nil
	}
	if registered, readErr := c.commandMarker(id, registeredFile); readErr != nil || registered {
		return readErr
	}
	if actor == "" || operation == "" || sessionCommandID(actor, operation) != id || protocol.DeliverySession(actor) {
		return denied("use the submitting session")
	}
	err = c.CommandPending(ctx, actor, operation)
	if err == nil {
		err = markOnce(c.planDir(id), registeredFile)
	}
	if err != nil {
		c.retryCommandScan()
	}
	return err
}

// The kick is a hint to recheck durable registrations, never a second event.
// Leave recovery armed until the terminal state is visible and the kick sent.
func (c *Controller) settleCommand(id, actor string) error {
	settled, err := c.commandMarker(id, "settled")
	if err != nil {
		return err
	}
	if !settled {
		if actor != "" && c.CommandChanged != nil {
			c.CommandChanged()
		}
		if markErr := markOnce(c.planDir(id), "settled"); markErr != nil {
			return markErr
		}
	}
	c.liveCommands.Delete(id)
	return nil
}

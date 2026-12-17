package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandLostAtRestart is the reason a launched run ends with when its holder cannot be re-adopted at a restart.
const commandLostAtRestart = "lost at restart"

// Resume takes up the command runs the store holds open, after a restart. A run that never launched is started, as Start
// starts one. A launched run with a grant and a holder is re-adopted from them (see reattach), and one with neither ends
// lost at restart. Each run is taken up on its own goroutine, so a restart waits on neither the runs' gates nor their hosts,
// and a run that cannot be taken up is logged. Resume returns an error only when the open runs cannot be read.
func (c *CommandRuns) Resume(ctx context.Context) error {
	open, err := c.cfg.Store.OpenCommandRuns(ctx)
	if err != nil {
		return fmt.Errorf("resume command runs: %w", err)
	}
	// The runs wait for their hosts as work outside the start does (see startctx.Leave), and outlive ctx as a started run does.
	resumeCtx := context.WithoutCancel(startctx.Leave(ctx))
	for _, run := range open {
		go func() {
			if resumeErr := c.resumeRun(resumeCtx, run); resumeErr != nil {
				c.cfg.Logger.ErrorContext(resumeCtx, "resume command run", "id", run.ID, "err", resumeErr)
			}
		}()
	}
	return nil
}

// resumeRun takes up one open run: a run that never launched is started, a launched run with a grant and a holder is
// re-adopted, and a launched run with neither ends lost at restart.
func (c *CommandRuns) resumeRun(ctx context.Context, run store.CommandRun) error {
	switch {
	case reviewedRow(run):
		// Proof recovery owns the actual attempt. Never replay a subscription as a command.
		return c.settle(ctx, run, func(context.Context) (store.CommandEnd, bool) {
			return store.CommandEnd{
				State:  commandNotRun,
				Exit:   -1,
				Reason: "check observation interrupted by restart; request current status again",
			}, false
		})
	case run.Fenced && run.State != store.CommandRunning:
		return c.Stop(ctx, commandRunID(run.ID), "withdrawn before restart")
	case run.State != store.CommandRunning:
		return c.launchRun(ctx, run)
	case run.Grant == "" || run.Holder == "":
		return c.settle(ctx, run, func(context.Context) (store.CommandEnd, bool) {
			return commandLostAtRestartEnd(), false
		})
	default:
		return c.settle(ctx, run, func(runCtx context.Context) (store.CommandEnd, bool) {
			return c.reattach(runCtx, run)
		})
	}
}

// reattach re-adopts the launched run from the grant it holds, as a capture a restart left running is re-adopted: its gate is
// built as launch builds one, and readoptGrantedGate waits for the gate to end. A holder that is gone, which readoptGrantedGate
// reports as errGateLost, ends the run lost at restart. It returns the run's end, and true when the gate detached again.
func (c *CommandRuns) reattach(ctx context.Context, run store.CommandRun) (store.CommandEnd, bool) {
	host, err := c.cfg.Hosts.Host(run.Host)
	if err != nil {
		return commandEndOf(gateResult{}, err, true, commandStopOf(ctx)), false
	}
	req, err := c.request(ctx, run, host)
	if err != nil {
		return commandEndOf(gateResult{}, err, true, commandStopOf(ctx)), false
	}
	queue := c.queueOf(run.ID, req)
	gate := c.gateOf(run, host, c.startOf(run, queue))
	result, err := readoptGrantedGate(ctx, queue, req, gate, run.Grant)
	switch {
	case errors.Is(err, errGateDetach):
		return store.CommandEnd{}, true
	case errors.Is(err, errGateLost) && commandStopOf(ctx) == nil:
		return commandLostAtRestartEnd(), false
	}
	return commandEndOf(result, err, true, commandStopOf(ctx)), false
}

// commandLostAtRestartEnd is how a launched run ends when no holder of it can be re-adopted at a restart.
func commandLostAtRestartEnd() store.CommandEnd {
	return store.CommandEnd{State: commandLost, Exit: -1, Reason: commandLostAtRestart}
}

package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// Resume takes up every running check the store holds, as a restarted orreryd does. A check with a stored grant
// readopts its gate under that grant, and one with no grant runs from the start. Each check is driven in the background
// under a context that Close cancels and waits for, as Run's drives are, and a check this NodeChecks already drives is
// left alone. It returns the errors of the checks it could not take up, joined.
func (n *NodeChecks) Resume(ctx context.Context) error {
	defer n.calls.enter()()
	open, err := n.store.OpenNodeChecks(ctx)
	if err != nil {
		return fmt.Errorf("resume node checks: %w", err)
	}
	var errs []error
	for _, check := range open {
		if err = n.readoptStart(ctx, check); err != nil {
			errs = append(errs, fmt.Errorf("resume node check %s: %w", check.ID, err))
		}
	}
	return errors.Join(errs...)
}

// readoptStart drives check in the background at its repository (see checkRepository), as Run starts a new check, under
// a context that Close cancels. The check is read again under mu, so one that a drive ended after Resume listed it is
// left alone, and the drive starts from the stored row. It returns an error when the check's epic or step or the check
// cannot be read or the runner is closed.
func (n *NodeChecks) readoptStart(ctx context.Context, check store.NodeCheck) error {
	repo, err := n.checkRepository(ctx, check)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return errNodeChecksClosed
	}
	if _, driven := n.cancels[check.ID]; driven {
		return nil
	}
	current, err := n.store.NodeCheck(ctx, check.ID)
	if err != nil {
		return fmt.Errorf("read node check: %w", err)
	}
	if current.State != store.NodeRunning || current.Sample != "" {
		return nil
	}
	driveCtx, cancel := context.WithCancelCause(startctx.Leave(context.WithoutCancel(ctx)))
	n.cancels[check.ID] = cancel
	n.ends[check.ID] = make(chan struct{})
	n.drives.Go(func() {
		n.readoptDrive(driveCtx, repo, current)
		n.finish(check.ID)
	})
	return nil
}

// readoptDrive takes up check at repo, on its host (see checkHost). A test run of a step that has ended is run no
// further, since nothing will read it (readoptOrphan). A check with a stored grant readopts its gate, and any other
// check runs from the start. A check whose host or step cannot be read is left for a restart.
func (n *NodeChecks) readoptDrive(ctx context.Context, repo string, check store.NodeCheck) {
	host, hostName, err := n.checkHost(ctx, check)
	if err != nil {
		n.logger.InfoContext(ctx, "node check left for a restart", "check", check.ID, "err", err)
		return
	}
	if orphaned, ended, stepErr := n.stepEnded(ctx, check); stepErr != nil {
		n.logger.InfoContext(ctx, "node check left for a restart", "check", check.ID, "err", stepErr)
		return
	} else if orphaned {
		n.record(ctx, check.ID, n.readoptOrphan(ctx, host, repo, check, ended))
		return
	}
	if check.Grant == "" {
		n.readoptUnlaunched(ctx, host, repo, check)
		return
	}
	n.readoptGranted(ctx, host, hostName, repo, check)
}

// stepEnded reports whether check is a test run of a step that has ended, and how the step ended. A check of no step is
// not such a one.
func (n *NodeChecks) stepEnded(ctx context.Context, check store.NodeCheck) (bool, string, error) {
	if check.Step == "" {
		return false, "", nil
	}
	row, err := n.store.Step(ctx, check.Step)
	if err != nil {
		return false, "", fmt.Errorf("step %s of node check %s: %w", check.Step, check.ID, err)
	}
	return row.End != "", row.End, nil
}

// readoptOrphan ends check, a test run whose step ended with end while it ran, as a check that did not run: the gate
// that asked for it will read no output, so its holder is stopped and cleared and its worktree removed rather than run
// on, and a later return of a resumed step that asks again runs it afresh.
func (n *NodeChecks) readoptOrphan(
	ctx context.Context, host hostexec.Host, repo string, check store.NodeCheck, end string,
) store.NodeCheckEnd {
	if clearErr := gateClear(ctx, host, check.Holder); clearErr != nil {
		n.logger.WarnContext(ctx, "node check cleanup failed", "check", check.ID, "holder", check.Holder,
			"err", clearErr)
	}
	reason := fmt.Sprintf("its step %s ended %s before the run finished, so nothing would read it", check.Step, end)
	return n.end(ctx, host, repo, filepath.Join(n.worktrees, check.ID), nil, reason)
}

// readoptUnlaunched runs check from the start when no grant is stored, so its gate never launched. A worktree a restart
// found at its path is what a start stopped before the grant left, whole or part made, so clearUnlaunchedWorktree clears it
// on host before the check runs again. A clear that fails, or that Close cuts short, leaves the check for the next restart.
func (n *NodeChecks) readoptUnlaunched(ctx context.Context, host hostexec.Host, repo string, check store.NodeCheck) {
	worktree := filepath.Join(n.worktrees, check.ID)
	if err := clearUnlaunchedWorktree(ctx, host, repo, worktree); err != nil {
		n.logger.WarnContext(ctx, "clear worktree of unlaunched node check", "check", check.ID, "err", err)
		return
	}
	n.drive(ctx, repo, check)
}

// readoptGranted readopts the gate of check under its stored grant on host, and records its end as drive does: with the
// Go module path of repo on host as the end's module (RepositoryModule), and the end stored (see drive and record). A gate
// that detaches again records nothing, so the next restart readopts it.
func (n *NodeChecks) readoptGranted(
	ctx context.Context, host hostexec.Host, hostName, repo string, check store.NodeCheck,
) {
	// The module is read before the gate is touched, as drive reads it: a read that Close cuts short leaves the gate and its
	// holder for the next restart.
	module := RepositoryModule(ctx, host, repo)
	if ctx.Err() != nil {
		n.logger.InfoContext(ctx, "node check left for a restart", "check", check.ID, "err", ctx.Err())
		return
	}
	end, err := n.readoptEnd(ctx, host, hostName, repo, check)
	if err != nil {
		n.logger.InfoContext(ctx, "node check left for a restart", "check", check.ID, "err", err)
		return
	}
	end.Module = module
	n.commitResult(ctx, host, check, end)
}

// readoptEnd readopts the gate of check under its stored grant on host, stored as hostName, and returns how the check
// ended. A gate that cannot be readopted ends lost. It returns an error matching errGateDetach when the gate detaches
// again, and an error when ctx ends before the gate is touched, so the check is left running with its holder for a
// restart.
func (n *NodeChecks) readoptEnd(
	ctx context.Context, host hostexec.Host, hostName, repo string, check store.NodeCheck,
) (store.NodeCheckEnd, error) {
	worktree := filepath.Join(n.worktrees, check.ID)
	req, err := n.readoptRequest(ctx, host, hostName, repo, worktree, check)
	if err != nil {
		if ctx.Err() != nil {
			return store.NodeCheckEnd{}, fmt.Errorf("readopt node check %s: %w", check.ID, err)
		}
		return n.readoptLost(ctx, host, repo, worktree, check, err), nil
	}
	gate := n.checkGate(host, repo, worktree, check, nil)
	if FleetRuled(n.pools) || store.IsOrdinaryMergeCheck(check) {
		if err = n.prepareCheck(ctx, &gate, check); err != nil {
			return n.readoptLost(ctx, host, repo, worktree, check, err), nil
		}
		gate.Started = func(ctx context.Context, grant, holder string) error {
			return n.retry(
				ctx,
				"node check grant",
				check.ID,
				func(ctx context.Context) error { return n.store.SetNodeCheckGrant(ctx, check.ID, grant, holder) },
			)
		}
	}
	result, err := readoptGrantedGate(ctx, n.pools, req, gate, check.Grant)
	switch {
	case errors.Is(err, errGateDetach):
		// The gate keeps running under its holder in worktree, so neither is removed: a restart readopts it again.
		return store.NodeCheckEnd{}, err
	case err != nil:
		return n.readoptLost(ctx, host, repo, worktree, check, err), nil
	}
	return n.end(ctx, host, repo, worktree, &result, ""), nil
}

// readoptRequest re-adds check's worktree on host when a restart removed it, and returns the grant request the check queues
// in it.
func (n *NodeChecks) readoptRequest(
	ctx context.Context, host hostexec.Host, hostName, repo, worktree string, check store.NodeCheck,
) (grants.Request, error) {
	if err := captureEnsureWorktree(ctx, host, repo, check.Revision, worktree); err != nil {
		return grants.Request{}, err
	}
	return n.checkRequest(ctx, host, hostName, repo, worktree, check)
}

// readoptLost ends check, whose gate cannot be readopted because of cause, as lost at a restart, with the build of this
// orreryd as the build that lost it. Nothing reads its holder again, so the holder is stopped and cleared before the
// worktree is removed. A failure to clear it is logged, as end logs a failed clean-up.
func (n *NodeChecks) readoptLost(
	ctx context.Context, host hostexec.Host, repo, worktree string, check store.NodeCheck, cause error,
) store.NodeCheckEnd {
	n.logger.WarnContext(ctx, "node check lost at a restart", "check", check.ID, "err", cause)
	if clearErr := gateClear(ctx, host, check.Holder); clearErr != nil {
		n.logger.WarnContext(
			ctx,
			"node check cleanup failed",
			"check",
			check.ID,
			"holder",
			check.Holder,
			"err",
			clearErr,
		)
	}
	// Legacy release and integrate runners retry LostAtRestart under a new
	// work ID. A ruled loss without retry authority must not escape that fence.
	reason := store.LostAtRestart
	if FleetRuled(n.pools) {
		reason = "fleet attempt needs reconciliation; no restart authorized"
	}
	ended := n.end(ctx, host, repo, worktree, nil, reason)
	ended.Build = n.build
	return ended
}

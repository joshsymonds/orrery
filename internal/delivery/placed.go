package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/portable"
)

type commandNode interface {
	RunCommand(context.Context, *fleet.CommandWork) (*fleet.CommandAnswer, error)
}

type commandTarget struct {
	hostexec.Host
	send func(context.Context, *fleet.CommandWork) (*fleet.CommandAnswer, error)
}

func (c *Controller) target(name string) (commandTarget, error) {
	h, err := c.placementFiles(name)
	if err != nil {
		return commandTarget{}, err
	}
	if name == c.host {
		return commandTarget{h, func(ctx context.Context, q *fleet.CommandWork) (*fleet.CommandAnswer, error) {
			return NodeCommand(ctx, filepath.Join(c.root, "incoming"), c.WorkerScope, q)
		}}, nil
	}
	node, ok := h.(commandNode)
	if !ok {
		return commandTarget{}, errors.New("host has no command worker")
	}
	return commandTarget{h, node.RunCommand}, nil
}

func (c *Controller) commandHost(s *state, i *v1.Invocation, override string) (string, error) {
	host := c.placementHost(s)
	if override == "" || override == host {
		return host, nil
	}
	if i != nil && !slices.Contains(s.Environment.GetRecipe().GetCommandHosts(), override) {
		return "", denied("command host outside the approved project hosts")
	}
	if _, err := c.target(override); err != nil {
		return "", invalid("select a configured command host")
	}
	return override, nil
}

func (c *Controller) placed(j *job) bool {
	return !j.OnNode &&
		(j.Attempt.Host != "" && j.Attempt.Host != c.host || j.SourceHost != "" && j.SourceHost != c.host)
}

// The controller authorizes dispatch under the Design gate, then hands off
// outside it. The staged marker survives lost launch replies and prevents
// recreating a missing node spool after any possible execution.
func (c *Controller) watch(ctx context.Context, dir, id, host string) (*receipt, error) {
	return c.watchDesign(ctx, dir, id, host, "")
}

func (c *Controller) watchDesign(ctx context.Context, dir, id, host, design string) (*receipt, error) {
	j, valid := readJob(dir, id, host)
	if !valid {
		return lostReceipt("Unverifiable command request. Inspect effects before retrying."), nil
	}
	if !c.placed(j) {
		return c.monitor(ctx, dir, id)
	}
	if exists(dir, "receipt") {
		return savedReceipt(dir, id)
	}
	target, err := c.target(j.Attempt.Host)
	if err != nil {
		return nil, err
	}
	// Older direct command spools did not store the Design. Recover it
	// from the caller following the durable attempt.
	if design != "" {
		j.Design = design
	}
	return c.watchNode(ctx, dir, j, target)
}

func readReceipt(dir string) (*receipt, error) {
	r := receipt{Result: capture.Result{ExitCode: capture.NoExit}}
	return &r, readPrivate(filepath.Join(dir, receiptFile), &r)
}

func savedReceipt(dir, id string) (*receipt, error) {
	r, err := readReceipt(dir)
	if err == nil && r.Execution == id {
		return r, nil
	}
	return lostReceipt("Unverifiable receipt. Inspect original execution."), nil
}

func (c *Controller) watchNode(ctx context.Context, dir string, j *job, target commandTarget) (*receipt, error) {
	// The capture caller and recovery scan may both observe acceptance.
	// Wait for the transfer owner, or take over if it exits before staging.
	for !exists(dir, "staged") && (j.Source == nil || !dispatched(dir)) {
		r, err := c.stageRemote(ctx, dir, j, target)
		if !errors.Is(err, holder.ErrLocked) {
			if r != nil || err != nil && !errors.Is(err, errAwait) {
				return r, err
			}
			break
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for transfer: %w", ctx.Err())
		case <-time.After(refresh):
		}
	}
	if j.releasePack != nil {
		j.releasePack()
	}
	if exists(dir, "receipt") {
		return j.savedNodeReceipt(dir)
	}
	if j.Source != nil {
		return c.followScheduled(ctx, dir, j, target)
	}
	return c.followDirect(ctx, dir, j, target)
}

func (c *Controller) followDirect(ctx context.Context, dir string, j *job, target commandTarget) (*receipt, error) {
	if err := c.withdrawRevoked(ctx, j, target); err != nil {
		return nil, err
	}
	return target.follow(ctx, dir, j.Attempt.Execution, j.Prepare)
}

func (c *Controller) withdrawRevoked(ctx context.Context, j *job, target commandTarget) error {
	id := j.Attempt.Execution
	if refusal, err := c.transferAuthority(ctx, j); err != nil {
		return err
	} else if refusal != nil {
		// A lost wait reply may hide a running command. Only the worker
		// can decide whether withdrawal still applies.
		if _, err = target.send(ctx, &fleet.CommandWork{Operation: withdrawCommand, Execution: id}); err != nil {
			return fmt.Errorf("withdraw direct dispatch: %w", err)
		}
	}
	return nil
}

func (j *job) savedNodeReceipt(dir string) (*receipt, error) {
	r, err := savedReceipt(dir, j.Attempt.Execution)
	if j.Source != nil && err == nil && !r.matchesPlacement(j.Attempt.Placement) {
		return lostReceipt("Unverifiable scheduled receipt. Inspect original execution."), nil
	}
	return r, err
}

func (target commandTarget) follow(ctx context.Context, dir, id string, prepare bool) (*receipt, error) {
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchStop(wait, dir, cancel)
	var answer *fleet.CommandAnswer
	var err error
	if !exists(dir, "cancel") {
		answer, err = target.send(wait, &fleet.CommandWork{Operation: waitCommand, Execution: id})
	}
	if exists(dir, "cancel") && ctx.Err() == nil {
		answer, err = target.send(ctx, &fleet.CommandWork{Operation: cancelCommand, Execution: id})
		if err == nil && answer.Receipt == nil {
			answer, err = target.send(ctx, &fleet.CommandWork{Operation: waitCommand, Execution: id})
		}
	}
	if err != nil {
		return nil, fmt.Errorf("follow command: %w", err)
	}
	r, err := decodeReceipt(answer.GetReceipt(), id)
	if err != nil {
		return nil, err
	}
	if !prepare || r.Result.ExitCode != 0 || exists(dir, "cancel") {
		if _, err = target.send(ctx, &fleet.CommandWork{Operation: cleanCommand, Execution: id}); err != nil {
			return nil, fmt.Errorf("clean command: %w", err)
		}
	}
	if failure := persist(filepath.Join(dir, "receipt"), r); failure != nil {
		return nil, failure
	}
	return r, nil
}

func (c *Controller) stageRemote(ctx context.Context, dir string, j *job, target commandTarget) (*receipt, error) {
	lock, err := holder.Lock(filepath.Join(dir, "transfer"))
	if err != nil {
		return nil, fmt.Errorf("lock command transfer: %w", err)
	}
	defer lock.Close()
	if exists(dir, "staged") || j.Source != nil && dispatched(dir) {
		return nil, errAwait
	}
	if exists(dir, "cancel") {
		return lostReceipt("Cancelled before transfer"), nil
	}
	id := j.Attempt.Execution
	transfer, stop := context.WithCancel(ctx)
	defer stop()
	go watchStop(transfer, dir, stop)
	if j.Source != nil {
		// Owning the spool lock proves any previous sender is gone, even
		// if it crashed before recording the result of a staging RPC.
		if err = c.ledger.EndTransfer(ctx, j.transferTicket()); err != nil {
			return nil, fmt.Errorf("recover command transfer: %w", err)
		}
		if failure := c.verifyTarget(transfer, target, j.scheduledTarget(), "", false); failure != nil {
			return nil, failure
		}
	}
	answer, err := target.send(transfer, &fleet.CommandWork{Operation: reserveCommand, Execution: id})
	if err != nil {
		if exists(dir, "cancel") {
			return lostReceipt("Cancelled before staging"), nil
		}
		return nil, fmt.Errorf("reserve command: %w", err)
	}
	if answer.Staged {
		if j.Source != nil && answer.Fence != j.Attempt.Placement.Fence {
			return nil, errors.New("another dispatch fence owns the node spool")
		}
		return nil, mark(dir, "staged")
	}
	return c.installJob(transfer, dir, j, target, answer.Root)
}

func (c *Controller) installJob(
	ctx context.Context,
	dir string,
	j *job,
	target commandTarget,
	root string,
) (*receipt, error) {
	id := j.Attempt.Execution
	r := lostReceipt("")
	r.Manifest = j.Attempt.Manifest
	if j.Attempt.Origin != ordinary {
		p := new(profile)

		if loaded := j.loadProfile(r, p, c.host) == nil; !loaded {
			r.Limit = "Restore approved project environment."
			return r, nil
		}
		if !p.allows(j.Attempt.Host) {
			r.Missing = "Approve private bindings for this command host."
			r.Limit = r.Missing
			return r, nil
		}
		j.Profile = p
	}
	if j.Source != nil {
		if err := c.checkScheduledGrant(j.Attempt.Host, j.Profile); err != nil {
			return lostReceipt(err.Error()), nil
		}
	}
	if refusal, err := c.transferAuthority(ctx, j); refusal != nil || err != nil {
		return refusal, err
	}
	work := filepath.Join(root, "commands", id, "work")
	if failure := c.transfer(ctx, j, target, work); failure != nil {
		if exists(dir, "cancel") {
			return lostReceipt("Cancelled during transfer"), nil
		}
		if ctx.Err() != nil {
			return nil, failure
		}
		r.Limit = "Could not transfer the Git workspace. Check the source revision, destination and host access."
		r.Missing = r.Limit
		return r, nil
	}
	return c.stageInputs(ctx, dir, j, target, root)
}

func (c *Controller) stageInputs(
	ctx context.Context,
	dir string,
	j *job,
	target commandTarget,
	root string,
) (*receipt, error) {
	if j.Source != nil {
		if err := c.verifyTransferTarget(ctx, j, target, root); err != nil {
			return lostReceipt(err.Error()), nil
		}
	}
	if refusal, err := c.transferAuthority(ctx, j); refusal != nil || err != nil {
		return refusal, err
	}
	sent := false
	err := c.withTransfer(ctx, j, func() error {
		return c.stageJob(ctx, j, target, func() error {
			sent = true
			return nil
		})
	})
	if err != nil {
		if !sent {
			return lostReceipt(err.Error()), nil
		}
		return nil, fmt.Errorf("stage command: %w", err)
	}
	return nil, mark(dir, "staged")
}

// Record an offer only once the inputs may actually leave the controller.
// Scheduled transfers already hold a pinned connection and a ledger ticket.
func (c *Controller) stageJob(ctx context.Context, j *job, target commandTarget, offer func() error) error {
	send := func(ctx context.Context) error {
		if err := offer(); err != nil {
			return err
		}
		_, err := target.send(ctx, &fleet.CommandWork{
			Operation: stageCommand, Execution: j.Attempt.Execution, Request: encodeJob(j),
			Directory: j.Dir, Repository: j.Repo,
		})
		return errors.Join(err)
	}
	if j.Source == nil && j.Profile.private() {
		return c.withPrivateTarget(ctx, j, target, send)
	}
	return send(ctx)
}

func (c *Controller) transfer(ctx context.Context, j *job, target commandTarget, work string) error {
	if j.Source != nil {
		return c.transferSnapshot(ctx, j, target, work)
	}
	if j.Attempt.Origin == ordinary || j.Attempt.Origin == workspaceCapture {
		if j.SourceHost == j.Attempt.Host {
			j.Repo = j.Dir
			return nil
		}
		source, err := c.placementFiles(j.SourceHost)
		if err != nil {
			return err
		}
		return transferDirty(ctx, j, source, target.Host, work)
	}
	from := portable.Location{Host: hostexec.NewLocal(), Dir: j.Repo}
	if j.Prepare {
		j.Repo = j.Dir + "-source"
		source := portable.Location{Host: target.Host, Dir: j.Repo}
		track := c.trackRole(j.Attempt.Host, j.Dir, j.Profile.Public)
		return copyRole(ctx, source, from.Dir, j.Dir, j.Attempt.Manifest.Revision, track)
	}
	j.Disposable = true
	j.Dir = filepath.Join(work, "checkout")
	j.Repo = filepath.Join(work, "source")
	if err := portable.Copy(
		ctx,
		from,
		portable.Location{Host: target.Host, Dir: j.Repo},
		j.Attempt.Manifest.Revision,
	); err != nil {
		return fmt.Errorf("copy command revision: %w", err)
	}
	return nil
}

func transferDirty(ctx context.Context, j *job, source, target hostexec.Host, work string) error {
	out, err := source.Git(ctx, hostexec.GitCall{Dir: j.Dir, Args: []string{"rev-parse", "--show-toplevel"}})
	if err != nil {
		return errors.New("cross-host command requires a Git workspace")
	}
	root := strings.TrimSuffix(string(out), "\n")
	sub, err := filepath.Rel(root, j.Dir)
	if err != nil || !filepath.IsLocal(sub) {
		return errors.New("command directory outside checkout")
	}
	j.Disposable = true
	j.Repo = filepath.Join(work, "snapshot")
	j.Dir = filepath.Join(j.Repo, sub)
	j.Attempt.Manifest.Directory = sub
	if err = portable.Copy(
		ctx,
		portable.Location{Host: source, Dir: root},
		portable.Location{Host: target, Dir: j.Repo},
		"",
	); err != nil {
		return fmt.Errorf("copy command workspace: %w", err)
	}
	return nil
}

func (c *Controller) cleanRoleOnHost(ctx context.Context, a *v1.CommandAttempt) {
	target, err := c.target(a.Host)
	if err == nil {
		_, err = target.send(ctx, &fleet.CommandWork{Operation: cleanCommand, Execution: a.Execution})
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.log.WarnContext(ctx, "remote role cleanup failed", "attempt", a.Id, "error", err)
	}
}

func readJob(dir, id, host string) (*job, bool) {
	var j job
	ok := readPrivate(filepath.Join(dir, "request"), &j) == nil && j.Attempt.GetExecution() == id &&
		j.Attempt.Host == host
	return &j, ok
}

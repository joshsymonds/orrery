package delivery

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/holder"
)

// offeredMark is left before a node is told of a guarded command, so that a
// restart knows whether the node has to be asked.
const offeredMark = "offered"

// operations gives the transitions of one Release their persistence, their
// authority and their durable commands.
type operations struct {
	shipment
}

func (c *Controller) dispatcher(s *state, r *v1.Release, k *v1.Candidate) rollout.Dispatcher {
	h := &operations{shipment{c: c, s: s, r: r, k: k}}
	return rollout.Dispatcher{Clock: c.intervals, Commands: h, Outside: h.outside}
}

// outside gives up the record's gate for a command. See shipment.outside.
func (h *operations) outside(ctx context.Context, step func()) error {
	func() {
		h.s.gate.Unlock()
		defer h.s.gate.Lock()
		step()
	}()
	return h.refresh(ctx, func(s *state) bool { return s.record.Ledgers[h.r.Candidate] != nil })
}

// SaveLedger commits the transitions with the record they belong to.
func (h *operations) SaveLedger(ctx context.Context, l rollout.Ledger) error {
	held, err := h.s.guarded(h.r.Candidate)
	if err != nil {
		return err
	}
	if l.Version != held.Version+1 {
		return errors.New("the transitions were changed meanwhile")
	}
	data, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode guarded transitions: %w", err)
	}
	if h.s.record.Ledgers == nil {
		h.s.record.Ledgers = map[string][]byte{}
	}
	h.s.record.Ledgers[h.r.Candidate] = data
	if failure := h.s.mirrorTransitions(h.r, &l); failure != nil {
		return failure
	}
	h.s.credit(h.r)
	return h.c.save(ctx, h.s)
}

// Authorize decides on every effect of one command from the records as they
// are now.
func (h *operations) Authorize(ctx context.Context, q rollout.Authority) (rollout.Permit, error) {
	return h.c.permitTransition(ctx, h.s, h.r, h.k, q)
}

// job describes one durable command. Its checkout holds the approved files,
// never those of the Candidate.
func (h *operations) job(call rollout.Call, execution string, argv []string, limit time.Duration) *job {
	now := h.c.now()
	b := call.Binding
	return &job{
		Root: h.c.root,
		Repo: h.s.agreement().Repository,
		Dir:  filepath.Join(h.c.root, "attempt-"+execution),
		Argv: argv,
		Attempt: &v1.CommandAttempt{
			Id: execution, Execution: execution, Actor: controllerActor, Agreement: h.s.Generation,
			Host: cmp.Or(b.Host, h.c.host), Submitted: now.UnixMilli(), Started: now.UnixMilli(),
			Deadline: now.Add(limit).UnixMilli(), Origin: operationOrigin, Subject: subject(releaseKind, h.r.Candidate),
			Manifest: &v1.InputManifest{
				Revision: b.Revision, Directory: ".", Environment: b.Environment, Argv: displayArgs(argv),
				TimeoutSeconds: int64(limit / time.Second),
			},
		},
	}
}

func seconds(n int64) time.Duration { return time.Duration(n) * time.Second }

func (h *operations) apply(p *rollout.Progress, execution string) *job {
	call := *p.Transition.Apply
	return h.job(
		call,
		execution,
		operationArgv(&p.Transition, p.Operation, p.Occurrence(), call, time.Time{}),
		seconds(p.Transition.DeadlineSeconds),
	)
}

// near runs a step that needs the host of a command. The step ends when contact
// with that host is lost, so that one host that is away does not hold up the
// other operations of the Release. The command itself goes on.
func (h *operations) near(ctx context.Context, host string, step func(context.Context) error) error {
	host = cmp.Or(host, h.c.host)
	if host == h.c.host {
		return step(ctx)
	}
	reached, cancel := h.c.steps.DeliveryContext(ctx, host)
	defer cancel()
	if reached.Err() != nil && ctx.Err() == nil {
		return errors.New("host " + host + " is offline")
	}
	err := step(reached)
	if err != nil && reached.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("contact with host %s was lost: %w", host, err)
	}
	return err
}

// Prepare writes the request, and brings the files to another host. Its limit
// has passed, so that it cannot start before Dispatch gives it another.
func (h *operations) Prepare(ctx context.Context, p rollout.Progress, execution string) error {
	return h.near(ctx, p.Transition.Apply.Binding.Host, func(ctx context.Context) error {
		return h.prepare(ctx, p, execution)
	})
}

func (h *operations) prepare(ctx context.Context, p rollout.Progress, execution string) error {
	j := h.apply(&p, execution)
	j.Attempt.Guard = &v1.CommandGuard{StartBy: 1, Operation: p.Operation}
	dir := h.c.spool(j.Attempt)
	if exists(dir, "request") {
		return nil
	}
	if err := holder.PrepareDir(dir); err != nil {
		return fmt.Errorf("prepare command spool: %w", err)
	}
	if !h.c.placed(j) {
		return persist(filepath.Join(dir, "request"), j)
	}
	target, err := h.c.target(j.Attempt.Host)
	if err != nil {
		return err
	}
	if _, err = h.c.nodeProfile(ctx, j); err != nil {
		return err
	}
	answer, err := target.send(ctx, &fleet.CommandWork{Operation: reserveCommand, Execution: execution})
	if err != nil {
		return fmt.Errorf("reserve command: %w", err)
	}
	if answer.Staged {
		return errors.New("the host already holds this command")
	}
	work := filepath.Join(answer.Root, "commands", execution, "work")
	if failure := h.c.transfer(ctx, j, target, work); failure != nil {
		return failure
	}
	return persist(filepath.Join(dir, "request"), j)
}

// Dispatch hands a prepared command over under the permit that was just given.
func (h *operations) Dispatch(ctx context.Context, p rollout.Progress, d rollout.Dispatch, start rollout.Start) error {
	return h.near(ctx, p.Transition.Apply.Binding.Host, func(ctx context.Context) error {
		return h.dispatch(ctx, p, d, start)
	})
}

func (h *operations) dispatch(ctx context.Context, p rollout.Progress, d rollout.Dispatch, start rollout.Start) error {
	host := cmp.Or(p.Transition.Apply.Binding.Host, h.c.host)
	dir := filepath.Join(h.c.root, "commands", d.Execution)
	j, valid := readJob(dir, d.Execution, host)
	if !valid {
		return errors.New("the prepared command is gone")
	}
	guard := &v1.CommandGuard{
		StartBy: millis(start.By), Operation: p.Operation, RecoverAt: millis(start.RecoverAt),
		Restore: start.Restore, RestoreUntil: millis(start.RestoreUntil), Unattended: start.Unattended,
	}
	if p.Transition.Recovery != nil {
		data, err := json.Marshal(p.Transition)
		if err != nil {
			return fmt.Errorf("encode the recovery plan: %w", err)
		}
		guard.Transition = data
	}
	j.Attempt.Guard = guard
	j.Argv = operationArgv(&p.Transition, p.Operation, p.Occurrence(), *p.Transition.Apply, start.By)
	j.Attempt.Manifest.Argv = displayArgs(j.Argv)
	j.Attempt.Started = h.c.now().UnixMilli()
	j.Attempt.Deadline = h.c.now().Add(seconds(p.Transition.DeadlineSeconds)).UnixMilli()
	if err := persist(filepath.Join(dir, "request"), j); err != nil {
		return err
	}
	profile, err := h.c.nodeProfile(ctx, j)
	if err != nil {
		return err
	}
	if !h.c.placed(j) {
		return h.c.accept(ctx, j.Attempt)
	}
	target, err := h.c.target(host)
	if err != nil {
		return err
	}
	j.Profile = profile
	if err = h.c.stageJob(ctx, j, target, func() error { return mark(dir, offeredMark) }); err != nil {
		return fmt.Errorf("stage command: %w", err)
	}
	return errors.Join(markOnce(dir, "staged"), markOnce(dir, "accepted"))
}

// nodeProfile returns the environment the command host may still use.
func (c *Controller) nodeProfile(ctx context.Context, j *job) (*profile, error) {
	p := j.Profile
	if p == nil {
		p = new(profile)
		if err := j.loadProfile(&receipt{Manifest: j.Attempt.Manifest}, p, c.host); err != nil {
			return nil, err
		}
	}
	if !p.allows(j.Attempt.Host) {
		return nil, errors.New("approve private bindings for host " + j.Attempt.Host)
	}
	if p.private() {
		if !c.currentBindings(p.Public) {
			return nil, errors.New("private inputs changed before dispatch")
		}
		if err := c.checkPrivateHost(ctx, projectOf(p.Public), j.Attempt.Host); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Await recovers a command by its identity. One that was not handed over is
// fenced, so that nothing can start it later.
func (h *operations) Await(
	ctx context.Context,
	p rollout.Progress,
	execution string,
) (ended rollout.Ended, err error) {
	err = h.near(ctx, p.Transition.Apply.Binding.Host, func(ctx context.Context) error {
		ended, err = h.await(ctx, p, execution)
		return err
	})
	return ended, err
}

func (h *operations) await(ctx context.Context, p rollout.Progress, execution string) (rollout.Ended, error) {
	host := cmp.Or(p.Transition.Apply.Binding.Host, h.c.host)
	dir := filepath.Join(h.c.root, "commands", execution)
	j, valid := readJob(dir, execution, host)
	if !valid {
		return rollout.Ended{
			Lost:   true,
			Result: lostReceipt("").Result,
			Detail: "the record of the command is gone",
		}, nil
	}
	fenced, err := h.fence(ctx, dir, j)
	if err != nil {
		return rollout.Ended{}, err
	}
	if fenced {
		h.release(ctx, j)
		return rollout.Ended{NotStarted: true}, nil
	}
	var r *receipt
	if h.c.placed(j) {
		r, err = h.c.awaitNode(ctx, dir, j)
	} else {
		r, err = h.c.monitor(ctx, dir, execution)
	}
	if err != nil {
		return rollout.Ended{}, err
	}
	if !h.c.placed(j) && !exists(dir, "accepted") {
		h.release(ctx, j)
		return rollout.Ended{NotStarted: true, Detail: "the command host did not start"}, markOnce(dir, "cancel")
	}
	out := outcomeOf(r)
	// A recovery is only of use once something ran. One that never started
	// leaves nothing to restore, and the next attempt gets a new identity.
	if p.Transition.Recovery == nil || out.NotStarted {
		h.release(ctx, j)
	} else if out.Recovered != nil {
		// The host judged first. Close the owner's restoration window and
		// reread under the same fence before crediting or freeing anything.
		out.Recovered, err = h.standDown(ctx, p, execution)
	}
	return out, err
}

// release drops the scratch of a command that will not be looked at again,
// on this host or on the host that ran it.
func (h *operations) release(ctx context.Context, j *job) {
	if h.c.placed(j) {
		h.c.cleanNodeCommand(ctx, j)
		return
	}
	h.c.clear(ctx, j)
}

// cleanNodeCommand asks the host of a command to drop its scratch and its
// checkout. The record it keeps is only the request, once it has ended.
func (c *Controller) cleanNodeCommand(ctx context.Context, j *job) {
	target, err := c.target(j.Attempt.Host)
	if err == nil {
		_, err = target.send(ctx, &fleet.CommandWork{Operation: cleanCommand, Execution: j.Attempt.Execution})
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.log.WarnContext(ctx, "command host cleanup failed", "execution", j.Attempt.Execution, "error", err)
	}
}

// clear drops the scratch of a command that is over. Its receipt stays.
func (c *Controller) clear(ctx context.Context, j *job) {
	if c.placed(j) {
		return
	}
	c.dropTemporary(j.Attempt)
	eraseFiles(j.Dir, c.spool(j.Attempt))
	c.cleanup(ctx, j.Repo, j.Dir)
}

func (r *receipt) recovered() *rollout.Recovered {
	done := r.Manifest.GetRecovery()
	if done == nil {
		return nil
	}
	return &rollout.Recovered{Outcome: rollout.Outcome(done.Outcome), Detail: done.Detail, At: moment(done.UnixMillis)}
}

func outcomeOf(r *receipt) rollout.Ended {
	out := rollout.Ended{Result: r.Result, Detail: r.Limit, Recovered: r.recovered()}
	switch {
	case r.Limit == notStarted || r.Limit == expiredBeforeLaunch || r.Limit == cancelledBeforeAcceptance:
		out.NotStarted = true
	case r.Missing != "":
		// The environment failed before the command could run.
		out.NotStarted, out.Detail = true, r.Missing
	case r.Result.ExitCode == capture.NoExit:
		out.Lost = true
	}
	return out
}

// fence reports whether a command was certainly not handed over, and sees to
// it that it stays so. A worker that is starting holds the lease.
func (h *operations) fence(ctx context.Context, dir string, j *job) (bool, error) {
	if exists(dir, "accepted") || exists(dir, "receipt") {
		return false, nil
	}
	if !h.c.placed(j) {
		lock, err := holder.Lock(filepath.Join(dir, "lock"))
		if errors.Is(err, holder.ErrLocked) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("contact command host: %w", err)
		}
		defer lock.Close()
		if exists(dir, "accepted") || exists(dir, "receipt") {
			return false, nil
		}
		return true, markOnce(dir, "cancel")
	}
	if exists(dir, offeredMark) {
		target, err := h.c.target(j.Attempt.Host)
		if err != nil {
			return false, err
		}
		answer, err := target.send(ctx, &fleet.CommandWork{Operation: reserveCommand, Execution: j.Attempt.Execution})
		if err != nil {
			return false, fmt.Errorf("ask the command host: %w", err)
		}
		if answer.Staged {
			return false, errors.Join(markOnce(dir, "staged"), markOnce(dir, "accepted"))
		}
	}
	return true, markOnce(dir, "cancel")
}

// awaitNode follows a guarded command on another host. While that host
// watches over the result, its record can still change, so it is asked again.
func (c *Controller) awaitNode(ctx context.Context, dir string, j *job) (*receipt, error) {
	watched := j.Attempt.GetGuard().GetRecoverAt() != 0
	if exists(dir, "receipt") && !watched {
		return savedReceipt(dir, j.Attempt.Execution)
	}
	target, err := c.target(j.Attempt.Host)
	if err != nil {
		return nil, err
	}
	if failure := c.withdrawRevoked(ctx, j, target); failure != nil {
		return nil, failure
	}
	if !watched {
		return target.follow(ctx, dir, j.Attempt.Execution, false)
	}
	return target.ask(ctx, j.Attempt.Execution, waitCommand)
}

func (target commandTarget) ask(ctx context.Context, execution string, what fleet.CommandOperation) (*receipt, error) {
	answer, err := target.send(ctx, &fleet.CommandWork{Operation: what, Execution: execution})
	if err != nil {
		return nil, fmt.Errorf("ask the command host: %w", err)
	}
	return decodeReceipt(answer.GetReceipt(), execution)
}

// StandDown takes the judgement of a result from the command's host. If the
// host was first, its record is returned once it is complete.
func (h *operations) StandDown(
	ctx context.Context,
	p rollout.Progress,
	execution string,
) (done *rollout.Recovered, err error) {
	err = h.near(ctx, p.Transition.Apply.Binding.Host, func(ctx context.Context) error {
		done, err = h.standDown(ctx, p, execution)
		return err
	})
	return done, err
}

func (h *operations) standDown(
	ctx context.Context,
	p rollout.Progress,
	execution string,
) (*rollout.Recovered, error) {
	host := cmp.Or(p.Transition.Apply.Binding.Host, h.c.host)
	dir := filepath.Join(h.c.root, "commands", execution)
	j, valid := readJob(dir, execution, host)
	if !valid {
		return nil, errors.New("the record of the command is gone")
	}
	if !h.c.placed(j) {
		if err := judgeOnHost(dir); err != nil {
			return nil, err
		}
		r, err := h.c.monitor(ctx, dir, execution)
		if err != nil {
			return nil, err
		}
		h.c.clear(ctx, j)
		return r.recovered(), nil
	}
	target, err := h.c.target(host)
	if err != nil {
		return nil, err
	}
	if _, err = target.send(ctx, &fleet.CommandWork{Operation: cancelCommand, Execution: execution}); err != nil {
		return nil, fmt.Errorf("end the watch of the command host: %w", err)
	}
	r, err := target.ask(ctx, execution, waitCommand)
	if err != nil {
		return nil, err
	}
	if _, err = target.send(ctx, &fleet.CommandWork{Operation: cleanCommand, Execution: execution}); err != nil {
		return nil, fmt.Errorf("clean command: %w", err)
	}
	return r.recovered(), nil
}

// Run observes something afresh. Every run has its own identity, so no
// earlier result can answer for it.
func (h *operations) Run(
	ctx context.Context,
	call rollout.Call,
	limit time.Duration,
) (string, capture.Result, error) {
	return h.observe(ctx, call, call.Argv(), limit)
}

func (h *operations) observe(
	ctx context.Context,
	call rollout.Call,
	argv []string,
	limit time.Duration,
) (string, capture.Result, error) {
	execution := "read-" + rand.Text()
	j := h.job(call, execution, argv, limit)
	var result capture.Result
	err := h.near(ctx, j.Attempt.Host, func(ctx context.Context) (err error) {
		result, err = h.c.runOnce(ctx, j, limit)
		return err
	})
	return execution, result, err
}

// runOnce runs a command that no record waits for, and drops its spool.
func (c *Controller) runOnce(ctx context.Context, j *job, limit time.Duration) (capture.Result, error) {
	// Marked before the record exists, so that a concurrent sweep never takes it.
	c.checking.Store(j.Attempt.Execution, true)
	defer c.checking.Delete(j.Attempt.Execution)
	c.sweepReads(ctx)
	dir := c.spool(j.Attempt)
	if err := holder.PrepareDir(dir); err != nil {
		return capture.Result{}, fmt.Errorf("prepare command spool: %w", err)
	}
	if err := persist(filepath.Join(dir, "request"), j); err != nil {
		return capture.Result{}, err
	}
	if !c.placed(j) {
		if _, err := c.nodeProfile(ctx, j); err != nil {
			c.dropSpool(j.Attempt)
			return capture.Result{}, err
		}
	}
	// The spool is the worker's record until the worker ends. It is dropped
	// only once the worker has ended, or when it is abandoned and later swept.
	limited, cancel := clock.WithTimeout(ctx, c.intervals, limit)
	defer cancel()
	r, err := c.watch(limited, dir, j.Attempt.Execution, j.Attempt.Host)
	if err != nil {
		if stopErr := markOnce(dir, "cancel"); stopErr != nil && !errors.Is(stopErr, os.ErrNotExist) {
			err = errors.Join(err, stopErr)
		}
		if ctx.Err() == nil {
			c.abandon(ctx, dir, j)
		}
		return capture.Result{}, err
	}
	c.clear(ctx, j)
	// The caller copies what it needs of the receipt.
	c.dropSpool(j.Attempt)
	return r.Result, r.unseen()
}

// abandon removes what a command leaves that was told to end, once it has. A
// controller that stops itself does not wait for that. When the command does
// not end in time, its record stays for sweepReads.
func (c *Controller) abandon(ctx context.Context, dir string, j *job) {
	const patience = 10 * time.Second
	limited, cancel := clock.WithTimeout(ctx, c.intervals, patience)
	defer cancel()
	if _, err := c.watch(limited, dir, j.Attempt.Execution, j.Attempt.Host); err != nil {
		c.log.WarnContext(ctx, "a command did not end in time", "execution", j.Attempt.Execution, "error", err)
		return
	}
	c.clear(ctx, j)
	c.dropSpool(j.Attempt)
}

// sweepReads collects the records of reads that were abandoned, most often
// when the controller stopped during one. A read whose worker still runs is
// kept: its cancel marker ends it, and a later sweep collects it.
func (c *Controller) sweepReads(ctx context.Context) {
	var dirs []string
	for _, pattern := range []string{"read-*", "integrate-*"} {
		entries, err := filepath.Glob(filepath.Join(c.root, "commands", pattern))
		if err != nil {
			return
		}
		dirs = append(dirs, entries...)
	}
	for _, dir := range dirs {
		id := filepath.Base(dir)
		if _, busy := c.checking.Load(id); busy {
			continue
		}
		var j job
		if readPrivate(filepath.Join(dir, "request"), &j) != nil || j.Attempt.GetExecution() != id ||
			j.Attempt.GetGuard() != nil || j.Attempt.GetOrigin() != operationOrigin {
			continue
		}
		lock, lockErr := holder.Lock(filepath.Join(dir, "lock"))
		if errors.Is(lockErr, holder.ErrLocked) {
			continue
		}
		if lockErr != nil {
			c.log.WarnContext(ctx, "read record not swept", "execution", id, "error", lockErr)
			continue
		}
		if lockErr = lock.Close(); lockErr != nil {
			c.log.WarnContext(ctx, "read record not swept", "execution", id, "error", lockErr)
			continue
		}
		c.clear(ctx, &j)
		c.dropSpool(j.Attempt)
	}
}

// Report adds an event to the history. A receipt or a health result also
// becomes an Observation, which a Director can rely on.
func (h *operations) Report(ctx context.Context, event rollout.Event) error {
	if event.Kind != rollout.StoppedEvent {
		h.evidence(event)
	}
	event.Destination = cmp.Or(event.Destination, event.Transition)
	return h.shipment.Report(ctx, event)
}

func (h *operations) evidence(event rollout.Event) {
	for _, o := range h.s.Observations {
		if o.Id == event.ID {
			return
		}
	}
	l, err := h.s.guarded(h.r.Candidate)
	if err != nil {
		return
	}
	p := l.Find(event.Transition)
	if p == nil {
		return
	}
	text, limit := event.Transition+" is "+string(event.Outcome)+". "+event.Detail, "Read once, at this time."
	var argv []string
	exit := int32(0)
	if receipt := event.Change; receipt != nil {
		text = fmt.Sprintf("%s holds %q.", receipt.Resource.Key(), receipt.Identity)
		if receipt.Changed {
			text += fmt.Sprintf(" Before %s it held %q.", event.Transition, receipt.Before)
		}
		for _, change := range p.Transition.Changes {
			if change.Resource == receipt.Resource {
				argv = change.Read.Argv()
			}
		}
	} else if n := len(p.Verifications); n > 0 {
		for _, check := range p.Verifications[n-1].Checks {
			text += fmt.Sprintf("\n%s: %s, exit %d. %s", check.Name, check.Outcome, check.ExitCode, check.Output)
			if check.Outcome != rollout.Healthy {
				exit = cmp.Or(check.ExitCode, 1)
			}
		}
	}
	o := h.c.observation(
		h.s,
		controllerActor,
		event.ID,
		h.k.Revision,
		proto.CloneOf(
			subject(releaseKind, h.r.Candidate),
		),
		argv,
		capture.Result{Text: text, ExitCode: verdictExit(event.Outcome, exit), Host: h.c.host},
	)
	o.Origin, o.UnixMillis, o.Evidence.Limitations = operationOrigin, event.At.UnixMilli(), limit
}

// verdictExit is the exit code stored with an Observation of an event. The
// verdict is the authority, not the checks under it: a failed verdict is never
// zero, even when every check that was read looked healthy, and an unknown
// verdict has no established result at all, so it is NoExit.
func verdictExit(outcome rollout.Outcome, exit int32) int32 {
	if outcome == rollout.Unknown {
		return capture.NoExit
	}
	// A failure the controller judged is established, so it has a code.
	if outcome == rollout.Failed && (exit == 0 || exit == capture.NoExit) {
		return 1
	}
	return exit
}

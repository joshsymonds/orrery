package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// checkStarted is the History cause of each run of a check, committed before
// the run. A start that no outcome follows was interrupted.
const checkStarted = "mandatory check started"

// checkRun is one run of a Candidate's next mandatory check.
type checkRun struct {
	key, id, candidate string
	index              int
	repo, revision     string
	argv               []string
	limit              time.Duration
	// dir belongs to this run alone. The checkout of an interrupted run can hold
	// its partial output, and after a crash even its surviving processes.
	dir string
	// interrupted is the checkout of the run before it, when there was one.
	interrupted string
	// The outcome, set once the command has ended.
	result     capture.Result
	limitation string
	ended      time.Time
}

// checks starts the next mandatory check of each reviewed Candidate, and records
// the outcomes that an earlier pass could not save. The caller holds the gate.
func (c *Controller) checks(ctx context.Context, s *state) {
	for _, k := range s.Candidates {
		key := s.id + "/" + k.Submission.Id
		var err error
		if held, busy := c.checking.Load(key); busy {
			// A command still running is held as true, and one that ended as its run.
			run, ended := held.(*checkRun)
			if !ended {
				continue
			}
			err = c.recordCheck(ctx, s, run)
		} else if s.Execution == active && !s.closed() && s.owesCheck(k) {
			err = c.startCheck(ctx, s, k, key)
		}
		if err != nil {
			// What the failed write left in s is not the record, so stop here.
			if ctx.Err() == nil {
				c.recoverLater(ctx, s.id, err)
			}
			return
		}
	}
}

func (s *state) owesCheck(k *v1.Candidate) bool {
	return s.current(k) && len(k.Checks) < len(s.agreement().Checks) &&
		slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool { return r.Candidate == k.Submission.Id })
}

// startCheck commits the start before anything runs.
func (c *Controller) startCheck(ctx context.Context, s *state, k *v1.Candidate, key string) error {
	index := len(k.Checks)
	// The slash cannot occur in an operation id. Separate the namespaces
	// even when the author chooses a name that resembles a check.
	id := fmt.Sprintf("check/%s/%d", k.Submission.Id, index)
	starts := 0
	for _, h := range s.History {
		if h.Cause == checkStarted && h.Detail == id {
			starts++
		}
	}
	dir := func(attempt int) string {
		return filepath.Join(c.root, fmt.Sprintf("check-%x-%d", sha256.Sum256([]byte(s.id+"/"+id)), attempt))
	}
	run := &checkRun{
		key:       key,
		id:        id,
		candidate: k.Submission.Id,
		index:     index,
		repo:      s.agreement().Repository,
		revision:  k.Revision,
		argv:      []string{"sh", "-ec", s.agreement().Checks[index]},
		dir:       dir(starts),
		limit:     time.Duration(s.agreement().CheckTimeoutSeconds) * time.Second,
	}
	if starts > 0 {
		run.interrupted = dir(starts - 1)
	}
	c.history(s, "controller", "", checkStarted, id, subject(candidateKind, k.Submission.Id))
	if err := c.save(ctx, s); err != nil {
		return err
	}
	c.checking.Store(key, true)
	c.wg.Go(func() { c.runCheck(ctx, s.id, run) })
	return nil
}

func (c *Controller) runCheck(ctx context.Context, design string, run *checkRun) {
	c.execute(ctx, run)
	gate := c.gate(design)
	gate.Lock()
	defer gate.Unlock()
	if ctx.Err() != nil {
		// The controller is stopping and may itself have ended the command. That
		// is no outcome. The next controller finds the start and runs it afresh.
		c.checking.Delete(run.key)
		return
	}
	s, err := c.load(ctx, design)
	if err == nil {
		err = c.recordCheck(ctx, s, run)
	}
	if err != nil {
		// Keep the outcome for the recovery pass. The command has had its run.
		c.checking.Store(run.key, run)
		if ctx.Err() == nil {
			c.recoverLater(ctx, design, err)
		}
	}
}

// execute runs the command in its fresh checkout within any agreed limit. Only a
// command seen to exit by itself keeps its exit code.
func (c *Controller) execute(parent context.Context, run *checkRun) {
	ctx := parent
	if run.limit != 0 {
		var cancel context.CancelFunc
		ctx, cancel = clock.WithTimeout(parent, c.intervals, run.limit)
		defer cancel()
	}
	if run.interrupted != "" {
		c.cleanup(ctx, run.repo, run.interrupted)
	}
	err := workspace.Checkout(ctx, run.repo, run.dir, run.revision)
	if err == nil {
		run.result, err = capture.Run(ctx, run.dir, run.argv)
	}
	run.ended = c.now()
	if err == nil {
		return
	}
	reason := capture.Sanitize(err.Error())
	run.limitation = "No exit was observed: " + reason.Text
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		run.limitation = fmt.Sprintf("Stopped at the %s limit for a mandatory check. %s", run.limit, reason.Text)
	}
	run.result.Redacted = run.result.Redacted || reason.Redacted
	run.result.ExitCode = capture.NoExit
}

// recordCheck commits the outcome of an ended run with the work it makes due.
// The caller holds the gate and discards s after an error.
func (c *Controller) recordCheck(ctx context.Context, s *state, run *checkRun) error {
	k := s.candidate(run.candidate)
	if len(k.Checks) != run.index {
		c.checking.Delete(run.key)
		c.cleanup(ctx, run.repo, run.dir)
		return nil
	}
	sub := subject(candidateKind, run.candidate)
	obs := c.observation(s, "controller", run.id, run.revision, sub, run.argv, run.result)
	obs.Generation = k.Generation
	obs.UnixMillis = run.ended.UnixMilli()
	obs.Evidence.Limitations = run.limitation
	k.Checks = append(k.Checks, obs.Id)
	c.history(s, "controller", "", "mandatory check", obs.Id, sub)
	if !s.closed() && s.current(k) {
		if run.result.ExitCode != 0 {
			if ch := s.assembler(k); ch != nil {
				s.inform(ch, obs.Id, "mandatory check failed")
			} else {
				s.direct(obs.Id, "mandatory check failed", k.Revision)
			}
		}
		s.offer(k)
	}
	// Under the Design lock, close the record with its last outcome.
	c.checking.Delete(run.key)
	if err := c.save(ctx, s); err != nil {
		c.checking.Store(run.key, run)
		return err
	}
	c.cleanup(ctx, run.repo, run.dir)
	return nil
}

// A closed mandate cannot start work, but the controller must still be able
// to persist an outcome for a command it started before closure.
func (c *Controller) pendingChecks(s *state) bool {
	for _, k := range s.Candidates {
		if _, ok := c.checking.Load(s.id + "/" + k.Submission.Id); ok {
			return true
		}
	}
	return false
}

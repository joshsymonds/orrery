package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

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
	generation         int64
	repo, revision     string
	argv               []string
	limit              time.Duration
	// dir belongs to this run alone. The checkout of an interrupted run can hold
	// its partial output, and after a crash even its surviving processes.
	dir string
	// interrupted is the checkout of the run before it, when there was one.
	interrupted string
	setup       *checkSetup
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
			// A command still running is held as its cancel function, and one that ended as its run.
			run, ended := held.(*checkRun)
			if !ended {
				if cancel, ok := held.(context.CancelFunc); ok && (k.StopCheck || s.closed()) {
					cancel()
				}
				continue
			}
			err = c.recordCheck(ctx, s, run)
		} else if k.StopCheck || s.Execution == active && !s.closed() && s.owesCheck(k) {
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

// Controller-issued IDs carry the command index in the agreement
// that ran it. Resolve the original command there, never from redacted
// display arguments. A suffix distinguishes retries and later agreements.
func checkIndex(id string) int {
	fields := strings.Split(id, "/")
	const position = 2
	if len(fields) <= position {
		return -1
	}
	n, err := strconv.Atoi(fields[position])
	if err != nil {
		return -1
	}
	return n
}

// Match once per required command, preserving duplicate obligations. Keep
// every historical Observation, including failures removed by amendment.
func (s *state) requiredChecks(k *v1.Candidate) []string {
	required := s.agreement().Checks
	slots := make([]string, len(required))
	for _, o := range s.Observations {
		if !slices.Contains(k.Checks, o.Id) {
			continue
		}
		commands := s.Agreements[o.Generation-1].Checks
		n := checkIndex(o.Id)
		if n < 0 || n >= len(commands) {
			continue
		}
		for j, cmd := range required {
			if slots[j] == "" && cmd == commands[n] {
				slots[j] = o.Id
				break
			}
		}
	}
	return slots
}

func (s *state) owesCheck(k *v1.Candidate) bool {
	return s.current(k) && (k.RetryCheck != "" || slices.Contains(s.requiredChecks(k), "")) &&
		slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool { return r.Candidate == k.Submission.Id })
}

func (s *state) nextCheck(k *v1.Candidate) string {
	if k.RunningCheck != "" {
		return k.RunningCheck
	}
	index := slices.Index(s.requiredChecks(k), k.RetryCheck)
	id := fmt.Sprintf("check/%s/%d", k.Submission.Id, index)
	if k.Generation != s.Generation {
		id += fmt.Sprintf("/g%d", s.Generation)
	}
	if k.RetryCheck != "" {
		id += fmt.Sprintf("/%d", len(s.Observations))
	}
	return id
}

// startCheck commits the start before anything runs.
func (c *Controller) startCheck(ctx context.Context, s *state, k *v1.Candidate, key string) error {
	id := s.nextCheck(k)
	index := checkIndex(id)
	generation := s.Generation
	starts := 0
	for _, h := range s.History {
		if h.Cause == checkStarted && h.Detail == id {
			if starts == 0 {
				generation = h.Generation
			}
			starts++
		}
	}
	dir := func(attempt int) string {
		return filepath.Join(c.root, fmt.Sprintf("check-%x-%d", sha256.Sum256([]byte(s.id+"/"+id)), attempt))
	}
	// An interrupted run belongs to the agreement that supplied the
	// command, even if the owner removed or reordered checks since.
	agreement := s.Agreements[generation-1]
	if index < 0 || index >= len(agreement.Checks) {
		return fmt.Errorf("missing command for %s at generation %d", id, generation)
	}
	run := &checkRun{
		key:        key,
		id:         id,
		candidate:  k.Submission.Id,
		index:      slices.Index(k.Checks, k.RetryCheck),
		generation: generation,
		repo:       s.agreement().Repository,
		revision:   k.Revision,
		argv:       []string{"sh", "-ec", agreement.Checks[index]},
		dir:        dir(starts),
		limit:      time.Duration(s.agreement().CheckTimeoutSeconds) * time.Second,
	}
	if starts > 0 {
		run.interrupted = dir(starts - 1)
	}
	if k.StopCheck {
		run.result.ExitCode = capture.NoExit
		run.limitation = "Owner stopped check before recovery"
		run.ended = c.now()
		return c.recordCheck(ctx, s, run)
	}
	k.RunningCheck = id
	c.history(s, "controller", "", checkStarted, id, subject(candidateKind, k.Submission.Id))
	if err := c.save(ctx, s); err != nil {
		return err
	}
	command, cancel := context.WithCancel(ctx)
	c.checking.Store(key, cancel)
	c.wg.Go(func() { defer cancel(); c.runCheck(ctx, command, s.id, run) })
	return nil
}

func (c *Controller) runCheck(ctx, command context.Context, design string, run *checkRun) {
	c.execute(command, run)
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

// Setup has its own evidence. Only the agreed command can satisfy the check.
type checkSetup struct {
	argv   []string
	result capture.Result
	ended  time.Time
}

func (c *Controller) prepareCheck(ctx context.Context, run *checkRun) error {
	command, err := workspace.CheckSetup(ctx, run.repo)
	if err != nil {
		return fmt.Errorf("configure check setup: %w", err)
	}
	if command == "" {
		return nil
	}
	setup := &checkSetup{argv: []string{"sh", "-ec", command}}
	run.setup = setup
	setup.result, err = capture.Run(ctx, run.dir, setup.argv)
	setup.ended = c.now()
	if err != nil {
		return fmt.Errorf("check setup: %w", err)
	}
	if setup.result.ExitCode != 0 {
		return fmt.Errorf("check setup failed with exit %d", setup.result.ExitCode)
	}
	head, dirty, err := workspace.Head(ctx, run.dir)
	if err != nil {
		return fmt.Errorf("inspect check setup: %w", err)
	}
	if dirty || head != run.revision {
		return errors.New("check setup changed the Candidate; install only ignored files")
	}
	return nil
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
		err = c.prepareCheck(ctx, run)
	}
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
	if k.RunningCheck != run.id {
		c.checking.Delete(run.key)
		c.cleanup(ctx, run.repo, run.dir)
		return nil
	}
	sub := subject(candidateKind, run.candidate)
	record := func(id string, argv []string, result capture.Result, ended time.Time) *v1.Observation {
		o := c.observation(s, "controller", id, run.revision, sub, argv, result)
		o.Generation = run.generation
		o.UnixMillis = ended.UnixMilli()
		return o
	}
	var sources []string
	if setup := run.setup; setup != nil {
		o := record(run.id+"/setup", setup.argv, setup.result, setup.ended)
		sources = []string{o.Id}
	}
	obs := record(run.id, run.argv, run.result, run.ended)
	obs.Evidence.Observations = sources
	obs.Evidence.Limitations = run.limitation
	if k.StopCheck {
		obs.ExitCode = proto.Int32(capture.NoExit)
		obs.Evidence.Limitations = "Owner stopped check. " + run.limitation
	}
	if k.RetryCheck != "" {
		k.Checks[run.index] = obs.Id
	} else {
		k.Checks = append(k.Checks, obs.Id)
	}
	k.RunningCheck, k.RetryCheck, k.StopCheck = "", "", false
	c.history(s, "controller", "", "mandatory check", obs.Id, sub)
	// A retained assessment already covers the new agreement. A late
	// outcome still belongs to the command and generation that ran it.
	if !s.closed() && s.current(k) && slices.Contains(s.requiredChecks(k), obs.Id) {
		if obs.GetExitCode() != 0 {
			s.checkFailed(k, obs.Id)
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

func (s *state) stopCheck(id string) bool {
	for _, k := range s.Candidates {
		if id != "" && k.RunningCheck == id {
			k.StopCheck = true
			return true
		}
	}
	return false
}

// Roles may repeat a mandatory check without retrying a model execution.
func (s *state) repeatCheck(i *v1.Invocation, id string) error {
	for _, k := range s.Candidates {
		if slices.Contains(k.Checks, id) &&
			(i.Role == director || i.Role == engineer && slices.Contains(k.Submission.Changes, i.Subject.Id)) {
			return s.retryWork(id)
		}
	}
	return denied("select a failed mandatory check on a Candidate in your commission")
}

// Replace only the failed check's slot. The earlier Observation and the
// independent Review remain attached to the same Candidate.
func (s *state) retryWork(id string) error {
	for _, k := range s.Candidates {
		if !slices.Contains(s.requiredChecks(k), id) {
			continue
		}
		if s.Execution != active || !s.current(k) || k.RunningCheck != "" || k.RetryCheck != "" {
			return stale("select an idle current Candidate")
		}
		for _, o := range s.Observations {
			if o.Id == id && !passedCheck(k, id, o) {
				k.RetryCheck = id
				return nil
			}
		}
		return stale("select a failed or interrupted check")
	}
	return s.retry(id)
}

func (s *state) checkFailed(k *v1.Candidate, id string) {
	if r := s.lastReview(
		k,
	); r.GetStage() != "" && r.Stage != waitingChecks &&
		r.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
		// A correction batch or inconclusive handoff will carry this
		// evidence. Never launch competing work on the frozen Candidate.
		return
	}
	if ch := s.change(k.Assembler); ch != nil {
		s.inform(ch, id, "mandatory check failed")
	} else {
		s.direct(id, "mandatory check failed", k.Revision)
	}
}

// A failure can arrive before the decision or after it. Give the
// responsible Engineer the same recovery path in either order.
func (s *state) checkHandoff(k *v1.Candidate) {
	for _, id := range s.requiredChecks(k) {
		if id != "" && id != k.RetryCheck &&
			!slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return passedCheck(k, id, o) }) {
			s.checkFailed(k, id)
		}
	}
}

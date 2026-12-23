package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Wake coalesces committed updates. The records, rather than this signal, name the work.
func (c *Controller) Wake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Start recovers committed obligations and subscribes to changes.
func (c *Controller) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	c.wg.Go(func() {
		c.Wake()
		var retry <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.retryScan:
				if retry == nil {
					retry = c.intervals.After(time.Second)
				}
			case <-retry:
				retry = nil
				c.Wake()
			case <-c.wake:
				if err := c.scan(ctx); err != nil && ctx.Err() == nil {
					c.recoverLater(ctx, "", err)
				}
			}
		}
	})
}

// Stop cancels recovery. The session manager releases in-flight writes when
// it detaches its holders, so the caller waits only after closing sessions.
func (c *Controller) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
}

// Wait drains recovery before shutdown closes the writer.
func (c *Controller) Wait() { c.wg.Wait() }

func (c *Controller) scan(ctx context.Context) error {
	rows, err := c.db.OpenDeliveries(ctx)
	if err != nil {
		return fmt.Errorf("recover Designs: %w", err)
	}
	for _, row := range rows {
		c.schedule(ctx, row.ID)
	}
	return nil
}

func (c *Controller) reconcile(ctx context.Context, id string) error {
	l := c.gate(id)
	l.Lock()
	defer l.Unlock()
	s, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	for _, i := range s.Invocations {
		if i.State != running && i.State != queued {
			continue
		}
		if failure := c.recoverInvocation(ctx, s, i); failure != nil {
			return failure
		}
	}
	if s.Execution == active && !s.closed() {
		if failure := c.deliver(ctx, s); failure != nil {
			return failure
		}
		c.checks(ctx, s)
	}
	return nil
}

func (s *state) owned(i *v1.Invocation) []string {
	switch i.Role {
	case engineer:
		return s.change(i.Subject.Id).Commission.Owned
	case implementer:
		return s.assignment(i.Subject.Id).Brief.Owned
	default:
		return nil
	}
}

func (c *Controller) launch(ctx context.Context, s *state, i *v1.Invocation) error {
	if err := os.MkdirAll(c.root, 0o700); err != nil {
		return fmt.Errorf("prepare delivery worktrees: %w", err)
	}
	owned := s.checkoutPaths(i)
	repo := s.agreement().Repository
	start := enginehost.StepStart{
		DeliveryID: i.Id,
		Agent:      i.Profile,
		Prompt:     brief.Prompt(s.Design, i),
		Schema:     brief.Schema(i.Role),
		DoneValue:  brief.DoneValue(i.Role),
		Workspace:  repo,
		Revision:   i.Base,
		ReadOnly:   len(owned) == 0,
		Owned:      owned,
		Purpose:    i.Role + " " + i.Subject.Id,
		Host:       c.host,
	}
	var err error
	if !start.ReadOnly {
		start.Workspace = filepath.Join(c.root, i.Id)
		err = workspace.Checkout(ctx, repo, start.Workspace, i.Base)
	}
	if err == nil {
		_, err = c.steps.Start(ctx, start)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("launch interrupted: %w", ctx.Err())
	}
	if err != nil {
		i.State = ended
		i.Fault = capture.Sanitize(err.Error()).Text
		s.notify(owner, i.Id, "launch failed")
		c.history(s, i.Id, "", "launch failed", i.Fault, i.Subject)
	} else {
		if failure := c.started(ctx, s, i, start); failure != nil {
			return failure
		}
		c.history(s, i.Id, "", i.Cause, i.Profile, i.Subject)
	}
	return c.save(ctx, s)
}

func (c *Controller) end(ctx context.Context, s *state, i *v1.Invocation, row store.StepRow) {
	i.State = ended
	s.recordReturn(ctx, i, row)
	c.history(s, i.Id, "", "return", i.Status, i.Subject)
	s.recordOutcome(i)
	if s.closed() || s.Generation != i.Generation {
		return
	}
	if !s.responsible(i) {
		return
	}
	if i.Role == engineer && i.Revision != "" {
		s.change(i.Subject.Id).Revision = i.Revision
	}
	if i.Fault != "" && i.Role != implementer {
		s.notify(owner, i.Id, "execution failed")
		return
	}
	switch i.Role {
	case engineer:
		s.engineered(i)
	case implementer:
		ch := s.change(s.assignment(i.Subject.Id).Change)
		s.inform(ch, i.Id, "assignment returned")
	case reviewer:
		s.reviewed(i)
	case shipper:
		s.shipped(i)
	}
	for _, w := range s.Waits {
		if w.Recipient == i.Id && w.Satisfied {
			s.resume(i, w.Reason.Event)
			break
		}
	}
}

func (s *state) engineered(i *v1.Invocation) {
	ch := s.change(i.Subject.Id)
	if i.Status != "ready" {
		ch.Phase = blocked
		return
	}
	k := s.candidate(ch.Candidate)
	if !s.current(k) {
		ch.Phase = "available"
		return
	}
	if k.Revision != i.Revision {
		i.Fault = "submitted Candidate differs from final checkout"
		return
	}
	for _, id := range k.Submission.Changes {
		s.change(id).Phase = "reviewing"
	}
	r := s.enqueue(reviewer, "candidate", k.Revision, subject(candidateKind, k.Submission.Id))
	r.Recipient = i.Id
	s.Reviews = append(s.Reviews, &v1.Review{Candidate: k.Submission.Id, Generation: s.Generation, Execution: r.Id})
}

func (s *state) reviewed(i *v1.Invocation) {
	k := s.candidate(i.Subject.Id)
	if !s.current(k) {
		return
	}
	if s.routeCorrections(i, k) {
		return
	}
	if i.Status == "accepted" {
		s.offer(k)
		return
	}
	ch := s.change(s.invocation(i.Recipient).Subject.Id)
	cause := i.Status
	if i.Status == "changes_requested" {
		ch.Revision = k.Revision
		ch.Candidate = ""
		cause = "correction"
	}
	s.inform(ch, i.Id, cause)
}

func (s *state) shipped(i *v1.Invocation) {
	r := s.release(i.Subject.Id)
	if r.Execution != i.Id || r.Released {
		return
	}
	if i.Status != "released" || !confirmed(r) {
		if i.Status == "released" {
			i.Fault = "reported released without confirmation at every destination"
		}
		s.notify(owner, i.Id, "publication unresolved")
		return
	}
	r.Released = true
	s.enqueue(director, "released "+i.Subject.Id, i.Base, subject(designKind, s.id))
}

func (c *Controller) checks(ctx context.Context, s *state) {
	for _, k := range s.Candidates {
		if !s.current(k) || len(k.Checks) >= len(s.agreement().Checks) {
			continue
		}
		if !slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool { return r.Candidate == k.Submission.Id }) {
			continue
		}
		key := fmt.Sprintf("%s/%s/%d", s.id, k.Submission.Id, len(k.Checks))
		if _, exists := c.checking.LoadOrStore(key, true); exists {
			continue
		}
		c.wg.Go(func() {
			defer c.checking.Delete(key)
			if err := c.runCheck(ctx, s, k); err != nil && ctx.Err() == nil {
				c.log.ErrorContext(ctx, "mandatory check", "error", err)
			}
		})
	}
}

func (c *Controller) runCheck(ctx context.Context, before *state, k *v1.Candidate) error {
	a := before.agreement()
	n := len(k.Checks)
	id := k.Submission.Id
	// The slash cannot occur in an operation id. Separate the namespaces
	// even when the author chooses a name that resembles a check.
	checkID := fmt.Sprintf("check/%s/%d", id, n)
	dir := filepath.Join(c.root, fmt.Sprintf("check-%x", sha256.Sum256([]byte(before.id+"/"+checkID))))
	argv := []string{"sh", "-ec", a.Checks[n]}
	err := workspace.Checkout(ctx, a.Repository, dir, k.Revision)
	var result capture.Result
	if err == nil {
		result, err = capture.Run(ctx, dir, argv)
	}
	if err != nil {
		result = capture.Sanitize(err.Error())
		result.ExitCode = -1
	}
	before.gate.Lock()
	defer before.gate.Unlock()
	s, err := c.load(ctx, before.id)
	if err != nil {
		return err
	}
	actual := s.candidate(id)
	if len(actual.Checks) != n {
		return nil
	}
	sub := subject(candidateKind, id)
	obs := c.observation(s, "controller", checkID, k.Revision, sub, argv, result)
	obs.Generation = k.Generation
	actual.Checks = append(actual.Checks, obs.Id)
	c.history(s, "controller", "", "mandatory check", obs.Id, sub)
	if s.current(actual) {
		if result.ExitCode != 0 {
			s.inform(s.change(k.Submission.Changes[0]), obs.Id, "mandatory check failed")
		}
		s.offer(actual)
	}
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	c.cleanup(ctx, a.Repository, dir)
	return nil
}

// deliver uses the same prompt identity on recovery. Reading a notice and
// resolving its Finding are separate decisions.
func (c *Controller) deliver(ctx context.Context, s *state) error {
	for _, n := range s.Notices {
		if n.Acknowledged || n.DeliveredTo != "" || n.Recipient == owner {
			continue
		}
		i := s.invocation(n.Recipient)
		if !s.authorized(i) || i.State != running {
			continue
		}
		source := s.invocation(n.Source)
		text := fmt.Sprintf("Notice %s: %s. Source %s. Inspect work for detail.", n.Id, n.Cause, n.Source)
		if source != nil {
			text = fmt.Sprintf(
				"Notice %s: %s for %s. Reported %s. Inspect work by ID for the summary, retained revision and checks.",
				n.Id,
				n.Cause,
				source.Subject.Id,
				source.Status,
			)
		}
		err := c.steps.DeliverChildEnd(
			ctx,
			enginehost.DeliverRequest{ID: i.Id, Text: text, PromptID: "delivery-" + i.Id + "-" + n.Id},
		)
		if errors.Is(err, enginehost.ErrSessionBusy) || errors.Is(err, enginehost.ErrStepNotRunning) {
			continue
		}
		if err != nil {
			return fmt.Errorf("deliver notice: %w", err)
		}
		n.DeliveredTo = i.Id
		c.history(s, "controller", "", "notice", n.Id, i.Subject)
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) recoverInvocation(ctx context.Context, s *state, i *v1.Invocation) error {
	row, e := c.db.Step(ctx, i.Id)
	if errors.Is(e, store.ErrNoStep) {
		if i.State == queued && s.authorized(i) {
			if err := c.launch(ctx, s, i); err != nil {
				return err
			}
		}
		return nil
	}
	if e != nil {
		return fmt.Errorf("recover execution: %w", e)
	}
	if i.State == queued {
		i.Workspace = row.Workspace
		if row.ReadOnly {
			i.Workspace = row.Worktree
		}
	}
	if row.End != "" {
		c.end(ctx, s, i, row)
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
		if !row.ReadOnly && i.Revision != "" {
			c.cleanup(ctx, s.agreement().Repository, i.Workspace)
		}
	} else if i.State == queued {
		i.State = running
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) started(ctx context.Context, s *state, i *v1.Invocation, start enginehost.StepStart) error {
	i.State = running
	i.Workspace = start.Workspace
	for _, n := range s.Notices {
		if n.Recipient == i.Id && !n.Acknowledged {
			n.DeliveredTo = i.Id
		}
	}
	if start.ReadOnly {
		row, e := c.db.Step(ctx, i.Id)
		if e != nil {
			return fmt.Errorf("read started worktree: %w", e)
		}
		i.Workspace = row.Worktree
	}
	return nil
}

func (s *state) recordReturn(ctx context.Context, i *v1.Invocation, row store.StepRow) {
	status, summary, err := brief.Parse(i.Role, row.Result)
	if err != nil {
		i.Fault = capture.Sanitize(row.Reason + " " + err.Error()).Text
	} else {
		i.Status = status
		i.Summary = capture.Sanitize(summary).Text
	}
	if row.End != "returned" && row.End != "done" {
		i.Fault = capture.Sanitize(row.End + " " + row.Reason).Text
	}
	if !row.ReadOnly {
		rev, e := workspace.RetainCommitted(ctx, s.agreement().Repository, i.Workspace, i.Base, s.returnPaths(i))
		if e != nil {
			i.Fault = e.Error()
		} else {
			i.Revision = rev.Commit
			i.Paths = rev.Paths
		}
	}
}

func (s *state) recordOutcome(i *v1.Invocation) {
	if i.Role == implementer {
		a := s.assignment(i.Subject.Id)
		if a.Execution == i.Id {
			switch i.Status {
			case "done":
				a.Outcome = v1.AssignmentOutcome_ASSIGNMENT_OUTCOME_DONE
			case blocked:
				a.Outcome = v1.AssignmentOutcome_ASSIGNMENT_OUTCOME_BLOCKED
			}
			a.Revision = i.Revision
			a.Paths = i.Paths
		}
	}
	if i.Role != reviewer || i.Fault != "" {
		return
	}
	for _, r := range s.Reviews {
		if r.Execution != i.Id {
			continue
		}
		switch i.Status {
		case "accepted":
			r.Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
		case "changes_requested":
			r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
		case "inconclusive":
			r.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
		}
	}
}

// checkoutPaths admits the paths a commissioned merge can bring in. The
// submission verifies which commits and contents were actually imported.
func (s *state) checkoutPaths(i *v1.Invocation) []string {
	paths := slices.Clone(s.owned(i))
	if i.Role == engineer {
		for _, id := range s.change(i.Subject.Id).Commission.Integrates {
			if ch := s.change(id); ch != nil && ch.Generation == i.Generation {
				paths = append(paths, ch.Commission.Owned...)
			}
		}
	}
	return paths
}

func (s *state) returnPaths(i *v1.Invocation) []string {
	if i.Role == engineer {
		ch := s.change(i.Subject.Id)
		if ch.Engineer == i.Id && s.current(s.candidate(ch.Candidate)) {
			return s.checkoutPaths(i)
		}
	}
	return s.owned(i)
}

// inform leaves a notice and the work needed to receive it in one commit.
// An active Engineer receives it without another launch. If its session
// ended, assign transfers this and any earlier outstanding notices.
func (s *state) inform(ch *v1.Change, source, cause string) {
	s.notify(ch.Engineer, source, cause)
	if s.invocation(ch.Engineer).State == ended {
		s.assign(ch, cause)
	}
}

// routeCorrections honors each explicit routing decision, including when
// the final verdict disagrees. Multiple Findings can belong to one Engineer.
func (s *state) routeCorrections(i *v1.Invocation, k *v1.Candidate) bool {
	routed := false
	for _, f := range s.Findings {
		if f.Actor != i.Id || f.CorrectionChange == "" || len(f.Dispositions) > 0 {
			continue
		}
		ch := s.change(f.CorrectionChange)
		ch.Revision = k.Revision
		ch.Candidate = ""
		s.inform(ch, f.Id, "correction")
		routed = true
	}
	return routed
}

// schedule coalesces repeated wakes without losing a write that raced the
// last read. Each Design has at most one active recovery worker.
func (c *Controller) schedule(ctx context.Context, id string) {
	l := c.gate(id)
	c.mu.Lock()
	defer c.mu.Unlock()
	if l.scanning {
		l.pending = true
		return
	}
	l.scanning = true
	c.wg.Go(func() {
		for {
			if err := c.reconcile(ctx, id); err != nil && ctx.Err() == nil {
				c.recoverLater(ctx, id, err)
			}
			c.mu.Lock()
			again := l.pending && ctx.Err() == nil
			l.pending = false
			l.scanning = again
			c.mu.Unlock()
			if !again {
				return
			}
		}
	})
}

func (c *Controller) recoverLater(ctx context.Context, id string, err error) {
	c.log.ErrorContext(ctx, "delivery recovery", "design", id, "error", err)
	select {
	case c.retryScan <- struct{}{}:
	default:
	}
}

// cleanup is best effort after committing the retained identity. A dirty or
// unretained checkout is evidence for the next responsible person.
func (c *Controller) cleanup(ctx context.Context, repo, dir string) {
	if filepath.Dir(dir) != c.root {
		return
	}
	if err := workspace.Remove(ctx, repo, dir); err != nil && ctx.Err() == nil {
		c.log.InfoContext(ctx, "kept delivery worktree", "directory", dir, "reason", err)
	}
}

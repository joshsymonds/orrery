package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/vada/internal/delivery/brief"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// StepStored wakes only the Design that owns the execution. During startup
// the step can end before we have loaded its Design for the first time.
func (c *Controller) StepStored(execution string) {
	if value, ok := c.executions.Load(execution); ok {
		if id, valid := value.(string); valid {
			c.wakeDesign(id)
			return
		}
	}
	c.wakeDesign("")
}

func (c *Controller) wakeDesign(id string) {
	c.mu.Lock()
	if c.dirty == nil {
		c.dirty = make(map[string]bool)
	}
	c.dirty[id] = true
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Start recovers committed obligations and subscribes to changes.
func (c *Controller) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	// Restore committed project grants before scheduling or resuming work.
	c.recoverSources(ctx)
	c.startFleet(ctx)
	c.wg.Go(func() {
		c.wakeDesign("")
		c.resumeCommands(ctx)
		scan := time.NewTicker(time.Minute)
		defer scan.Stop()
		var retry <-chan time.Time
		var last time.Time
		const multiplier = 2
		delay := time.Second
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.commandWake:
				c.retryCommands(ctx, false)
			case <-scan.C:
				c.wakeDesign("")
				c.retryCommands(ctx, true)
			case <-c.retryScan:
				if retry == nil {
					if c.now().Sub(last) > time.Minute {
						delay = time.Second
					}
					retry = c.intervals.After(delay)
					delay = min(multiplier*delay, time.Minute)
				}
			case last = <-retry:
				retry = nil
				c.wakeDesign("")
				c.retryCommands(ctx, true)
			case <-c.wake:
				if err := c.drain(ctx); err != nil && ctx.Err() == nil {
					c.recoverLater(ctx, "", err)
				}
			}
		}
	})
}

// Stop cancels recovery. The session manager releases in-flight writes when
// it detaches its holders, so the caller waits only after closing sessions.
func (c *Controller) Stop() {
	c.threadIndex.close()
	if c.cancel != nil {
		c.cancel()
	}
}

// Wait drains recovery before shutdown closes the writer.
func (c *Controller) Wait() { c.wg.Wait() }

func (c *Controller) scan(ctx context.Context) error {
	ids, err := c.db.OpenDeliveryIDs(ctx)
	if err != nil {
		return fmt.Errorf("recover Designs: %w", err)
	}
	for _, id := range ids {
		c.schedule(ctx, id)
	}
	// A lane has no row until its first decision is saved. A wake that got
	// lost before that, or a decision that failed, is repeated here.
	c.lanes.Range(func(key, _ any) bool {
		if id, ok := key.(string); ok && !slices.Contains(ids, id) {
			c.schedule(ctx, id)
		}
		return true
	})
	return nil
}

func (c *Controller) reconcile(ctx context.Context, id string) error {
	switch {
	case isPlan(id):
		return c.resumePlan(ctx, id)
	case strings.HasPrefix(id, lanePrefix):
		return c.ship(ctx, id)
	case reserved(id):
		// An artifact advances with the Release that waits for it.
		return nil
	}
	l := c.gate(id)
	l.Lock()
	defer l.Unlock()
	s, err := c.load(ctx, id)
	if err != nil {
		return err
	}

	if failure := c.upgrade(ctx, s); failure != nil {
		return failure
	}
	c.indexDirector(s)
	if failure := c.reviews(ctx, s); failure != nil {
		return failure
	}
	if failure := c.recoverAll(ctx, s); errors.Is(failure, errTransferSuperseded) {
		c.wakeDesign(id)
		return nil
	} else if failure != nil {
		return failure
	}
	if !s.rowClosed && c.finished(s) {
		// A restart left no running command. Its interrupted start remains visible.
		return c.save(ctx, s)
	}
	if failure := c.shipments(ctx, s); failure != nil {
		return failure
	}
	if c.recoverIdle(s) {
		return c.save(ctx, s)
	}
	return c.commands(ctx, s)
}

var errTransferSuperseded = errors.New("design changed during workspace transfer")

// Each Design has one recovery worker. Its snapshot is private to this pass,
// so readers and decisions can run while the worker copies Git objects.
// Every commit replaces changed under the gate. Discard even a transfer
// failure if the snapshot went stale: a fresh pass decides whether to reuse
// the staged workspace, deliver a notice or record a returned revision.
func (s *state) transfer(remote bool, work func() error) (err error) {
	if !remote {
		return work()
	}
	gate := s.gate
	changed := gate.watch()
	gate.Unlock()
	defer func() {
		gate.Lock()
		if changed != gate.watch() {
			err = errTransferSuperseded
		}
	}()
	return work()
}

func (c *Controller) recoverAll(ctx context.Context, s *state) error {
	for _, i := range s.Invocations {
		if i.State != running && i.State != queued {
			continue
		}
		c.executions.Store(i.Id, s.id)
		if failure := c.recoverInvocation(ctx, s, i); failure != nil {
			return failure
		}
	}
	if s.closed() {
		return nil
	}
	changed, err := c.recoverDirectorQuestions(ctx, s)
	if err != nil {
		return err
	}
	if changed {
		return c.save(ctx, s)
	}
	return c.deliver(ctx, s)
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
	if i.ReviewTask != nil {
		ok, failure := c.admit(ctx, s, i)
		if !ok || failure != nil {
			return failure
		}
	}
	if err := c.prepareLaunch(ctx, s, i); err != nil {
		return err
	}
	owned := s.checkoutPaths(i)
	repo := s.roleRepository(i)
	start := enginehost.StepStart{
		DeliveryID:      i.Id,
		Agent:           i.Profile,
		Schema:          brief.Schema(returnRole(i)),
		DoneValue:       brief.DoneValue(returnRole(i)),
		Workspace:       repo,
		Revision:        i.Base,
		ReadOnly:        len(owned) == 0,
		Owned:           owned,
		Purpose:         i.Role + " " + i.Subject.Id,
		Host:            c.placementHost(s),
		PlacementReason: cmp.Or(s.Placement.GetReason(), "Design placement"),
	}
	shared := staticReviewer(i) && s.latestPreparation(i, i.EnvironmentVersion) == nil
	// A different Design can still be preparing the same snapshot. Wait
	// outside the remote Design gate, then keep the snapshot through launch.
	var unlock func()
	remote := start.Host != c.host
	err := s.transfer(remote, func() error {
		if shared {
			unlock = c.lockSnapshot(c.roleDir(s, i))
		}
		if remote {
			return c.placeRole(ctx, s, i, &start)
		}
		return nil
	})
	if unlock != nil {
		defer unlock()
	}
	if err != nil {
		return c.placementFailure(ctx, s, err)
	}
	defer s.gate.beginLaunch(i.Id)()
	err = c.launchPrepared(ctx, s, i, &start)
	if ctx.Err() != nil {
		return fmt.Errorf("launch interrupted: %w", ctx.Err())
	}
	if err != nil && shared && start.PreparedWorktree != "" {
		c.releaseSnapshot(ctx, repo, start.Host, start.PreparedWorktree, i.Base)
	}
	return c.recordLaunch(ctx, s, i, start, err)
}

const launchFailure = "launch failed"

func (c *Controller) prepareLaunch(ctx context.Context, s *state, i *v1.Invocation) error {
	if i.Role == shipper {
		if err := c.planGuidance(ctx, s, s.release(i.Subject.Id)); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(c.root, 0o700); err != nil {
		return fmt.Errorf("prepare delivery worktrees: %w", err)
	}
	return nil
}

func (c *Controller) recordLaunch(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	start enginehost.StepStart,
	err error,
) error {
	// A node can reject a workspace that the controller can read. Only
	// retry a refusal before publication. A published step owns its outcome.
	if s.Placement != nil && (errors.Is(err, enginehost.ErrBadDir) || errors.Is(err, enginehost.ErrHostUnreachable)) {
		if _, lookup := c.db.Step(ctx, i.Id); errors.Is(lookup, store.ErrNoStep) {
			return c.placementFailure(ctx, s, err)
		}
	}
	if err != nil {
		c.cleanRole(ctx, s, i)
		i.State = ended
		i.Fault = capture.Sanitize(err.Error()).Text
		if i.ReviewTask == nil {
			s.launchFailed(i)
		} else {
			i.ReviewTask.Sealed = c.now().UnixMilli()
		}
		c.history(s, i.Id, "", launchFailure, i.Fault, i.Subject)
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
	cause := "return"
	if i.GetReviewTask().GetDraft() != "" {
		cause = "Design Review return"
	}
	c.history(s, i.Id, "", cause, i.Status, i.Subject)
	if i.ReviewTask != nil {
		t := i.ReviewTask
		t.Sealed = c.now().UnixMilli()
		if !row.Ended.IsZero() {
			t.Sealed = max(t.Started, row.Ended.UnixMilli())
		}
		if usableReturn(i, row) {
			c.history(s, i.Id, "", "read-only checkout", i.Fault, i.Subject)
			i.Uncommitted = true
			i.Fault = ""
		}
		return
	}
	if i.Role != reviewer || i.Fault == "" || usableReturn(i, row) {
		s.recordOutcome(i)
	}
	if s.closed() {
		return
	}
	if s.Generation != i.Generation || !s.responsible(i) {
		s.lateReturn(i)
		return
	}
	if i.Consultation != "" {
		s.advice(i, "specialist returned")
		return
	}
	s.finishExecution(ctx, i, row, c.now())
}

// Earlier contributions are still information for the responsible Engineer.
// After an amendment the Director must first decide what work to retain.
func (s *state) lateReturn(i *v1.Invocation) {
	switch i.Role {
	case implementer:
		a := s.assignment(i.Subject.Id)
		if a.Execution != i.Id {
			return
		}
		ch := s.change(a.Change)
		if ch.Generation == s.Generation || ch.CommissionVersion == i.CommissionVersion {
			s.notify(ch.Engineer, i.Id, "assignment returned")
		}
	case reviewer:
		if i.Generation != s.Generation && i.Consultation == "" && s.stillSubmitted(s.candidate(i.Subject.Id)) {
			s.direct(i.Id, "prior Review", s.agreement().Base)
		}
	}
}

func (s *state) finishExecution(ctx context.Context, i *v1.Invocation, row store.StepRow, now time.Time) {
	if i.Role == engineer && i.Revision != "" && !i.OutsideScope {
		s.change(i.Subject.Id).Revision = i.Revision
	}
	if row.End == "stopped" && row.Reason == "" {
		s.stopped(i)
		return
	}
	s.routeReturn(ctx, i, row, now)
}

// Stopping a worker ends its execution. Its Engineer still needs the outcome.
func (s *state) stopped(i *v1.Invocation) {
	i.Stopped = true
	switch i.Role {
	case engineer:
		s.change(i.Subject.Id).Phase = blocked
	case reviewer:
		s.routeCorrections(i, s.candidate(i.Subject.Id))
	case implementer:
		s.inform(s.change(s.assignment(i.Subject.Id).Change), i.Id, "assignment stopped")
	}
}

// The checkout fault remains visible. Only the in-scope commit is
// available to the assembler or Reviewer, never the scratch files.
func committedReady(i *v1.Invocation) bool {
	return i.Role == engineer && i.Status == ready && i.Revision != "" && !i.OutsideScope
}

// Scratch files in a read-only checkout cannot change the submitted
// Candidate, recorded decisions or confirmed publication effects.
func usableReturn(i *v1.Invocation, row store.StepRow) bool {
	return row.End == "checks_failed" && row.Status != "" && row.Status == i.Status &&
		(row.ReadOnly || committedReady(i))
}

func (s *state) routeReturn(ctx context.Context, i *v1.Invocation, row store.StepRow, now time.Time) {
	if i.Fault != "" && (i.Role != engineer || i.Status != blocked) && i.Role != implementer &&
		!usableReturn(i, row) {
		if i.Role == reviewer && s.routeCorrections(i, s.candidate(i.Subject.Id)) {
			return
		}
		s.failedRole(i, "execution failed")
		return
	}
	switch i.Role {
	case engineer:
		s.engineered(i, now)
		if i.Status == ready {
			s.forwardWork(i)
		}
	case implementer:
		ch := s.change(s.assignment(i.Subject.Id).Change)
		s.inform(ch, i.Id, "assignment returned")
	case reviewer:
		s.reviewed(i)
	case shipper:
		s.shipped(ctx, i)
	}
	s.resumeAnswered(i)
}

// Independent Review may proceed while the Engineer assesses a
// contribution that arrived after submission, including during pause.
func (s *state) forwardWork(i *v1.Invocation) bool {
	ch := s.change(i.Subject.Id)
	for _, n := range s.Notices {
		if n.Recipient == i.Id && !n.Acknowledged && n.DeliveredTo == "" && n.SignalPosition == 0 {
			s.assign(ch, n.Cause)
			return true
		}
	}
	return false
}

func (s *state) consumed(w *v1.Dependency) bool {
	return slices.ContainsFunc(s.Notices, func(n *v1.Notice) bool {
		return n.Recipient == w.Recipient && (n.Acknowledged || n.DeliveredTo == w.Recipient) &&
			n.SignalPosition == w.SignalPosition &&
			n.QuestionId == w.Reason.QuestionId &&
			n.Cause == "answer "+w.Reason.Event
	})
}

func (s *state) resumeOnAnswer(i *v1.Invocation, w *v1.Dependency) {
	// Route an old lead's answer to the Director once. Only a named
	// discovery grant can resume this investigation under bounded Review.
	if i.Role == reviewer && i.Consultation == "" && !s.agreement().SingleReviewer {
		if s.lastReview(s.candidate(i.Subject.Id)).GetExecution() == i.Id && s.responsible(i) {
			next := s.direct(i.Id, "Review incomplete", i.Base)
			s.transferResponsibility(i.Id, next.Id)
			w.Recipient = next.Id
			s.answerNotice(next.Id, w)
		}
		return
	}
	s.resume(i, w.Reason.Event)
}

func (s *state) resumeAnswered(i *v1.Invocation) {
	if !awaits(i) {
		return
	}
	for _, w := range slices.Backward(s.Waits) {
		if w.Recipient != i.Id || !resumesOnCompletion(i, w) {
			continue
		}
		if w.Satisfied && !w.Inline && !s.consumed(w) {
			s.resumeOnAnswer(i, w)
			return
		}
	}
}

func (s *state) engineered(i *v1.Invocation, now time.Time) {
	ch := s.change(i.Subject.Id)
	if i.Status != ready {
		ch.Phase = blocked
		s.blockedEngineer(ch, i)
		return
	}
	k := s.candidate(ch.Candidate)
	if !s.current(k) {
		s.available(ch, i)
		return
	}
	if k.Assembler != "" && k.Assembler != i.Subject.Id {
		if k.Constituents[i.Subject.Id] == i.Revision {
			ch.Phase = s.change(k.Assembler).Phase
			if s.reviewAccepted(k) {
				s.handoff(k)
			}
			return
		}
		// The old Candidate still names its original inputs. Offer the new commit
		// to its assembler just as for an explicitly requested correction.
		ch.Candidate = ""
		s.available(ch, i)
		return
	}
	// Submit identifies the exact Candidate. Keep later commits on the
	// execution without silently substituting them for the submission.
	ch.Revision = k.Revision
	s.shareContribution(ch)
	if s.sourceReviews(k) {
		// Submit retained the resolved commit and verified every source.
		// The lane can now run the frozen checks and admit this Release.
		ch.Phase = accepted
		return
	}
	if slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool { return r.Candidate == k.Submission.Id }) {
		s.resumeAssessment(ch, k, i)
		return
	}
	for _, id := range k.Submission.Changes {
		s.change(id).Phase = reviewing
	}
	if !s.agreement().SingleReviewer {
		s.beginReview(k, i.Id, "", now)
		return
	}
	r := s.enqueue(reviewer, "candidate", k.Revision, subject(candidateKind, k.Submission.Id))
	r.Recipient = i.Id
	s.Reviews = append(s.Reviews, &v1.Review{Candidate: k.Submission.Id, Generation: s.Generation, Execution: r.Id})
}

func (s *state) resumeAssessment(ch *v1.Change, k *v1.Candidate, i *v1.Invocation) {
	ch.Phase = reviewing
	if s.assessmentBlocked(k) {
		ch.Phase = blocked
		s.direct(i.Id, "unresolved assessment", k.Revision)
		return
	}
	if s.reviewAccepted(k) {
		ch.Phase = accepted
		s.handoff(k)
	}
	if s.release(k.Submission.Id).GetReleased() {
		ch.Phase = released
	}
}

// A second ready return cannot turn an inconclusive Review into acceptance.
func (s *state) assessmentBlocked(k *v1.Candidate) bool {
	r := s.lastReview(k)
	return r.GetConclusion() == v1.Conclusion_CONCLUSION_INCONCLUSIVE && !s.waitingForAnswer(r.Execution)
}

func (s *state) waitingForAnswer(id string) bool {
	return slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool {
		return w.Recipient == id && s.awaitingAnswer(w)
	})
}

func (s *state) reviewed(i *v1.Invocation) {
	k := s.candidate(i.Subject.Id)
	if !s.current(k) {
		return
	}
	if s.routeCorrections(i, k) {
		return
	}
	if i.Status == accepted {
		s.offer(k)
		return
	}
	// A Reviewer who asked for information has already routed the
	// uncertainty. The answer resumes that Review.
	if i.Status == inconclusive && s.waitingForAnswer(i.Id) {
		return
	}
	ch := s.change(s.invocation(i.Recipient).Subject.Id)
	cause := i.Status
	if i.Status == changesRequested {
		s.correctionBase(ch, k)
		ch.Candidate = ""
		cause = "correction"
	}
	s.inform(ch, i.Id, cause)
}

func (s *state) investigated(r *v1.Release, i *v1.Invocation, planned bool) bool {
	return r.Discovery || s.delegated() && i.Status == blocked && i.Fault == "" && !planned
}

// A paused Design can receive an outcome without commissioning another Director.
func (s *state) publicationReport(i *v1.Invocation) {
	const cause = "publication investigated"
	if s.Execution != active {
		s.notify(owner, i.Id, cause)
		return
	}
	s.direct(i.Id, cause, i.Base)
}

func (s *state) shipped(ctx context.Context, i *v1.Invocation) {
	r := s.release(i.Subject.Id)
	planned := len(s.record.Rollouts[r.GetCandidate()]) > 0 || len(s.record.Ledgers[r.GetCandidate()]) > 0
	if r == nil || r.Execution != i.Id {
		return
	}
	k := s.candidate(r.Candidate)
	switch {
	case s.deliveredByCommand(r):
		s.published(r, k, i.Id)
		return
	case s.investigated(r, i, planned):
		// What it found, asked or could not do is the Director's to judge.
		if !s.waitingForAnswer(i.Id) {
			s.publicationReport(i)
		}
		return
	case r.Released && !planned:
		s.reassured(r, k, i.Id)
		return
	case i.Status == blocked && s.waitingForAnswer(i.Id):
		// The answer resumes the Shipper even if it crossed this return.
		// Keep confirmed publication visible during the wait.
		if s.confirmed(ctx, r, i.Id) {
			s.published(r, k, i.Id)
		}
		return
	}
	if planned && r.Released && i.Status != released {
		// Publication happened, whatever is wrong with the health.
		s.notify(owner, i.Id, "publication unresolved")
		i.Status = released
	}
	s.shippedBy(ctx, r, k, i)
}

// shippedBy ends a Shipper's work on what it says about the publication.
func (s *state) shippedBy(ctx context.Context, r *v1.Release, k *v1.Candidate, i *v1.Invocation) {
	if i.Status != released || !s.confirmed(ctx, r, i.Id) {
		if i.Status == released {
			i.Fault = "reported released without confirmation at every destination"
		}
		s.notify(owner, i.Id, "publication unresolved")
		return
	}
	r.Released = true
	if completed(r) && !s.expects(r) {
		s.publicationDone(k)
	}
}

// published records a publication whose Shipper still watches its result. The
// Director hears of it once, and again when the evidence changed.
func (s *state) published(r *v1.Release, k *v1.Candidate, execution string) {
	r.Released = true
	switch {
	case !completed(r) || s.expects(r):
	case s.publicationOwed(k):
		s.publicationDone(k)
	default:
		s.reassured(r, k, execution)
	}
}

// deliver uses the same prompt identity on recovery. Reading a notice and
// resolving its Finding are separate decisions.
func (c *Controller) deliver(ctx context.Context, s *state) error {
	for _, n := range s.Notices {
		if n.Acknowledged || n.SupersededBy != 0 || n.DeliveredTo != "" || n.Recipient == owner ||
			n.Recipient == s.DirectorSession {
			continue
		}
		i := s.invocation(n.Recipient)
		if !s.authorized(i) || i.State != running {
			continue
		}
		if failure := c.noticeInputs(ctx, s, i); failure != nil {
			return c.placementFailure(ctx, s, failure)
		}
		err := c.steps.DeliverChildEnd(
			ctx,
			enginehost.DeliverRequest{
				ID:       i.Id,
				Text:     brief.Notice(s.Design, n),
				PromptID: "delivery-" + i.Id + "-" + n.Id,
			},
		)
		if errors.Is(err, enginehost.ErrSessionBusy) || errors.Is(err, enginehost.ErrStepNotRunning) {
			continue
		}
		if err != nil {
			return fmt.Errorf("deliver notice: %w", err)
		}
		n.DeliveredTo = i.Id
		c.history(s, controllerActor, "", "notice", n.Id, i.Subject)
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	}
	return c.dispatchDirector(ctx, s)
}

func (c *Controller) recoverInvocation(ctx context.Context, s *state, i *v1.Invocation) error {
	row, err := c.executionRow(ctx, s, i)
	if errors.Is(err, store.ErrNoStep) {
		return c.missingStep(ctx, s, i)
	}
	if err != nil {
		return fmt.Errorf("recover execution: %w", err)
	}
	if i.State == queued {
		i.Host = row.Host
		i.Workspace = row.Workspace
		if row.ReadOnly {
			i.Workspace = row.Worktree
		}
	}
	if row.End == "" {
		if i.State == queued {
			s.observeHost(i, row.Host)
			i.State = running
			return c.save(ctx, s)
		}
		return nil
	}

	if failure := s.transfer(s.remote(i) && !row.ReadOnly, func() error {
		return s.recordReturn(ctx, i, row)
	}); failure != nil {
		return c.placementFailure(ctx, s, failure)
	}
	if s.remote(i) || i.State == queued {
		s.observeHost(i, row.Host)
	}
	c.end(ctx, s, i, row)
	c.recoverIdle(s)
	c.clearMaterials(ctx, s, i)
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	return s.transfer(s.remote(i), func() error {
		c.releaseWorkspace(ctx, s, i)
		return nil
	})
}

func (c *Controller) started(ctx context.Context, s *state, i *v1.Invocation, start enginehost.StepStart) error {
	i.State = running
	s.observeHost(i, start.Host)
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

func executionReturn(role string, row store.StepRow) (string, string, error) {
	if role == director {
		return row.Status, row.Result, nil
	}
	status, summary, err := brief.Parse(role, row.Result)
	if err != nil {
		return "", "", fmt.Errorf("read delivery return: %w", err)
	}
	if row.Status == "" || status != row.Status {
		return "", "", errors.New("execution has no matching structured return")
	}
	return status, summary, nil
}

func (s *state) recordReturn(ctx context.Context, i *v1.Invocation, row store.StepRow) error {
	status, summary, err := executionReturn(returnRole(i), row)
	if err != nil {
		i.Fault = capture.Sanitize(row.Reason + " " + err.Error()).Text
	} else {
		i.Status = status
		i.Summary = capture.Summary(summary)
	}
	if row.End != "returned" && row.End != done {
		i.Fault = capture.Sanitize(row.End + " " + row.Reason).Text
	}
	if row.ReadOnly {
		return nil
	}

	paths := row.Owned
	if s.responsible(i) && i.Generation == s.Generation {
		paths = s.returnPaths(i)
	}
	if i.Status == blocked || i.Fault != "" {
		s.recordCheckout(ctx, i)
	}
	rev, e := s.archive(ctx, i, paths)
	if errors.Is(e, errImport) {
		return e
	}
	if e != nil {
		i.Fault = e.Error()
		i.OutsideScope = errors.Is(e, workspace.ErrScope)
	}
	if rev.Commit != "" {
		i.Revision = rev.Commit
		i.Paths = rev.Paths
		quotePaths(i.Paths)
	}
	return nil
}

// An Engineer may amend a rejected commit before a wait or interruption.
// Check an amended history against the agreement and the same ownership.
func (s *state) archive(ctx context.Context, i *v1.Invocation, paths []string) (workspace.Revision, error) {
	a := s.Agreements[i.Generation-1]
	head := ""
	if s.remote(i) {
		var err error
		head, err = s.importHead(ctx, i, a.Repository)
		if err != nil {
			return workspace.Revision{}, fmt.Errorf("%w: %w", errImport, err)
		}
	}
	rev, err := s.archiveAt(ctx, i, a.Repository, i.Base, head, paths)
	if i.Role == engineer && i.Base != a.Base && errors.Is(err, workspace.ErrNotDescendant) {
		rev, err = s.archiveAt(ctx, i, a.Repository, a.Base, head, paths)
	}
	if errors.Is(err, workspace.ErrScope) && i.Role == engineer && s.responsible(i) && i.Generation == s.Generation &&
		s.imported(ctx, i, rev.Commit) {
		return rev, nil
	}
	if err != nil {
		return rev, fmt.Errorf("retain returned work: %w", err)
	}
	return rev, nil
}

// A partially assembled commit can contain authorized inputs before
// submission. Verify only the contributions actually merged so far.
func (s *state) imported(ctx context.Context, i *v1.Invocation, head string) bool {
	a := s.agreement()
	var inputs []workspace.Input
	for _, id := range s.change(i.Subject.Id).Commission.Integrates {
		ch := s.change(id)
		if ch == nil || ch.Generation != s.Generation || ch.Revision == "" {
			continue
		}
		if ok, err := workspace.Contains(ctx, a.Repository, head, ch.Revision); err == nil && ok {
			inputs = append(inputs, workspace.Input{Commit: ch.Revision, Owned: ch.Commission.Owned})
		}
	}
	return len(inputs) > 0 && workspace.VerifyAssembly(ctx, a.Repository, a.Base, head, s.owned(i), inputs) == nil
}

// A handoff takes only committed work. Leave the earlier checkout available for inspection.
func (s *state) recordCheckout(ctx context.Context, i *v1.Invocation) {
	if s.remote(i) {
		return
	}
	if _, dirty, err := workspace.Head(ctx, i.Workspace); err == nil {
		i.Uncommitted = dirty
	}
}

func quotePaths(paths []string) {
	// Git paths are bytes. Quote non-text names only for the record,
	// after the ownership check on the original paths.
	for n, path := range paths {
		if !utf8.ValidString(path) {
			paths[n] = strconv.Quote(path)
		}
	}
}

func (s *state) recordOutcome(i *v1.Invocation) {
	if i.Role == implementer {
		a := s.assignment(i.Subject.Id)
		if a.Execution == i.Id {
			switch i.Status {
			case done:
				a.Outcome = v1.AssignmentOutcome_ASSIGNMENT_OUTCOME_DONE
			case blocked:
				a.Outcome = v1.AssignmentOutcome_ASSIGNMENT_OUTCOME_BLOCKED
			}
			a.Revision = i.Revision
			a.Paths = i.Paths
		}
	}
	if i.Role != reviewer {
		return
	}
	for _, r := range s.Reviews {
		if r.Execution != i.Id {
			continue
		}
		switch i.Status {
		case accepted:
			r.Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
		case changesRequested:
			r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
		case inconclusive:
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
	if prior := s.invocation(ch.Engineer); prior.State == ended && !prior.Stopped {
		s.assign(ch, cause)
	}
}

// routeCorrections honors each explicit routing decision, including when
// the final verdict disagrees. Multiple Findings can belong to one Engineer.
func (s *state) routeCorrections(i *v1.Invocation, k *v1.Candidate) bool {
	routed := false
	for _, f := range s.Findings {
		if f.CorrectionActor != i.Id || f.CorrectionChange == "" ||
			int64(len(f.Dispositions)) > f.DispositionsBeforeCorrection {
			continue
		}
		ch := s.change(f.CorrectionChange)
		s.correctionBase(ch, k)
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

func (c *Controller) drain(ctx context.Context) error {
	c.mu.Lock()
	ids := c.dirty
	c.dirty = nil
	c.mu.Unlock()
	if ids[""] {
		for id := range ids {
			if isPlan(id) {
				c.schedule(ctx, id)
			}
		}
		return c.scan(ctx)
	}
	for id := range ids {
		c.schedule(ctx, id)
	}
	return nil
}

func (s *state) available(ch *v1.Change, i *v1.Invocation) {
	ch.Phase = availablePhase
	if !s.shareContribution(ch) {
		s.direct(i.Id, "ready without Candidate", i.Base)
	}
}

func (s *state) contribution(ch *v1.Change) bool {
	used := false
	for _, w := range s.Waits {
		if w.Satisfied || w.Reason.Change != ch.Commission.Id {
			continue
		}
		if s.offerContribution(ch, w) {
			used = true
		}
	}
	return used
}

// Either side of a dependency can become current last.
func (s *state) offerContribution(ch *v1.Change, w *v1.Dependency) bool {
	revision := s.contributionRevision(ch, w.RequireAcceptance)
	if revision == "" || !pendingWait(w) || !s.currentRecipient(s.invocation(w.Recipient)) {
		return false
	}
	reply := &v1.Signal{Event: w.Reason.Event, Change: ch.Commission.Id, Detail: revision}
	s.Signals = append(s.Signals, reply)
	s.match(w, reply)
	return true
}

// The consultation ID also names its completion event. A result racing
// wait registration remains available to the Reviewer as an inline answer.
func (s *state) advice(i *v1.Invocation, cause string) {
	reply := &v1.Signal{Event: i.Id, Detail: i.Summary}
	if reply.Detail == "" {
		reply.Detail = i.Fault
	}
	s.Signals = append(s.Signals, reply)
	for _, w := range s.Waits {
		if !w.Satisfied && w.Recipient == i.Recipient && w.Reason.Event == i.Id && w.Reason.QuestionId == "" &&
			w.Reason.Change == "" {
			s.match(w, reply)
			return
		}
	}
	s.notify(i.Recipient, i.Id, cause)
}

func (s *state) launchFailed(i *v1.Invocation) {
	switch {
	case i.Role == engineer:
		s.change(i.Subject.Id).Phase = blocked
		s.notify(owner, i.Id, "Engineer launch failed. Inspect the profile and retry this execution.")
	case i.Role == implementer:
		s.inform(s.change(s.assignment(i.Subject.Id).Change), i.Id, "assignment launch failed")
	case i.Consultation != "":
		s.advice(i, "specialist launch failed")
	default:
		s.failedRole(i, launchFailure)
	}
}

func (s *state) failedRole(i *v1.Invocation, cause string) {
	switch i.Role {
	case engineer:
		s.change(i.Subject.Id).Phase = blocked
		s.direct(i.Id, cause, s.agreement().Base)
	case reviewer:
		for _, id := range s.candidate(i.Subject.Id).Submission.Changes {
			s.change(id).Phase = blocked
		}
		s.notify(owner, i.Id, "Review "+cause+"; inspect the failure and retry this execution")
	default:
		s.notify(owner, i.Id, cause)
	}
}

func (s *state) closingDirector(i *v1.Invocation) bool {
	if s.Delivered == nil || i.Role != director {
		return false
	}
	for _, h := range slices.Backward(s.History) {
		if h.Cause == "fulfill" && h.OperationId != "" {
			return h.Actor == i.Id
		}
	}
	return false
}

// Closure is durable before Stop, and so is the withdrawal of a Shipper's
// Release. Recover the same obligation after a restart.
// The Director recording Delivered can finish its turn.
func (c *Controller) executionRow(ctx context.Context, s *state, i *v1.Invocation) (store.StepRow, error) {
	row, err := c.db.Step(ctx, i.Id)
	if err != nil {
		return row, fmt.Errorf("read step: %w", err)
	}
	over := i.ReviewTask != nil && !s.responsible(i) ||
		i.Role == shipper && s.release(i.Subject.Id).GetExecution() != i.Id
	if row.End != "" || !over && (!s.closed() || s.closingDirector(i)) {
		return row, nil
	}
	if err = c.steps.Stop(ctx, i.Id); err != nil {
		return row, fmt.Errorf("stop closed execution: %w", err)
	}
	row, err = c.db.Step(ctx, i.Id)
	if err != nil {
		return row, fmt.Errorf("read stopped step: %w", err)
	}
	return row, nil
}

func (c *Controller) startQueued(ctx context.Context, s *state, i *v1.Invocation) error {
	if i.State == queued && s.authorized(i) {
		unconfigured := i.Role != reviewer && s.Environment != nil && s.Environment.Version == ""
		if !i.Discussion && (unconfigured || projectRole(i) && s.blockedRevision(i.Base)) {
			return nil
		}
		if _, err := c.placementFiles(c.placementHost(s)); err != nil {
			return c.placementFailure(ctx, s, err)
		}
		ok, failure := c.roleReady(ctx, s, i)
		if !ok || failure != nil {
			return failure
		}
		return c.launch(ctx, s, i)
	}
	return nil
}

func (c *Controller) upgrade(ctx context.Context, s *state) error {
	if err := c.restoreDirector(ctx, s); err != nil {
		return err
	}
	if c.retireChecks(s) || c.recoverBinding(s) {
		return c.save(ctx, s)
	}
	if c.steps != nil && s.Generation > 0 && !s.closed() && s.Environment == nil && s.agreement().AuthorizeWork {
		c.discover(ctx, s)
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) missingStep(ctx context.Context, s *state, i *v1.Invocation) error {
	if i.State == queued && s.authorized(i) {
		return c.startQueued(ctx, s, i)
	}
	if t := i.ReviewTask; t != nil && (i.State == running || !s.responsible(i)) {
		i.State, i.Fault = ended, "missing or retired Review step"
		t.Sealed = c.now().UnixMilli()
		return c.save(ctx, s)
	}
	return nil
}

func (c *Controller) launchPrepared(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	start *enginehost.StepStart,
) error {
	var err error
	repo := s.roleRepository(i)
	if start.Host == c.host && start.ReadOnly && i.Role == reviewer {
		dir := c.roleDir(s, i)
		if err = workspace.Checkout(ctx, repo, dir, i.Base); err == nil {
			start.PreparedWorktree = dir
		}
	}
	if start.Host == c.host && !start.ReadOnly {
		start.Workspace = c.roleDir(s, i)
		err = workspace.Checkout(ctx, repo, start.Workspace, i.Base)
	}
	if err == nil && i.ReviewTask != nil {
		err = c.startReview(ctx, s, i, start)
	} else if err == nil {
		start.Prompt = brief.WithProject(s.Design, i, s.currentProjectMandate())
		if i.Role == shipper {
			start.Prompt += c.repositoryBrief(ctx, s)
		}
		_, err = c.steps.Start(ctx, *start)
	}
	return errors.Join(err)
}

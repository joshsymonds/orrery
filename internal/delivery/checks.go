package delivery

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// checkStarted is the History cause of each run of a check, committed before
// the run. A start that no outcome follows was interrupted.
const checkStarted = "mandatory check started"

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

func (c *Controller) commands(ctx context.Context, s *state) error {
	if err := c.advance(ctx, s); err != nil && ctx.Err() == nil {
		c.recoverLater(ctx, s.id, err)
	}
	return nil
}

func (c *Controller) advance(ctx context.Context, s *state) error {
	for _, a := range s.Attempts {
		if a.Ended != 0 && !c.openAccount(a) {
			continue
		}
		if failure := c.advanceAttempt(ctx, s, a); failure != nil {
			return failure
		}
	}
	for _, k := range s.Candidates {
		if k.RunningCheck == "" || s.attempt(k.RunningCheck) != nil {
			continue
		}
		if failure := c.interrupted(ctx, s, k); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) interrupted(ctx context.Context, s *state, k *v1.Candidate) error {
	a := c.newCheck(s, k, k.RunningCheck, k.RetryCheck)
	for _, h := range s.History {
		if h.Cause == checkStarted && h.Detail == a.Id {
			a.Agreement = h.Generation
			break
		}
	}
	if k.StopCheck {
		cancelAttempt(a, stopped)
	}
	r := lostReceipt("No host receipt for pre-upgrade check. Verify termination before a fresh retry.")
	return c.record(ctx, s, a, r)
}

func (c *Controller) dispatch(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	a.Started = c.now().UnixMilli()
	if a.Manifest.TimeoutSeconds != 0 {
		a.Deadline = a.Started + a.Manifest.TimeoutSeconds*time.Second.Milliseconds()
	}
	a.Execution = rand.Text()
	assess(a.Status, running, "dispatch committed", a.Execution, a.Started)
	c.updateBatches(s)
	if failure := c.stage(s, a); failure != nil {
		return failure
	}
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	return c.follow(ctx, s, a)
}

// unsettled reports a run whose host has not verified its cleanup. Its cost and capacity may still be open.
func unsettled(a *v1.CommandAttempt) bool {
	p := a.GetPlacement()
	return a.GetSchedule() != nil && p.GetHost() != "" && p.GetOutcome() == ranHere && !p.GetCleaned()
}

// An execution gets a new ID whenever its order inherits charges. Remember
// only orders with no earlier flight to check. Eviction just rereads the order.
type fixedCharges struct{ starts, cost int64 }

func (c *Controller) settledOrder(a *v1.CommandAttempt) bool {
	if a.Execution == "" {
		return true
	}
	cached, _ := c.settledOrders.Load(a.Execution)
	prior, known := cached.(fixedCharges)
	if !known {
		o, err := readRecord[order](c.spool(a), orderFile)
		if err != nil || len(o.Unconfirmed) != 0 {
			return false
		}
		prior = fixedCharges{starts: o.Prior, cost: o.PriorCost}
		c.settledOrders.Store(a.Execution, prior)
	}
	// A non-bearer still needs to reconcile the fixed charges it inherited.
	p := a.Placement
	return p.Cleaned || p.Launches == prior.starts && p.CostMicros == prior.cost
}

// openAccount reports a run whose final cost the Design does not have yet. A host that was lost may never confirm its
// cleanup, and the Design does not wait for that.
func (c *Controller) openAccount(a *v1.CommandAttempt) bool {
	if a.Schedule == nil || a.Placement == nil {
		return false
	}
	p := a.Placement
	// A Join that has already seen its host knows it was not the bearer.
	// A detached subscriber without a host can still learn that it was.
	if (p.Cleaned || p.Outcome == reusedRun || p.Outcome == joinedRun && p.Host != "") && c.settledOrder(a) {
		return false
	}
	if unsettled(a) {
		f, err := readRecord[flight](c.sourceDir(a), flightFile)
		if err != nil || !f.Closed {
			return true
		}
	}
	// Detach can precede the durable grant record. Even an ended request
	// without a host may be the bearer. A replacement can also owe a late charge.
	shown := proto.CloneOf(a)
	c.showFlight(shown)
	return !proto.Equal(shown, a)
}

func (c *Controller) pendingChecks(s *state) bool {
	return slices.ContainsFunc(
		s.Attempts,
		func(a *v1.CommandAttempt) bool { return a.Ended == 0 || c.openAccount(a) },
	) ||
		slices.ContainsFunc(s.Candidates, func(k *v1.Candidate) bool { return k.RunningCheck != "" })
}

func cancelAttempt(a *v1.CommandAttempt, why string) {
	if a.Cancel == "" {
		a.Cancel = why
		a.Status.Generation++
	}
}

func (s *state) stopCheck(id string) bool {
	if a := s.attempt(id); a != nil && a.Ended == 0 {
		cancelAttempt(a, stopped)
		return true
	}
	for _, k := range s.Candidates {
		if id != "" && k.RunningCheck == id {
			k.StopCheck = true
			return true
		}
	}
	return false
}

func (s *state) recordedArgs(a *v1.CommandAttempt) []string {
	if a.Candidate == "" {
		return a.Manifest.Argv
	}
	if len(a.Manifest.Argv) > 0 {
		return a.Manifest.Argv
	}
	n := checkIndex(a.Id)
	if a.Agreement < 1 || int(a.Agreement) > len(s.Agreements) || n < 0 ||
		n >= len(s.Agreements[a.Agreement-1].Checks) {
		return nil
	}
	return []string{"sh", shellFlags, s.Agreements[a.Agreement-1].Checks[n]}
}

func (c *Controller) record(ctx context.Context, s *state, a *v1.CommandAttempt, r *receipt) error {
	endAttempt(a, r, c.now().UnixMilli())
	if p := s.sessionPlan; p != nil {
		p.Receipt = r
		assess(a.Status, outcome(a, r), r.Limit, a.Id, a.Ended)
		return c.savePlacement(ctx, s)
	}
	sources := c.setupObservations(s, a, r)

	o := c.observation(s, a.Actor, a.Id, a.Manifest.Revision, a.Subject, s.recordedArgs(a), r.Result)
	o.Generation, o.UnixMillis, o.Attempt = a.Agreement, a.Ended, a.Id
	o.Evidence.Observations, o.Evidence.Limitations, o.Evidence.Blueprints = sources, r.Limit, a.Blueprints
	a.Observation = o.Id
	phase := outcome(a, r)
	assess(a.Status, phase, fmt.Sprintf("%s (exit %d) %s", phase, r.Result.ExitCode, r.Limit), o.Id, a.Ended)
	switch {
	case a.Origin == shippingOrigin:
		o.Origin = a.Origin
		c.history(s, controllerActor, "", "shipping check completed", o.Id+" "+r.Limit, a.Subject)
		k := s.candidate(a.Subject.Id)
		if s.current(k) && a.Agreement == s.Generation {
			k.Checks = append(k.Checks, o.Id)
			switch phase {
			case failed:
				ch := s.change(k.Assembler)
				ch.Revision, ch.Candidate = k.Revision, ""
				s.inform(ch, o.Id, "shipping check failed")
			case passed:
				s.offerRelease(k)
			default:
				s.notify(owner, o.Id, "shipping check outcome uncertain")
			}
		}
	case a.Origin == prepareRole:
		c.prepared(s, a, r)
	case a.Origin == hostedOrigin, a.Origin == artifactOrigin:
		o.Origin = a.Origin
		c.history(s, controllerActor, "", a.Origin+" command completed", o.Id+" "+r.Limit, a.Subject)
		if a.Origin == hostedOrigin {
			c.hostedResult(s, a, o)
		}
	case a.Candidate != "":
		c.applyCheck(s, a, o)
	default:
		c.clearMaterials(ctx, s, s.invocation(a.Actor))
		o.Origin = a.Origin
		if a.Origin == installedCapture {
			o.Origin = workspaceCapture
		}
		c.history(s, a.Actor, a.Id, "capture completed", o.Id+" "+r.Limit, a.Subject)
		s.captureCompleted(a)
	}
	c.updateBatches(s)
	return c.save(ctx, s)
}

func outcome(a *v1.CommandAttempt, r *receipt) string {
	switch {
	case a.Cancel != "":
		return a.Cancel
	case r.Result.ExitCode < 0:
		return uncertain
	case r.Result.ExitCode != 0:
		return failed
	default:
		return passed
	}
}

func (c *Controller) applyCheck(s *state, a *v1.CommandAttempt, o *v1.Observation) {
	k := s.candidate(a.Candidate)
	c.history(s, controllerActor, "", "mandatory check", o.Id, a.Subject)
	if k.RunningCheck != a.Id {
		return
	}
	k.RunningCheck, k.RetryCheck, k.StopCheck = "", "", false
	// A late terminal result remains linked to its own historical Candidate.
	if a.Previous != "" {
		n := slices.Index(k.Checks, a.Previous)
		if n < 0 {
			return
		}
		k.Checks[n] = o.Id
	} else {
		k.Checks = append(k.Checks, o.Id)
	}
}

func (c *Controller) advanceAttempt(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	if a.Ended == 0 && a.Cancel == "" && s.obsolete(a) {
		cancelAttempt(a, superseded)
		if err := c.save(ctx, s); err != nil {
			return err
		}
	}
	if a.Schedule != nil {
		return c.placeCapture(ctx, s, a)
	}
	return c.advanceDirect(ctx, s, a)
}

func (c *Controller) advanceDirect(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	switch {
	case a.Started != 0:
		if failure := c.follow(ctx, s, a); failure != nil {
			return failure
		}
	case a.Cancel != "":
		a.Ended = c.now().UnixMilli()
		assess(a.Status, a.Cancel, "withdrawn before dispatch", a.Id, a.Ended)
		c.updateBatches(s)
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	case a.Origin == hostedOrigin && !s.sourcePublished(a):
		// Nothing outside this host has the revision yet. The status says why.
		if why := s.awaitedSource(a); a.Status.GetCondition().GetReason() != why {
			assess(a.Status, pending, why, a.Id, c.now().UnixMilli())
			if failure := c.save(ctx, s); failure != nil {
				return failure
			}
		}
	case a.Candidate == "" && s.Execution == active:
		if failure := c.dispatch(ctx, s, a); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) setupObservations(s *state, a *v1.CommandAttempt, r *receipt) []string {
	sources := make([]string, 0, len(r.Setup))
	for n, setup := range r.Setup {
		id := a.Id + "/setup"
		if n > 0 {
			id += strconv.Itoa(n)
		}
		o := c.observation(s, controllerActor, id, a.Manifest.Revision, a.Subject, setup.Argv, setup.Result)
		o.Generation, o.UnixMillis, o.Attempt = a.Agreement, setup.Ended, a.Id
		sources = append(sources, o.Id)
	}
	return sources
}

func (s *state) obsolete(a *v1.CommandAttempt) bool {
	if a.Origin == shippingOrigin {
		return s.staleShippingCheck(a)
	}
	if a.Origin == hostedOrigin {
		// The result is a fact about published software, even after Delivered.
		// Until then a check waits as long as its Release can, and a check of
		// a revision that the Release no longer publishes is superseded.
		return a.Started == 0 && (s.closed() || a.Manifest.GetRevision() != s.publishedRevision(a.Subject.GetId()))
	}
	if a.Candidate != "" {
		return true
	}
	if s.obsoleteReviewer(s.invocation(a.Actor)) {
		return true
	}
	// A scheduled Started records a grant, possibly before the worker
	// acknowledged anything. Withdraw the obsolete consumer even then.
	return s.closed() || (a.Started == 0 || a.Schedule != nil) && a.Agreement != s.Generation ||
		a.Origin == prepareRole &&
			(s.invocation(a.Actor).State != queued || a.Manifest.Environment != s.Environment.GetVersion())
}

func (s *state) obsoleteReviewer(i *v1.Invocation) bool {
	return i.GetRole() == reviewer && (!projectRole(i) || !s.responsible(i) || i.State == ended)
}

// retireChecks preserves immutable agreements and operation receipts. Started
// commands receive cancellation by execution ID. Retire queued work locally.
func (c *Controller) retireChecks(s *state) bool {
	if s.Execution != active || s.record.GetChecksRetired() || s.closed() || s.Generation == 0 ||
		!slices.ContainsFunc(s.Agreements, func(a *v1.AgreeRequest) bool { return len(a.Checks) > 0 }) {
		return false
	}
	s.record.ChecksRetired = true
	now := c.now().UnixMilli()
	s.retireCheckWork(now)
	s.resumeAfterChecks()
	c.updateBatches(s)
	c.history(
		s,
		"controller",
		"",
		"Candidate commands retired",
		"historical receipts preserved",
		subject(designKind, s.id),
	)
	return true
}

func (s *state) retireCheckWork(now int64) {
	for _, a := range s.Attempts {
		if a.Candidate != "" && a.Started == 0 && a.Ended == 0 {
			a.Ended = now
			assess(a.Status, superseded, "retired before dispatch", a.Id, now)
		}
	}
	for key, id := range s.record.Prerequisites {
		if a := s.attempt(id); a != nil && a.Candidate != "" {
			delete(s.record.Prerequisites, key)
			s.restoreReadiness(now)
		}
	}
	for _, n := range s.Notices {
		if strings.HasPrefix(n.Cause, "mandatory check failed") {
			n.Acknowledged = true
		}
	}
	for _, i := range s.Invocations {
		if i.State == queued && strings.HasPrefix(i.Cause, "mandatory check failed") {
			i.State = retired
		}
	}
}

func (s *state) resumeAfterChecks() {
	for _, k := range s.Candidates {
		if k.RunningCheck == "" || s.attempt(k.RunningCheck).GetEnded() != 0 {
			k.RunningCheck, k.RetryCheck, k.StopCheck = "", "", false
		}
		if !s.current(k) {
			continue
		}
		r := s.lastReview(k)
		if r.GetConclusion() == v1.Conclusion_CONCLUSION_INCONCLUSIVE {
			if i := s.invocation(r.Execution); i.GetState() == ended && !i.Stopped && s.currentRecipient(i) {
				s.resumeAnswered(i)
			}
		}
		if s.reviewAccepted(k) && s.release(k.Submission.Id) == nil &&
			slices.ContainsFunc(k.Submission.Changes, func(id string) bool {
				ch := s.change(id)
				return ch.Phase == reviewing || ch.Phase == blocked
			}) {
			s.offer(k)
		}
	}
}

func endAttempt(a *v1.CommandAttempt, r *receipt, now int64) {
	if r.Manifest != nil {
		a.Manifest = r.Manifest
	}
	a.Ended = r.Ended
	if a.Ended == 0 {
		a.Ended = now
	}
	if a.Cancel != "" {
		r.Result.ExitCode = capture.NoExit
		r.Limit = "Command " + a.Cancel + ". " + r.Limit
	}
}

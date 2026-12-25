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
		slotsFor(commands, n, required, slots, o.Id)
	}
	return slots
}

func (s *state) pendingCheck(k *v1.Candidate) *v1.CommandAttempt {
	for _, a := range s.Attempts {
		if a.Candidate == k.Submission.Id && a.Ended == 0 {
			return a
		}
	}
	return nil
}

func (c *Controller) commands(ctx context.Context, s *state) error {
	if err := c.advance(ctx, s); err != nil && ctx.Err() == nil {
		c.recoverLater(ctx, s.id, err)
	}
	return nil
}

func (c *Controller) advance(ctx context.Context, s *state) error {
	for _, a := range s.Attempts {
		if a.Ended != 0 {
			continue
		}
		if failure := c.advanceAttempt(ctx, s, a); failure != nil {
			return failure
		}
	}
	for _, k := range s.Candidates {
		if failure := c.check(ctx, s, k); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) check(ctx context.Context, s *state, k *v1.Candidate) error {
	if k.RunningCheck != "" {
		if s.attempt(k.RunningCheck) == nil {
			return c.interrupted(ctx, s, k)
		}
		return nil
	}
	if s.closed() || s.Execution != active || !s.current(k) || s.blockedRevision(k.Revision) {
		return nil
	}
	if !slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool {
		if r.Candidate != k.Submission.Id {
			return false
		}
		if r.Stage == "" {
			return s.invocation(r.Execution).GetState() != queued
		}
		return slices.ContainsFunc(
			r.Assignments,
			func(id string) bool { return s.invocation(id).GetReviewTask().GetStarted() != 0 },
		)
	}) {
		return nil
	}
	a := s.pendingCheck(k)
	if a == nil && k.RetryCheck == "" {
		if reused, err := c.reuseChecks(ctx, s, k); err != nil || reused {
			return err
		}
	}
	if a == nil {
		n := slices.Index(s.requiredChecks(k), k.RetryCheck)
		if n < 0 {
			return nil
		}
		id := s.checkID(k, n)
		if k.RetryCheck != "" {
			id += fmt.Sprintf("/r%d", len(s.Attempts)+1)
		}
		a = c.newCheck(s, k, id, k.RetryCheck)
	}
	k.RunningCheck, k.RetryCheck = a.Id, a.Previous
	c.history(s, controllerActor, "", checkStarted, a.Id, a.Subject)
	return c.dispatch(ctx, s, a)
}

func (s *state) checkID(k *v1.Candidate, n int) string {
	id := fmt.Sprintf("check/%s/%d", k.Submission.Id, n)
	if k.Generation != s.Generation {
		id += fmt.Sprintf("/g%d", s.Generation)
	}
	return id
}

// reuseChecks fills the checks a Candidate still owes with results that are
// already known for its exact revision, command and environment. The sources
// of a combination can hold them too. It reports whether it filled any.
func (c *Controller) reuseChecks(ctx context.Context, s *state, k *v1.Candidate) (bool, error) {
	slots := s.requiredChecks(k)
	if !slices.Contains(slots, "") {
		return false, nil
	}
	records := []*state{s}
	if b := s.combination(); b != nil {
		for _, m := range b.Members {
			if m.Revision != k.Revision {
				continue
			}
			source, err := c.load(ctx, m.Design)
			if err != nil {
				return false, err
			}
			records = append(records, source)
		}
	}
	filled := false
	for n, id := range slots {
		if id != "" {
			continue
		}
		for _, from := range records {
			if a, o := from.exact(s, k, n, c.host); o != nil {
				c.reuseCheck(s, k, n, a, o)
				filled = true
				break
			}
		}
	}
	if !filled {
		return false, nil
	}
	c.updateBatches(s)
	return true, c.save(ctx, s)
}

// exact finds the passing result in this record of a check that a Candidate of
// record s owes. The last certain result decides, so a pass that a later run
// contradicted is not used.
func (from *state) exact(s *state, k *v1.Candidate, n int, host string) (*v1.CommandAttempt, *v1.Observation) {
	required := s.agreement().Checks
	for _, a := range slices.Backward(from.Attempts) {
		if a.Candidate == "" || a.Origin != mandatoryOrigin || a.Ended == 0 || a.Cancel != "" || a.Host != host ||
			a.Manifest.GetRevision() != k.Revision || a.Manifest.Environment != s.Environment.GetVersion() {
			continue
		}
		commands := from.Agreements[a.Agreement-1].Checks
		slots := make([]string, len(required))
		if i := checkIndex(a.Id); i >= 0 && i < len(commands) {
			slotsFor(commands, i, required, slots, a.Observation)
		}
		if slots[n] == "" {
			continue
		}
		at := slices.IndexFunc(from.Observations, func(o *v1.Observation) bool { return o.Id == a.Observation })
		if at < 0 || from.Observations[at].GetExitCode() != 0 || from.Observations[at].ExitCode == nil {
			return nil, nil
		}
		return a, from.Observations[at]
	}
	return nil, nil
}

// reuseCheck records a known result for another Candidate, and names the
// Observation it comes from.
func (c *Controller) reuseCheck(s *state, k *v1.Candidate, n int, from *v1.CommandAttempt, known *v1.Observation) {
	a := c.newCheck(s, k, s.checkID(k, n), "")
	a.Started, a.Ended, a.Manifest = from.Started, from.Ended, proto.CloneOf(from.Manifest)
	o := proto.CloneOf(known)
	o.Id, o.Attempt, o.Generation = a.Id, a.Id, a.Agreement
	o.Evidence.Subject = a.Subject
	o.Evidence.Observations = []string{known.Id}
	o.Evidence.Limitations = "Not run again. " + known.Evidence.Subject.GetId() +
		" passed it on the same revision, command and environment."
	s.Observations = append(s.Observations, o)
	a.Observation = o.Id
	assess(a.Status, passed, "reused "+known.Id, o.Id, c.now().UnixMilli())
	k.RunningCheck = a.Id
	c.applyCheck(s, a, o)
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

func (c *Controller) pendingChecks(s *state) bool {
	return slices.ContainsFunc(s.Attempts, func(a *v1.CommandAttempt) bool { return a.Ended == 0 }) ||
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

func (s *state) command(a *v1.CommandAttempt) []string {
	if a.Candidate == "" {
		return a.Manifest.Argv
	}
	return []string{"sh", shellFlags, s.Agreements[a.Agreement-1].Checks[checkIndex(a.Id)]}
}

func (c *Controller) record(ctx context.Context, s *state, a *v1.CommandAttempt, r *receipt) error {
	if r.Missing != "" && a.Candidate != "" && a.Cancel == "" && s.Environment != nil {
		return c.blockCheck(ctx, s, a, r)
	}
	if r.Manifest != nil {
		a.Manifest = r.Manifest
	}
	a.Ended = r.Ended
	if a.Ended == 0 {
		a.Ended = c.now().UnixMilli()
	}
	if a.Cancel != "" {
		r.Result.ExitCode = capture.NoExit
		r.Limit = "Command " + a.Cancel + ". " + r.Limit
	}
	sources := c.setupObservations(s, a, r)

	o := c.observation(s, a.Actor, a.Id, a.Manifest.Revision, a.Subject, s.command(a), r.Result)
	o.Generation, o.UnixMillis, o.Attempt = a.Agreement, a.Ended, a.Id
	o.Evidence.Observations, o.Evidence.Limitations, o.Evidence.Blueprints = sources, r.Limit, a.Blueprints
	a.Observation = o.Id
	phase := outcome(a, r)
	assess(a.Status, phase, fmt.Sprintf("%s (exit %d) %s", phase, r.Result.ExitCode, r.Limit), o.Id, a.Ended)
	switch {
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
		c.clearMaterials(s, s.invocation(a.Actor))
		o.Origin = a.Origin
		if a.Origin == installedCapture {
			o.Origin = workspaceCapture
		}
		c.history(s, a.Actor, a.Id, "capture completed", o.Id+" "+r.Limit, a.Subject)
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
	if a.Cancel == superseded || s.closed() || !s.current(k) || !slices.Contains(s.requiredChecks(k), o.Id) {
		return
	}
	if a.Previous == "" {
		s.checkHandoff(k)
	}
	s.offer(k)
}

func slotsFor(commands []string, n int, required, slots []string, id string) {
	// Map the nth occurrence of a command to the nth required occurrence.
	occurrence := 0
	for _, prior := range commands[:n] {
		if prior == commands[n] {
			occurrence++
		}
	}
	for j, cmd := range required {
		if cmd == commands[n] && occurrence > 0 {
			occurrence--
			continue
		}
		if cmd == commands[n] {
			slots[j] = id
			break
		}
	}
}

func (c *Controller) advanceAttempt(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	if s.obsolete(a) {
		if a.Cancel == "" {
			cancelAttempt(a, superseded)
			if err := c.save(ctx, s); err != nil {
				return err
			}
		}
	}
	switch {
	case a.Started != 0:
		if failure := c.follow(ctx, s, a); failure != nil {
			return failure
		}
	case a.Cancel != "":
		if a.Candidate != "" && a.Previous == "" {
			k := s.candidate(a.Candidate)
			k.RunningCheck = a.Id
			return c.record(ctx, s, a, lostReceipt("Withdrawn before test launch."))
		}
		a.Ended = c.now().UnixMilli()
		assess(a.Status, a.Cancel, "withdrawn before dispatch", a.Id, a.Ended)
		c.updateBatches(s)
		if failure := c.save(ctx, s); failure != nil {
			return failure
		}
	case a.Candidate == "" && s.Execution == active:
		if failure := c.dispatch(ctx, s, a); failure != nil {
			return failure
		}
	}
	return nil
}

// A failed preparation is terminal. The check itself never started. Keep
// the physical receipt under its execution ID and the obligation in place.
func (c *Controller) blockCheck(ctx context.Context, s *state, a *v1.CommandAttempt, r *receipt) error {
	prior := proto.CloneOf(a)
	prior.Id = a.Id + "/prepare/" + a.Execution
	prior.Origin = prepareRole
	prior.Ended = r.Ended
	if r.Manifest != nil {
		prior.Manifest = r.Manifest
	}
	prior.Observation = prior.Id
	assess(prior.Status, failed, r.Missing, prior.Id, r.Ended)
	s.Attempts = append(s.Attempts, prior)
	sub := a.Subject
	for n, setup := range r.Setup {
		o := c.observation(
			s,
			controllerActor,
			fmt.Sprintf("%s/%d", prior.Id, n),
			a.Manifest.Revision,
			sub,
			setup.Argv,
			setup.Result,
		)
		o.Attempt, o.Generation, o.UnixMillis = prior.Id, a.Agreement, setup.Ended
	}
	o := c.observation(s, controllerActor, prior.Id, a.Manifest.Revision, sub, nil, r.Result)
	o.Attempt, o.Generation, o.UnixMillis = prior.Id, a.Agreement, r.Ended
	o.Evidence.Limitations = r.Limit
	c.history(s, controllerActor, "", "preparation failed", prior.Id, sub)
	k := s.candidate(a.Candidate)
	k.RunningCheck, k.RetryCheck = "", ""
	a.Started, a.Execution, a.Deadline = 0, "", 0
	if a.Manifest.Environment == s.Environment.Version {
		assess(a.Status, waiting, r.Missing, prior.Id, c.now().UnixMilli())
		c.holdPreparation(s, prior, r, r.Missing)
	} else {
		a.Manifest.Environment = s.Environment.Version
		a.Status.Generation++
		assess(a.Status, pending, "rebound by owner", prior.Id, c.now().UnixMilli())
	}
	c.updateBatches(s)
	if err := c.save(ctx, s); err != nil {
		return err
	}
	c.teardown(ctx, s, prior)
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
	if a.Origin == hostedOrigin && a.Started != 0 {
		// The result is a fact about published software, even after Delivered.
		return false
	}
	if i := s.invocation(a.Actor); i.GetReviewTask() != nil && (!s.responsible(i) || i.State == ended) {
		return true
	}
	return s.closed() || a.Started == 0 && a.Agreement != s.Generation ||
		a.Origin == prepareRole &&
			(s.invocation(a.Actor).State != queued || a.Manifest.Environment != s.Environment.GetVersion()) ||
		a.Candidate != "" && !s.stillSubmitted(s.candidate(a.Candidate))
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
	slots := s.requiredChecks(k)
	if slices.Contains(slots, "") {
		return
	}
	for _, id := range slots {
		if !s.passed(k, id) && s.retrying(id) == nil {
			s.checkFailed(k, id)
			return
		}
	}
}

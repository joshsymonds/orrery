package delivery

import (
	"context"
	"crypto/rand"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/knowledge"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A Director can observe a Candidate after Review accepts it.
const acceptedCapture = "accepted Candidate"

func (c *Controller) observe(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	a := m.GetCapture()
	if err := s.validateCapture(i, a); err != nil {
		return err
	}
	origin, sub, revision := workspaceCapture, i.Subject, i.Base
	version := s.captureEnvironment(i)
	switch {
	case s.deliveryCapture(i, a):
		origin, version, revision = deliveryOrigin(a), s.Environment.GetVersion(), s.candidate(i.Subject.Id).Revision
	case a.Release != "":
		if !s.canObserveRelease(i, a) {
			return denied("observe a confirmed executable at its destination")
		}
		origin, sub, revision, version = installedCapture, subject(
			releaseKind,
			a.Release,
		), s.publishedRevision(
			a.Release,
		), ""
	case a.Revision != "":
		k, purpose, err := s.captureRevision(i, a)
		if err != nil {
			return err
		}
		origin, revision = purpose, a.Revision
		version = s.Environment.GetVersion()
		if k != nil {
			sub, revision = subject(candidateKind, k.Submission.Id), k.Revision
		}
	}
	host, failure := c.captureHost(s, i, a)
	if failure != nil {
		return failure
	}
	now := c.now().UnixMilli()
	attempt := &v1.CommandAttempt{
		Actor:     i.Id,
		Id:        m.OperationId,
		Agreement: i.Generation,
		Submitted: now,

		Started:    now,
		Host:       host,
		Execution:  rand.Text(),
		Subject:    sub,
		Origin:     origin,
		Blueprints: a.Blueprints,
		Share:      a.Share,
		Manifest: &v1.InputManifest{
			Environment: version,
			Revision:    revision,
			Directory:   ".",
			Argv:        displayArgs(a.Argv),
		},
	}
	if err := c.prepareDelivery(ctx, s, attempt); err != nil {
		return err
	}
	if a.Schedule == nil {
		attempt.Previous = s.verificationRetry(attempt, a.Argv)
	}
	attempt.Status = status(running, "dispatch committed", attempt.Execution, now)
	return c.submitCapture(ctx, s, i, m, out, attempt)
}

func (c *Controller) submitCapture(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
	attempt *v1.CommandAttempt,
) error {
	a := m.GetCapture()
	if a.Schedule != nil {
		if err := c.scheduleCapture(ctx, s, i, attempt, a); err != nil {
			return err
		}
	}
	if a.Share {
		joined, err := s.shared(attempt, a)
		if err != nil {
			return err
		}
		attempt = joined
	}

	if attempt.Id == m.OperationId {
		s.Attempts = append(s.Attempts, attempt)
		if a.Schedule == nil {
			if err := c.stage(s, attempt, a.Argv...); err != nil {
				return err
			}
		}
	}
	s.registerConsumer(m.OperationId, attempt.Id)
	out.Attempt = attempt
	c.history(s, i.Id, m.OperationId, "capture started", captureIntent(a), attempt.Subject)
	return nil
}

func (s *state) registerConsumer(operation, attempt string) {
	if s.record.Consumers == nil {
		s.record.Consumers = map[string]string{}
	}
	s.record.Consumers[operation] = attempt
}

// A synchronous caller is a subscriber. Its disconnect only detaches it.
func (c *Controller) captureAnswer(ctx context.Context, s *state, req *v1.ActRequest, out *v1.ActResponse) error {
	id := s.record.Consumers[req.OperationId]
	a := s.attempt(id)
	if a == nil {
		return stale("capture pending or interrupted; inspect history before choosing a new operation")
	}
	out.Attempt = a
	if req.GetCapture().Async || a.Schedule != nil {
		return nil
	}
	if a.Ended == 0 {
		if failure := c.waitCapture(ctx, s, a, out); failure != nil {
			return failure
		}
		a = out.Attempt
	}
	for _, o := range s.Observations {
		if o.Id != a.Observation {
			continue
		}
		if failure := c.restoreOutput(ctx, s, o); failure != nil {
			return failure
		}
		out.Observation = o
		return captureRefusal(out)
	}
	return stale("capture stopped before execution")
}

// captureRefusal is the answer to a capture that observed no execution. It
// comes from the recorded attempt, so a replay gives the same one.
func captureRefusal(out proto.Message) error {
	response, ok := out.(*v1.ActResponse)
	if !ok || response.Observation == nil {
		return nil
	}
	o := response.Observation
	if o.GetExitCode() != capture.NoExit || o.Evidence.Text != "" {
		return nil
	}
	return invalid(o.Evidence.Limitations)
}

func (c *Controller) observation(
	s *state,
	actor, id, rev string,
	sub *v1.Subject,
	argv []string,
	r capture.Result,
) *v1.Observation {
	o := &v1.Observation{
		Id:         id,
		Actor:      actor,
		Revision:   rev,
		Origin:     workspaceCapture,
		Generation: s.Generation,
		UnixMillis: c.now().UnixMilli(),
		Host:       r.Host,
		Evidence: &v1.Evidence{
			Subject: sub,
			Text:    r.Text,
		},
		ExitCode:  &r.ExitCode,
		Truncated: r.Truncated,
		Redacted:  r.Redacted,
	}
	var previous string
	for _, arg := range argv {
		clean := capture.Argument(previous, arg)
		previous = arg
		o.Truncated = o.Truncated || clean.Truncated
		o.Argv = append(o.Argv, clean.Text)
		o.Redacted = o.Redacted || clean.Redacted
	}
	s.Observations = append(s.Observations, o)
	return o
}

// captureRevision resolves a revision selector and its purpose. A Director
// observes an already accepted Candidate in a fresh checkout.
func (s *state) captureRevision(i *v1.Invocation, a *v1.Capture) (*v1.Candidate, string, error) {
	if i.Role == director {
		k := s.candidate(a.Revision)
		if a.Destination != "" || !s.reviewAccepted(k) {
			return nil, "", denied("set revision to a current accepted Candidate ID")
		}
		if s.Environment.GetVersion() == "" || s.blockedRevision(k.Revision) {
			return nil, "", stale("restore the approved project environment for this Candidate")
		}
		return k, acceptedCapture, nil
	}
	k, err := s.captureCandidate(i, a.Revision)
	if k == nil {
		return nil, baseCapture, err
	}
	return k, candidateCapture, nil
}

func (s *state) canObserveRelease(i *v1.Invocation, a *v1.Capture) bool {
	if i.Role != director || a.Revision != "" || a.Argv[0] != a.Destination {
		return false
	}
	r := s.release(a.Release)
	if r == nil || !slices.Contains(r.Destinations, a.Destination) {
		return false
	}
	for _, effect := range slices.Backward(r.Attempts) {
		if effect.Destination == a.Destination {
			return effect.Confirmed
		}
	}
	return false
}

func captureIntent(a *v1.Capture) string {
	sanitized := proto.CloneOf(a)
	for index, arg := range a.Argv {
		var prior string
		if index > 0 {
			prior = a.Argv[index-1]
		}
		sanitized.Argv[index] = capture.Argument(prior, arg).Text
	}
	return capture.Sanitize(sanitized.String()).Text
}

func (s *state) shared(attempt *v1.CommandAttempt, a *v1.Capture) (*v1.CommandAttempt, error) {
	if a.Share {
		if !s.Environment.GetRecipe().GetShare() || attempt.Origin != baseCapture ||
			!slices.Equal(attempt.Manifest.Argv, a.Argv) {
			return nil, denied("sharing requires approved, unredacted base comparisons")
		}
		for _, other := range s.Attempts {
			if other.Ended == 0 && other.Cancel == "" && other.Share && other.Host == attempt.Host &&
				other.Agreement == attempt.Agreement &&
				proto.Equal(attempt.Manifest, other.Manifest) &&
				proto.Equal(other.Subject, attempt.Subject) &&
				slices.Equal(other.Blueprints, a.Blueprints) {
				attempt = other
				break
			}
		}
	}
	return attempt, nil
}

func (c *Controller) waitCapture(ctx context.Context, s *state, a *v1.CommandAttempt, out *v1.ActResponse) error {
	if err := c.beforeDispatch(ctx, s, a, c.spool(a)); err != nil || a.Ended != 0 {
		return err
	}
	if failure := c.accept(ctx, a); failure != nil {
		return failure
	}
	gate := s.gate
	gate.Unlock()
	result, err := c.watchDesign(ctx, c.spool(a), a.Execution, a.Host, s.id)
	gate.Lock()
	if err != nil {
		return err
	}
	next, err := c.load(ctx, s.id)
	if err != nil {
		return err
	}
	*s = *next
	a = s.attempt(a.Id)
	if a.Ended == 0 {
		if failure := c.record(ctx, s, a, result); failure != nil {
			return failure
		}
		c.teardown(ctx, s, a)
	}
	out.Attempt = a
	return nil
}

func (c *Controller) captureHost(s *state, i *v1.Invocation, a *v1.Capture) (string, error) {
	if a.Release != "" {
		if a.Host != "" && a.Host != c.host {
			return "", denied("installed captures require the confirmed publication host")
		}
		return c.host, nil
	}
	if a.Schedule != nil {
		// A reservation is admitted against the live scheduling grants.
		return "", nil
	}
	return c.commandHost(s, i, a.Host)
}

func (s *state) captureEnvironment(i *v1.Invocation) string {
	if !projectRole(i) {
		return ""
	}
	if i.EnvironmentVersion != "" {
		return i.EnvironmentVersion
	}
	return s.Environment.GetVersion()
}

func (s *state) validateCapture(i *v1.Invocation, a *v1.Capture) error {
	if i.Role == shipper {
		if a.Release != "" || a.Revision != "" || a.Destination != "" || a.Share {
			return invalid("the Release fixes the software and command context")
		}
	}
	if i.Role == director && i.Workspace == "" && a.Revision == "" && a.Release == "" {
		return denied("set revision to a current accepted Candidate ID or select a confirmed Release and destination")
	}
	if a.Readback && i.Role != shipper {
		return denied("readback belongs to the Shipper")
	}
	if staticReviewer(i) {
		return denied("Review is static")
	}

	if err := knowledge.CheckBlueprints(s.Design, i, a.Blueprints); err != nil {
		return invalid(err.Error())
	}
	if len(a.Argv) == 0 {
		return invalid("supply command arguments")
	}
	return nil
}

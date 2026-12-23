package delivery

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (c *Controller) observe(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	a := m.GetCapture()
	if err := knowledge.CheckBlueprints(s.Design, i, a.Blueprints); err != nil {
		return invalid(err.Error())
	}
	if len(a.Argv) == 0 {
		return invalid("supply command arguments")
	}
	dir, origin, sub := i.Workspace, "capture", i.Subject
	switch {
	case a.Release != "":
		if !s.canObserveRelease(i, a.Release, a.Destination, a.Argv[0]) {
			return denied("observe a confirmed executable at its destination")
		}
		sub = subject(releaseKind, a.Release)
	case a.Revision != "":
		if i.Role != engineer || a.Revision != s.agreement().Base {
			return denied("select the agreed base for comparison")
		}
		origin = "retrospective"
		dir = filepath.Join(c.root, "comparison-"+i.Id+"-"+m.OperationId)
	}
	run, err := c.runCapture(ctx, s, i, m, dir)
	if err != nil {
		return err
	}
	obs := c.observation(s, i.Id, m.OperationId, run.revision, sub, a.Argv, run.result)
	obs.Generation = i.Generation
	obs.Evidence.Blueprints = a.Blueprints
	obs.Origin = origin
	limits := capture.Sanitize(strings.Join(run.limits, " "))
	obs.Evidence.Limitations = limits.Text
	obs.Redacted = obs.Redacted || limits.Redacted
	out.Observation = obs
	if captureRefusal(out) != nil {
		c.history(s, i.Id, m.OperationId, "capture failed", limits.Text, i.Subject)
	}
	return nil
}

// captureRun is what one capture attempt established, whether or not its
// command started.
type captureRun struct {
	result   capture.Result
	revision string // empty when the attempt could not identify it
	limits   []string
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
		Origin:     "capture",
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

func (s *state) canObserveRelease(i *v1.Invocation, id, destination, program string) bool {
	r := s.release(id)
	if i.Role != director || r == nil || !slices.Contains(r.Destinations, destination) || program != destination {
		return false
	}
	for _, effect := range slices.Backward(r.Attempts) {
		if effect.Destination == destination {
			return effect.Confirmed
		}
	}
	return false
}

// runCapture reserves the operation before releasing the Design lock. The
// command might have side effects, so a lost reply is never permission to
// run it again. Merge the fact into the latest state even after a pause. A
// caller that has gone cannot take back what its command did, so the outcome
// is recorded without its context.
func (c *Controller) runCapture(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	dir string,
) (captureRun, error) {
	c.history(s, i.Id, m.OperationId, "capture started", captureIntent(m.GetCapture()), i.Subject)
	if err := c.save(ctx, s); err != nil {
		return captureRun{}, err
	}
	gate := s.gate
	gate.Unlock()
	a := m.GetCapture()
	var run captureRun
	switch {
	case a.Release != "":
		run = s.captureRelease(ctx, a)
	case a.Revision != "":
		run = c.captureBase(ctx, s.agreement().Repository, dir, a)
	default:
		run = captureWorkspace(ctx, dir, a.Argv)
		if run.revision != "" {
			if err := workspace.Pin(context.WithoutCancel(ctx), s.agreement().Repository, run.revision); err != nil {
				run.limits = append(run.limits, "Could not retain capture revision: "+err.Error())
			}
		}
	}
	gate.Lock()
	current, err := c.load(context.WithoutCancel(ctx), s.id)
	if err != nil {
		return captureRun{}, err
	}
	*s = *current
	return run, nil
}

func (s *state) captureRelease(ctx context.Context, a *v1.Capture) captureRun {
	target := publication.Target{
		Repository:  s.agreement().Repository,
		Revision:    s.candidate(a.Release).Revision,
		Artifact:    s.Agreements[s.candidate(a.Release).Generation-1].Artifact,
		Destination: a.Destination,
	}
	result, err := target.Capture(ctx, a.Argv)
	switch {
	case err == nil:
		return captureRun{
			result, target.Revision, []string{"Verified installed content before and after execution only."},
		}
	case errors.Is(err, publication.ErrUncertain):
		return captureRun{result, "", []string{
			"Installed identity changed or could not be confirmed after execution. Revision unknown.",
		}}
	default:
		return captureRun{result, "", []string{"Capture failed: " + err.Error()}}
	}
}

// captureBase reconstructs a comparison in a checkout of its own.
func (c *Controller) captureBase(ctx context.Context, repo, dir string, a *v1.Capture) captureRun {
	if err := workspace.Checkout(ctx, repo, dir, a.Revision); err != nil {
		return captureRun{
			capture.Result{ExitCode: capture.NoExit}, a.Revision, []string{"Capture failed: " + err.Error()},
		}
	}
	defer c.cleanup(context.WithoutCancel(ctx), repo, dir)
	return captureWorkspace(ctx, dir, a.Argv)
}

// captureWorkspace runs argv in whatever state the role left dir, and reads
// that state on both sides of the command. A role may experiment. The record
// says when the result is not simply that of the revision it names.
func captureWorkspace(ctx context.Context, dir string, argv []string) captureRun {
	var run captureRun
	rev, dirty, err := workspace.Head(ctx, dir)
	run.revision = rev
	if err != nil {
		run.limits = append(run.limits, "Workspace revision unknown: "+err.Error())
	}
	var runErr error
	run.result, runErr = capture.Run(ctx, dir, argv)
	if runErr != nil {
		run.limits = append(run.limits, "Capture failed: "+runErr.Error())
	}
	if dirty {
		run.limits = append(run.limits, "Workspace had uncommitted changes. Revision identifies HEAD only.")
	}
	if err != nil {
		return run
	}
	after, dirtyAfter, err := workspace.Head(context.WithoutCancel(ctx), dir)
	switch {
	case err != nil:
		run.limits = append(run.limits, "Workspace could not be identified after the command: "+err.Error())
	case after != rev:
		run.limits = append(run.limits, "HEAD moved to "+after+" during the command.")
	}
	if dirtyAfter && !dirty {
		run.limits = append(run.limits, "Workspace had uncommitted changes after the command.")
	}
	return run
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

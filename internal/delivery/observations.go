package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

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
	dir, rev, origin := i.Workspace, i.Base, "capture"
	sub := i.Subject
	var dirty bool
	switch {
	case a.Release != "":
		if !s.canObserveRelease(i, a.Release, a.Destination, a.Argv[0]) {
			return denied("observe a confirmed executable at its destination")
		}
		sub = subject(releaseKind, a.Release)
		rev = s.candidate(a.Release).Revision
	case a.Revision != "":
		if i.Role != engineer || a.Revision != s.agreement().Base {
			return denied("select the agreed base for comparison")
		}
		rev, origin = a.Revision, "retrospective"
		dir = filepath.Join(c.root, "comparison-"+i.Id+"-"+m.OperationId)
		if err := workspace.Checkout(ctx, s.agreement().Repository, dir, rev); err != nil {
			return invalid(err.Error())
		}
		defer c.cleanup(ctx, s.agreement().Repository, dir)
	case i.Role == engineer || i.Role == implementer:
		var err error
		rev, dirty, err = workspace.Head(ctx, dir)
		if err != nil {
			return stale("cannot identify workspace")
		}
	}
	result, err := c.runCapture(ctx, s, i, m, dir)
	uncertain := errors.Is(err, publication.ErrUncertain)
	if uncertain {
		rev = ""
	} else if err != nil {
		return err
	}
	obs := c.observation(s, i.Id, m.OperationId, rev, sub, a.Argv, result)
	obs.Generation = i.Generation
	obs.Evidence.Blueprints = a.Blueprints
	obs.Origin = origin
	obs.Evidence.Limitations = limitations(a.Release, uncertain, dirty)
	out.Observation = obs
	return nil
}
func limitations(release string, uncertain, dirty bool) string {
	switch {
	case uncertain:
		return "Installed identity changed or could not be confirmed after execution. Revision unknown."
	case dirty:
		return "Workspace had uncommitted changes. Revision identifies HEAD only."
	case release != "":
		return "Verified installed content before and after execution only."
	default:
		return ""
	}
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
	return i.Role == director && r != nil && r.Released && slices.Contains(r.Destinations, destination) &&
		program == destination
}

// runCapture reserves the operation before releasing the Design lock. The
// command might have side effects, so a lost reply is never permission to
// run it again. Merge the fact into the latest state even after a pause.
func (c *Controller) runCapture(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	dir string,
) (capture.Result, error) {
	c.history(s, i.Id, m.OperationId, "capture started", "", i.Subject)
	if err := c.save(ctx, s); err != nil {
		return capture.Result{}, err
	}
	gate := s.gate
	gate.Unlock()
	a := m.GetCapture()
	var result capture.Result
	var runErr error
	if a.Release == "" {
		result, runErr = capture.Run(ctx, dir, a.Argv)
	} else {
		target := publication.Target{
			Repository:  s.agreement().Repository,
			Revision:    s.candidate(a.Release).Revision,
			Artifact:    s.agreement().Artifact,
			Destination: a.Destination,
		}
		result, runErr = target.Capture(ctx, a.Argv)
	}
	gate.Lock()
	if runErr != nil && !errors.Is(runErr, publication.ErrUncertain) {
		return capture.Result{}, invalid(runErr.Error())
	}
	current, err := c.load(ctx, s.id)
	if err != nil {
		return capture.Result{}, err
	}
	*s = *current
	if runErr != nil {
		return result, fmt.Errorf("capture Release: %w", runErr)
	}
	return result, nil
}

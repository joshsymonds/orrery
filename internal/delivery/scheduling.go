package delivery

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	// These bounds keep every amount, time and price within the numbers that hold them.
	mostUnits   = 1 << 32
	mostSeconds = int64((math.MaxInt64 - cleanupTime) / time.Second)
	// mostMillis is the end of the year 9999, after which a time has no text form.
	mostMillis = 253_402_300_799_999
	mostFresh  = int64(math.MaxInt64 / time.Second)
)

var externalDigest = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

// checkSchedule refuses a request that could not be carried out exactly.
func checkSchedule(n *v1.Schedule) error {
	switch {
	case n.Cpus < 1 || n.MemoryMib < 1:
		return invalid("schedule needs cpus and memoryMib of at least 1")
	case n.MaxMicros < 0 || n.StorageMib < 0 || n.Seconds < 0 || n.Deadline < 0:
		return invalid("schedule maxMicros, storageMib, seconds and deadline cannot be negative")
	case n.Cpus > mostUnits || n.MemoryMib > mostUnits || n.StorageMib > mostUnits ||
		n.Deadline > mostMillis:
		return invalid("schedule asks for more than any host has or can be paid for")
	case n.Seconds > mostSeconds:
		return invalid("schedule seconds plus cleanup exceeds the supported duration")
	case slices.ContainsFunc(n.External, func(value string) bool { return !externalDigest.MatchString(value) }):
		return invalid("external inputs need sha256: followed by the lowercase content digest")
	case slices.Contains(n.Devices, ""):
		return invalid("name each device the schedule needs")
	case slices.ContainsFunc(n.Edits, func(name string) bool { return !localPath(name) }):
		return invalid("name each edit by its path in the workspace")
	}
	return nil
}

func validateScheduledCapture(i *v1.Invocation, a *v1.CommandAttempt, q *v1.Capture) error {
	n := q.Schedule
	switch {
	case i.ReviewTask != nil || i.Role == reviewer:
		return denied("only synchronous experimental captures are available during Review")
	case q.Release != "" || q.Share || q.Host != "":
		return invalid("schedule separately from installed captures, share and manual host selection")
	case i.Role == shipper && !deliveryAttempt(a):
		return denied("use an unscheduled workspace probe for file rollout")
	case deliveryAttempt(a) && n.Reuse:
		return invalid("live delivery requires fresh execution")
	case isCandidateCapture(a) && n.Reuse:
		return invalid("Candidate verification requires fresh evidence")
	case (q.Revision != "" || deliveryAttempt(a)) && len(n.Edits) > 0:
		return invalid("edits require a workspace")
	}
	return checkSchedule(n)
}

func (c *Controller) scheduleCapture(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	a *v1.CommandAttempt,
	q *v1.Capture,
) error {
	n := q.Schedule
	if err := validateScheduledCapture(i, a, q); err != nil {
		return err
	}
	a.Schedule = n
	a.Manifest.Environment = s.Environment.GetVersion()
	c.newScheduled(s, i, a.Id, a)
	return c.newOrder(s, a, q.Argv, func(pack string) (transport.Source, error) {
		var comparison string
		if n.IncludeBase {
			comparison = s.agreement().Base
		}
		var src transport.Source
		var err error
		if q.Revision != "" || deliveryAttempt(a) {
			src, err = transport.Commit(ctx, s.agreement().Repository, a.Manifest.Revision, comparison, "")
		} else {
			src, err = c.snapshotWorkspace(ctx, i, n, comparison, pack)
		}
		if err != nil {
			return packed(src, err)
		}
		a.Manifest.Revision, a.Manifest.Tree = src.Revision, src.Tree
		a.Placement.Excluded, a.Placement.Comparison = src.Excluded, comparison
		a.Previous = s.verificationRetry(a, q.Argv)
		return src, nil
	})
}

func packed(src transport.Source, err error) (transport.Source, error) {
	switch {
	case errors.Is(err, transport.ErrUndeclared):
		return src, invalid(err.Error() + "; commit it, or name it in schedule edits")
	case errors.Is(err, transport.ErrNonportable), errors.Is(err, transport.ErrInvalid):
		return src, invalid(err.Error())
	case err != nil:
		return src, fmt.Errorf("pack scheduled source: %w", err)
	}
	return src, nil
}

func (c *Controller) newScheduled(s *state, i *v1.Invocation, id string, a *v1.CommandAttempt) {
	now := c.now().UnixMilli()
	a.Id, a.Actor, a.Agreement, a.Submitted = id, i.Id, s.Generation, now
	a.Started, a.Host, a.Placement = 0, "", &v1.ProcessPlacement{}
	a.Status = status(pending, "queued", id, now)
}

func (s *state) scheduledAuthority(i *v1.Invocation, a *v1.CommandAttempt) bool {
	if a == nil || a.Schedule == nil || i.ReviewTask != nil || s.visibleAttempt(i, a.Id) == nil {
		return false
	}
	actor := s.invocation(a.Actor)
	return i.Role == director || a.Actor == i.Id ||
		actor != nil && actor.Role == i.Role && proto.Equal(actor.Subject, i.Subject)
}

func (s *state) fileProbe(a *v1.CommandAttempt) bool {
	return a.Origin == workspaceCapture && s.invocation(a.Actor).GetRole() == shipper
}

// retryAttempt starts an independent run of the same pinned inputs. It is an
// explicit decision, so the actor has already seen the earlier outcome.
func (c *Controller) retryAttempt(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	prior := s.visibleAttempt(i, m.GetRetryAttempt())
	if prior == nil || prior.Schedule == nil || i.ReviewTask != nil || prior.Agreement != s.Generation ||
		!s.scheduledAuthority(i, prior) {
		return denied("choose a scheduled capture within your commission")
	}
	if s.fileProbe(prior) {
		return denied("use an unscheduled workspace probe for file rollout")
	}
	if isCandidateCapture(prior) {
		if _, err := s.captureCandidate(i, prior.Subject.Id); err != nil {
			return err
		}
	}
	if prior.Ended == 0 {
		return stale("the scheduled capture has not ended")
	}
	o, err := readRecord[order](c.spool(prior), orderFile)
	if err != nil {
		return stale("the original request is gone; submit a new scheduled capture")
	}
	// The actor asks for a run, not for a result that is already known.
	fresh := proto.CloneOf(prior.Schedule)
	fresh.Reuse = false
	next := &v1.CommandAttempt{
		Origin: prior.Origin, Previous: prior.Id,
		Execution:  prior.Execution,
		Schedule:   fresh,
		Subject:    prior.Subject,
		Blueprints: prior.Blueprints,
		Manifest: &v1.InputManifest{
			Revision:       prior.Manifest.Revision,
			Tree:           o.Source.Tree,
			Directory:      prior.Manifest.Directory,
			Argv:           displayArgs(o.Argv),
			Environment:    s.Environment.GetVersion(),
			TimeoutSeconds: prior.Manifest.TimeoutSeconds,
		},
	}
	c.newScheduled(s, i, m.OperationId, next)
	if failure := c.prepareDelivery(ctx, s, next); failure != nil {
		return failure
	}
	if retryErr := c.retrySource(ctx, prior, o); retryErr != nil {
		return retryErr
	}
	o.Attempt, o.Prior, o.PriorCost, o.Round = next.Id, 0, 0, 0
	if failure := c.copyOrder(ctx, s, next, o); failure != nil {
		return failure
	}
	s.Attempts = append(s.Attempts, next)
	s.registerConsumer(m.OperationId, next.Id)
	out.Attempt = next
	return nil
}

func (c *Controller) retrySource(ctx context.Context, prior *v1.CommandAttempt, o *order) error {
	if isCandidateCapture(prior) && verificationFailure(prior) {
		o.Request.Hosts = []string{prior.Host}
	}
	if exists(c.spool(prior), packFile) {
		return nil
	}
	if len(o.Source.Edits) > 0 {
		return stale("the edits of the original request are gone; submit a new scheduled capture")
	}
	if o.Remote {
		src, err := transport.Commit(ctx, o.Repository, o.Source.Revision, o.Source.Comparison, "")
		if err != nil || src.Tree != o.Source.Tree {
			return stale("the remote source is no longer available; submit a new scheduled capture")
		}
	}
	return nil
}

// checkPolicy validates what a project allows. It names hosts before they are
// enrolled, since neither step implies the other.
func checkPolicy(p *v1.SchedulingPolicy) error {
	if p == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, grant := range p.Hosts {
		if !validID(grant.Host) || seen[grant.Host] {
			return errors.New("scheduling policy needs distinct host names")
		}
		seen[grant.Host] = true
	}
	seen = map[string]bool{}
	for _, command := range p.Reusable {
		key := digestOf(command.Argv)
		if seen[key] {
			return errors.New("duplicate reusable command")
		}
		seen[key] = true
		if len(command.Argv) == 0 || command.FreshSeconds < 0 || command.FreshSeconds > mostFresh {
			return errors.New("a reusable command needs arguments, a valid freshness bound")
		}
	}
	return checkOutputs(p)
}
func checkOutputs(p *v1.SchedulingPolicy) error {
	seen := map[string]bool{}
	for _, command := range p.Outputs {
		key := digestOf(command.Argv)
		if seen[key] {
			return errors.New("duplicate command output declaration")
		}
		seen[key] = true
		if len(command.Argv) == 0 ||
			slices.ContainsFunc(command.Paths, func(name string) bool { return !localPath(name) }) {
			return errors.New("declare local output paths for a command")
		}
		if err := distinctOutputs(command.Paths); err != nil {
			return err
		}
	}
	if p.GetBudgetMicros() < 0 {
		return errors.New("scheduling budget cannot be negative")
	}
	return nil
}

// distinctOutputs refuses outputs of which one is another or lies within it. Neither could be kept beside the other.
func distinctOutputs(outputs []string) error {
	paths := make(map[string]bool, len(outputs))
	for _, name := range outputs {
		if paths[name] {
			return fmt.Errorf("duplicate output %s", name)
		}
		paths[name] = true
	}
	for _, name := range outputs {
		for i, ch := range name {
			if ch == '/' && paths[name[:i]] {
				return fmt.Errorf("a command cannot declare output %s together with %s", name[:i], name)
			}
		}
	}
	return nil
}

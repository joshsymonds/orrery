package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

func normalizeCommand(q *v1.RunCommandRequest) error {
	if q.OperationId == "" || q.Cancel && len(q.Argv) > 0 || len(q.Argv) > 0 && q.Argv[0] == "" {
		return invalid("supply a command ID and one operation")
	}
	if len(q.Argv) == 0 && (q.Schedule != nil || q.Host != "" || q.Directory != "") {
		return invalid("retrieve a command by ID without new placement options")
	}
	if q.OwnerInstruction != "" && q.Schedule == nil {
		return invalid("ownerInstruction is only for ordinary scheduled submissions")
	}
	if q.Reuse {
		if q.Schedule == nil {
			return invalid("reuse requires a schedule with cpus and memoryMib")
		}
		q.Schedule.Reuse = true
		q.Reuse = false
	}
	return nil
}

// A session persists one consumer in the command spool. The physical run
// has its own ID and can outlive this consumer when another session joins.
const planFile = "scheduled"

type sessionPlan struct {
	Notify      bool
	Request     *v1.RunCommandRequest
	Source      string
	Directory   string
	Environment *v1.ProjectEnvironment
	Attempt     *v1.CommandAttempt
	Receipt     *receipt
}

// @ cannot occur in a Design ID. Keep this namespace out of Delivery storage.
func isPlan(id string) bool { return strings.HasPrefix(id, "@run-") }

func (c *Controller) planDir(id string) string {
	return filepath.Join(c.root, "commands", strings.TrimPrefix(id, "@"))
}

// Project the bits of a placement owner the fleet needs, without creating a Design.
func (p *sessionPlan) owner(id string) *state {
	a := p.Attempt
	return &state{id: id, sessionPlan: p, Design: &v1.Design{
		Execution: active, Environment: p.Environment, Attempts: []*v1.CommandAttempt{a},
		Invocations: []*v1.Invocation{{Id: a.Actor, Host: p.Source, Workspace: p.Directory}},
		Agreements:  []*v1.AgreeRequest{{Repository: p.Directory}},
	}}
}

func (c *Controller) placementOwner(ctx context.Context, id string) (*state, error) {
	if !isPlan(id) {
		return c.snapshot(ctx, id)
	}
	p, err := readRecord[sessionPlan](c.planDir(id), planFile)
	if err != nil {
		return nil, err
	}
	if p.Environment.GetCheckoutId() != "" {
		if failure := c.resumeSource(ctx, sourceKey(p.Environment)); failure != nil {
			return nil, failure
		}
	}
	return p.owner(id), nil
}

func (c *Controller) savePlacement(ctx context.Context, s *state) error {
	if s.sessionPlan == nil {
		return c.save(ctx, s)
	}
	if err := persist(filepath.Join(c.planDir(s.id), planFile), s.sessionPlan); err != nil {
		return err
	}
	s.version++
	if s.sessionPlan.Attempt.Ended == 0 {
		c.wakeDesign(s.id)
	}
	close(s.gate.changed)
	s.gate.changed = make(chan struct{})
	return nil
}

// Keep the owner's words in the conversation. Only equality matters on retry.
func sessionRequest(q *v1.RunCommandRequest) *v1.RunCommandRequest {
	request := proto.CloneOf(q)
	request.Await = false
	if q.OwnerInstruction != "" {
		request.OwnerInstruction = digestOf(q.OwnerInstruction)
	}
	return request
}

func (c *Controller) planSession(
	ctx context.Context,
	id, actor, source, dir string,
	q *v1.RunCommandRequest,
) (*state, error) {
	spool := c.planDir(id)
	if exists(spool, "request") {
		return nil, invalid("command ID already used with different input")
	}
	if q.Schedule.IncludeBase {
		return nil, invalid("includeBase needs an agreed Design base")
	}
	if !filepath.IsAbs(dir) {
		return nil, invalid("select the project workspace")
	}
	original := sessionRequest(q)
	q = proto.CloneOf(q)
	if !projectDefaults(q.Schedule) {
		if err := checkSchedule(q.Schedule); err != nil {
			return nil, err
		}
	}
	// Resolve defaults and authority before allocating a spool, pinning a
	// commit or requesting a remote pack. Bind capture to that same checkout.
	env, project, err := c.sessionProject(ctx, actor, source, dir, q)
	if err != nil {
		return nil, err
	}
	if failure := checkSchedule(q.Schedule); failure != nil {
		return nil, failure
	}
	a := &v1.CommandAttempt{Origin: workspaceCapture, Actor: actor, Schedule: q.Schedule, Manifest: &v1.InputManifest{
		Directory: ".", Argv: displayArgs(q.Argv),
	}}
	plan := &sessionPlan{Request: original, Attempt: a, Source: source, Directory: dir}
	plan.Notify = needsCommandWake(actor, q)
	s := plan.owner(id)
	i := s.Invocations[0]
	c.newScheduled(s, i, "command", a)
	if failure := holder.PrepareDir(spool); failure != nil {
		return nil, fmt.Errorf("prepare scheduled command: %w", failure)
	}
	err = c.newOrder(s, a, q.Host, q.Argv, func(pack string) (transport.Source, error) {
		var checkout *wire.CheckoutIdentity
		src, failure := c.snapshotCheckout(ctx, i, q.Schedule, "", pack, &checkout)
		if failure != nil {
			return packed(src, failure)
		}
		if !proto.Equal(project.Checkout, checkout) || project.Revision != "" && project.Revision != src.Revision {
			return src, stale("project revision or checkout changed during snapshot")
		}
		plan.Environment, s.Environment, a.Manifest.Environment = env, env, env.Version
		a.Manifest.Revision, a.Manifest.Tree = src.Revision, src.Tree
		a.Placement.Excluded = src.Excluded
		return src, nil
	})
	if err != nil {
		return nil, err
	}
	if failure := c.commitSession(ctx, s, project); failure != nil {
		return nil, failure
	}
	return s, nil
}

// Scheduling an ordinary command must never export Delivery's private bindings.
func (c *Controller) publicCommandProfile(p *profile) (*v1.ProjectEnvironment, error) {
	if len(p.Values)+len(p.Files) == 0 {
		return p.Public, nil
	}
	p.Values, p.Files = nil, nil
	p.Public.Version = "public-" + p.Public.Version
	if err := persist(profilePath(c.root, p.Public.Version), p); err != nil {
		return nil, err
	}
	return p.Public, nil
}

func (c *Controller) scheduleSession(
	ctx context.Context,
	key, actor, source, dir string,
	q *v1.RunCommandRequest,
) (*v1.RunCommandResponse, error) {
	id := "@" + key
	g := c.gate(key)
	g.Lock()
	defer g.Unlock()
	var s *state
	var err error
	if exists(c.planDir(id), planFile) {
		s, err = c.placementOwner(ctx, id)
	} else {
		s, err = c.planSession(ctx, id, actor, source, dir, q)
	}
	if err != nil {
		return nil, err
	}
	s.gate = g
	p := s.sessionPlan
	if p.Attempt.Actor != actor || p.Request.OperationId != q.OperationId {
		return nil, denied("use the submitting session")
	}
	if len(q.Argv) > 0 {
		if !proto.Equal(p.Request, sessionRequest(q)) {
			return nil, invalid("command ID already used with different input")
		}
	}
	if q.Cancel && p.Attempt.Ended == 0 {
		cancelAttempt(p.Attempt, stopped)
		if failure := c.savePlacement(ctx, s); failure != nil {
			return nil, failure
		}
	}
	if failure := c.advancePlan(ctx, s); failure != nil {
		return nil, failure
	}
	if !q.Await {
		return p.view(), nil
	}
	return c.awaitPlan(ctx, s)
}

// awaitPlan sleeps on committed changes and returns with the gate held.
func (c *Controller) awaitPlan(ctx context.Context, s *state) (*v1.RunCommandResponse, error) {
	g, p := s.gate, s.sessionPlan
	var err error
	for inProgress(p.Attempt.Status) {
		changed := g.changed
		g.Unlock()
		select {
		case <-ctx.Done():
			g.Lock()
			return nil, errors.Join(ctx.Err())
		case <-changed:
		}
		g.Lock()
		p, err = readRecord[sessionPlan](c.planDir(s.id), planFile)
		if err != nil {
			return nil, err
		}
	}
	return p.view(), nil
}

func (p *sessionPlan) view() *v1.RunCommandResponse {
	a := p.Attempt
	out := &v1.RunCommandResponse{
		OperationId: p.Request.OperationId,
		Host:        a.Host,
		Execution:   a.Execution,
		Placement:   a.Placement,
		Phase:       a.Status.Phase,
	}
	if r := p.Receipt; r != nil {
		out.Output, out.Truncated, out.Redacted = r.Result.Text, r.Result.Truncated, r.Result.Redacted
		out.ExitCode, out.Limitation = &r.Result.ExitCode, r.Limit
	}
	return out
}

func (c *Controller) advancePlan(ctx context.Context, s *state) error {
	p := s.sessionPlan
	a := p.Attempt
	key := strings.TrimPrefix(s.id, "@")
	if err := c.trackCommand(ctx, key, a.Actor, p.Request.OperationId, p.Notify, true); err != nil {
		return err
	}
	if err := c.placeCapture(ctx, s, a); err != nil {
		return err
	}
	if a.Ended != 0 {
		return c.settleCommand(key, a.Actor)
	}
	return nil
}

func (c *Controller) resumePlan(ctx context.Context, id string) error {
	g := c.gate(strings.TrimPrefix(id, "@"))
	g.Lock()
	defer g.Unlock()
	s, err := c.placementOwner(ctx, id)
	if err != nil {
		return err
	}
	s.gate = g
	return c.advancePlan(ctx, s)
}

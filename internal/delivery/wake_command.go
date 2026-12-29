package delivery

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// WakeCommandScope reports whether a registered operation depends on Director
// authority. The link survives pause and restart. It grants no access to a
// result, even one already cached by an aggregate wait.
func (c *Controller) WakeCommandScope(ctx context.Context, actor, operation string) (bool, error) {
	j, _, err := c.wakeCommand(ctx, actor, operation)
	return j != nil && j.directorLink(actor, operation), err
}

// WakeCommandResult reads phase and finish time from the same committed
// consumer. A reused result counts when this caller received it. An absent
// or unverifiable end time stays unknown across retries. FailedPrecondition
// holds a registered wait until the Design changes. PermissionDenied retires it.
func (c *Controller) WakeCommandResult(ctx context.Context, actor, operation string) (string, time.Time, error) {
	j, plan, err := c.wakeCommand(ctx, actor, operation)
	if err != nil {
		return "", time.Time{}, err
	}
	if plan != nil {
		return plan.wakePhase(), commandEnded(plan.Attempt.Ended), nil
	}
	if j.directorLink(actor, operation) {
		return c.directorCommandResult(ctx, j, actor, operation)
	}
	id := j.Attempt.Execution
	out, ended, err := commandViewResult(c.planDir(id), id, operation, j.Attempt.Host)
	if err != nil {
		return "", time.Time{}, err
	}
	if out.Phase == canceling {
		return running, time.Time{}, nil
	}
	return out.Phase, ended, nil
}

// Resolve exactly one session-owned request or scheduled plan.
func (c *Controller) wakeCommand(ctx context.Context, actor, operation string) (*job, *sessionPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("lookup session command: %w", err)
	}
	if actor == "" || operation == "" || protocol.DeliverySession(actor) {
		return nil, nil, invalid("supply a session command")
	}
	id := sessionCommandID(actor, operation)
	dir := c.planDir(id)
	if exists(dir, planFile) {
		p, err := readRecord[sessionPlan](dir, planFile)
		if err != nil {
			return nil, nil, err
		}
		if p.Attempt.GetActor() != actor || p.Request.GetOperationId() != operation {
			return nil, nil, denied("use the submitting session")
		}
		return nil, p, nil
	}
	j, err := readRecord[job](dir, "request")
	if err != nil {
		return nil, nil, err
	}
	if !j.sessionCommand(actor, operation, id) && !j.directorLink(actor, operation) {
		return nil, nil, denied("use the submitting session")
	}
	return j, nil, nil
}

func commandEnded(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis)
}

// NewWakeCommandCache returns a pass factory for one serialized Goals
// scheduler. Only live Director links survive to the next pass. Never use
// this reader for inspection, registration or disclosure.
func (c *Controller) NewWakeCommandCache() func() enginehost.WakeCommandRead {
	var previous map[string]wakeCommandState
	return func() enginehost.WakeCommandRead {
		pass := &commandPass{
			controller: c, previous: previous,
			current: make(map[string]wakeCommandState),
			designs: make(map[string]*state),
		}
		previous = pass.current
		return pass.read
	}
}

type wakeCommandState struct {
	design  string
	version int64
	phase   string
	ended   time.Time
	err     error
}

type commandPass struct {
	controller        *Controller
	previous, current map[string]wakeCommandState
	designs           map[string]*state
	versions          map[string]int64
}

// Version checks cover pauses, transfers and closure as well as completion.
// A shared snapshot is private to this pass. Only small per-command results
// are retained, never the protobuf or a transient read error.
func (p *commandPass) read(ctx context.Context, actor, operation string) (string, time.Time, error) {
	key := sessionCommandID(actor, operation)
	if r, ok := p.current[key]; ok {
		return r.phase, r.ended, r.err
	}
	if r, ok := p.previous[key]; ok {
		version, err := p.version(ctx, r.design)
		if err != nil {
			return "", time.Time{}, err
		}
		if version != 0 && r.version == version {
			p.current[key] = r
			return r.phase, r.ended, r.err
		}
	}
	j, _, err := p.controller.wakeCommand(ctx, actor, operation)
	if err != nil {
		return "", time.Time{}, err
	}
	if j == nil || !j.directorLink(actor, operation) {
		return "", time.Time{}, denied("use the registered Director command")
	}
	s := p.designs[j.Design]
	if s == nil {
		s, err = p.controller.snapshot(ctx, j.Design)
		if err != nil {
			return "", time.Time{}, err
		}
		p.designs[j.Design] = s
	}
	phase, ended, err := s.directorCommandResult(j, actor, operation)
	if err == nil || connect.CodeOf(err) == connect.CodeFailedPrecondition {
		p.current[key] = wakeCommandState{j.Design, s.version, phase, ended, err}
	}
	return phase, ended, err
}

func (p *commandPass) version(ctx context.Context, design string) (int64, error) {
	if s := p.designs[design]; s != nil {
		return s.version, nil
	}
	if p.versions == nil {
		rows, err := p.controller.db.ServiceSources(ctx)
		if err != nil {
			return 0, fmt.Errorf("read Design versions: %w", err)
		}
		p.versions = make(map[string]int64, len(rows))
		for _, row := range rows {
			p.versions[row.ID] = row.Version
		}
	}
	return p.versions[design], nil
}

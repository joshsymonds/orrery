package delivery

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// A conversational Director can submit both ordinary and Design commands.
// Reserve the session operation ID in the same spool for either kind. This
// request records only the link and the initial subscription. Only the
// Design can authorize, dispatch, cancel or supply the command's result.
const directorCommand = "Director command"

func (c *Controller) submitDirectorCommand(
	ctx context.Context, actor string, r *connect.Request[v1.RunCommandRequest],
) error {
	q := r.Msg
	if q.Directory != "" {
		return invalid("omit directory; the commission selects the working directory")
	}
	if err := c.authorizeRole(ctx, r.Header(), actor); err != nil {
		return err
	}
	id := sessionCommandID(actor, q.OperationId)
	if !validID(q.DesignId) || !validID(q.OperationId) || q.DesignId == id {
		return invalid("supply stable Design and operation identifiers")
	}
	g := c.gate(id)
	g.Lock()
	defer g.Unlock()
	j, err := c.directorRequest(ctx, c.planDir(id), actor, q)
	if err != nil {
		return err
	}

	// Act commits before Inspect waits. The link must survive a lost
	// response from either, including cancellation of the submitting RPC.
	act := connect.NewRequest(commissionedAction(q, actor))
	maps.Copy(act.Header(), r.Header())
	_, err = c.Act(ctx, act)
	c.liveCommands.Store(id, false)
	defer c.wakeCommands()
	if err != nil {
		s, failure := c.snapshot(context.WithoutCancel(ctx), j.Design)
		if failure != nil {
			return errors.Join(err, failure)
		}
		if j.directorAttempt(s) == nil {
			c.liveCommands.Delete(id)
			return errors.Join(err, drop(c.planDir(id), "request"))
		}
		return err
	}
	return c.trackCommand(ctx, id, actor, q.OperationId, j.Notify, false)
}

func (c *Controller) directorRequest(
	ctx context.Context, dir, actor string, q *v1.RunCommandRequest,
) (*job, error) {
	const conflict = "command ID already used with different input"
	if exists(dir, planFile) {
		return nil, invalid(conflict)
	}
	if exists(dir, "request") {
		j, err := readRecord[job](dir, "request")
		if err != nil {
			return nil, err
		}
		if !j.directorLink(actor, q.OperationId) || j.Design != q.DesignId || j.Attempt.Agreement != q.Generation {
			return nil, invalid(conflict)
		}
		return j, nil
	}
	s, err := c.snapshot(ctx, q.DesignId)
	if err != nil {
		return nil, err
	}
	if s.DirectorSession != actor || !s.canWakeDirector() || s.Generation != q.Generation {
		return nil, denied("use the active Director conversation and generation")
	}
	// A repeat of a legacy submission must not create a new obligation.
	j := &job{
		Design: q.DesignId, Notify: !q.Await && s.record.Consumers[q.OperationId] == "",
		Attempt: &v1.CommandAttempt{Origin: directorCommand, Actor: actor, Id: q.OperationId, Agreement: q.Generation},
	}
	if err = holder.PrepareDir(dir); err != nil {
		return nil, fmt.Errorf("prepare Director command: %w", err)
	}
	return j, persist(filepath.Join(dir, "request"), j)
}

// A queued cancellation can finish without an Observation. Subscribe to
// committed Design changes until this consumer ends, including on restart.
// A crash before Act committed does not authorize recovery to run a command.
func (c *Controller) followDirectorCommand(ctx context.Context, id string, j *job) error {
	g := c.gate(id)
	d := c.gate(j.Design)
	for {
		d.Lock()
		changed := d.changed
		d.Unlock()
		g.Lock()
		done, err := c.checkDirectorCommand(ctx, id, j)
		g.Unlock()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err())
		case <-changed:
		}
	}
}

func (c *Controller) checkDirectorCommand(ctx context.Context, id string, j *job) (bool, error) {
	s, err := c.snapshot(ctx, j.Design)
	if err != nil {
		return false, err
	}
	a := j.directorAttempt(s)
	if a == nil {
		// A rejected submission may have released this ID while recovery
		// waited for the gate. Never remove a subsequent request.
		dir := c.planDir(id)
		current, failure := readRecord[job](dir, "request")
		if failure != nil || !current.directorLink(j.Attempt.Actor, j.Attempt.Id) || current.Design != j.Design {
			return true, failure
		}
		c.liveCommands.Delete(id)
		return true, drop(dir, "request")
	}
	if s.DirectorSession != a.Actor || s.closed() || s.Generation != a.Agreement {
		return true, c.settleCommand(id, "")
	}
	if failure := c.trackCommand(ctx, id, a.Actor, j.Attempt.Id, j.Notify, false); failure != nil {
		return false, failure
	}
	if a.Ended == 0 {
		return false, nil
	}
	return true, c.settleCommand(id, a.Actor)
}

func (j *job) directorLink(actor, op string) bool {
	return j.Attempt.GetOrigin() == directorCommand && j.Attempt.Actor == actor && j.Attempt.Id == op
}

func (j *job) directorAttempt(s *state) *v1.CommandAttempt {
	a := s.attempt(s.record.Consumers[j.Attempt.Id])
	if a == nil || a.Actor != j.Attempt.Actor || a.Agreement != j.Attempt.Agreement {
		return nil
	}
	return a
}

func (c *Controller) directorCommandResult(
	ctx context.Context, j *job, actor, op string,
) (string, time.Time, error) {
	s, err := c.snapshot(ctx, j.Design)
	if err != nil {
		return "", time.Time{}, err
	}
	if s.DirectorSession != actor || s.Generation != j.Attempt.Agreement || j.directorAttempt(s) == nil ||
		!s.canWakeDirector() && !s.directorWakePaused() {
		return "", time.Time{}, denied("use the active Director conversation")
	}
	a := s.visibleAttempt(s.invocation(actor), op)
	if a == nil {
		return "", time.Time{}, denied("select an accessible attempt")
	}
	if s.Execution == paused {
		return "", time.Time{}, stale("Design paused")
	}
	p := sessionPlan{Attempt: a}
	return p.wakePhase(), commandEnded(a.Ended), nil
}

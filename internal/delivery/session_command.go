package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// RunCommand scopes operation IDs and all subsequent reads to the authenticated
// session. A move can change its current directory but never a submitted job.
func (c *Controller) RunCommand(
	ctx context.Context,
	r *connect.Request[v1.RunCommandRequest],
) (*connect.Response[v1.RunCommandResponse], error) {
	actor := r.Header().Get(protocol.HeaderSession)
	if protocol.DeliverySession(actor) || r.Msg.DesignId != "" {
		return c.runCommissioned(ctx, r, actor)
	}
	// A command_end names only the caller's operation. Resolve a bare read
	// through Inspect, which rechecks current authority. Mutations still
	// require explicit Design and generation.
	if actor != "" && bareCommandRead(r.Msg) {
		dir := c.planDir(sessionCommandID(actor, r.Msg.OperationId))
		j, err := readRecord[job](dir, "request")
		if err == nil && j.directorLink(actor, r.Msg.OperationId) {
			return c.readDirectorCommand(ctx, r, j.Design, j.Attempt.Agreement)
		}
	}
	source, dir, err := c.commandSource(ctx, r, actor)
	if err != nil {
		return nil, err
	}
	out, err := c.runCommand(ctx, actor, source, dir, r.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

func bareCommandRead(q *v1.RunCommandRequest) bool {
	return q.OperationId != "" && proto.Equal(q, &v1.RunCommandRequest{OperationId: q.OperationId, Await: q.Await})
}

func (c *Controller) runCommissioned(
	ctx context.Context, r *connect.Request[v1.RunCommandRequest], actor string,
) (*connect.Response[v1.RunCommandResponse], error) {
	if err := normalizeCommand(r.Msg); err != nil {
		return nil, err
	}
	if r.Msg.OwnerInstruction != "" {
		return nil, invalid("project setup is only for ordinary conversations")
	}
	if actor == "" || protocol.DeliverySession(actor) || len(r.Msg.Argv) == 0 {
		return c.commissionedCommand(ctx, r)
	}
	if err := c.submitDirectorCommand(ctx, actor, r); err != nil {
		return nil, err
	}
	return c.readDirectorCommand(ctx, r, r.Msg.DesignId, r.Msg.Generation)
}

func (c *Controller) readDirectorCommand(
	ctx context.Context, r *connect.Request[v1.RunCommandRequest], design string, generation int64,
) (*connect.Response[v1.RunCommandResponse], error) {
	read := connect.NewRequest(&v1.RunCommandRequest{
		DesignId: design, Generation: generation, OperationId: r.Msg.OperationId, Await: r.Msg.Await,
	})
	maps.Copy(read.Header(), r.Header())
	return c.commissionedCommand(ctx, read)
}

func (c *Controller) runCommand(
	ctx context.Context,
	actor, source, dir string,
	q *v1.RunCommandRequest,
) (*v1.RunCommandResponse, error) {
	if err := normalizeCommand(q); err != nil {
		return nil, err
	}
	if q.Generation != 0 || q.Revision != "" || len(q.Blueprints) > 0 || q.Release != "" || q.Destination != "" ||
		q.Readback {
		return nil, invalid("supply the Design for a commissioned command")
	}
	id := sessionCommandID(actor, q.OperationId)
	gate := c.gate(id)
	gate.Lock()
	if q.Schedule != nil || exists(filepath.Join(c.root, "commands", id), planFile) {
		gate.Unlock()
		return c.scheduleSession(ctx, id, actor, source, dir, q)
	}
	j, err := c.commandRequest(actor, source, dir, id, q)
	if err == nil {
		err = c.trackCommand(ctx, id, actor, q.OperationId, j.Notify, false)
	}
	gate.Unlock()
	if err != nil {
		return nil, err
	}
	spool := j.spool()
	if !exists(spool, "receipt") {
		if failure := c.driveCommand(ctx, spool, id, q); failure != nil {
			return nil, failure
		}
	}
	return commandView(spool, id, q.OperationId, j.Attempt.Host)
}

func (c *Controller) driveCommand(ctx context.Context, spool, id string, q *v1.RunCommandRequest) error {
	c.wakeCommands()
	if q.Await {
		return c.awaitCommand(ctx, spool, id)
	}
	return nil
}

func (c *Controller) wakeCommands() {
	select {
	case c.commandWake <- struct{}{}:
	default:
	}
}

const canceling = "canceling"

func commandView(spool, id, operation, host string) (*v1.RunCommandResponse, error) {
	out, _, err := commandViewResult(spool, id, operation, host)
	return out, err
}

func commandViewResult(spool, id, operation, host string) (*v1.RunCommandResponse, time.Time, error) {
	out := &v1.RunCommandResponse{OperationId: operation, Execution: id, Host: host, Phase: pending}
	var ended time.Time
	switch {
	case exists(spool, "receipt"):
		r, failure := savedReceipt(spool, id)
		if failure != nil {
			return nil, ended, failure
		}
		ended = commandEnded(r.Ended)
		out.Output, out.Redacted, out.Truncated = r.Result.Text, r.Result.Redacted, r.Result.Truncated
		out.Limitation = r.Limit
		out.ExitCode = &r.Result.ExitCode
		switch {
		case exists(spool, "cancel"):
			out.Phase = stopped
		case r.Result.ExitCode < 0:
			out.Phase = uncertain
		case r.Result.ExitCode == 0:
			out.Phase = passed
		default:
			out.Phase = failed
		}
	case exists(spool, "cancel"):
		out.Phase = canceling
	case exists(spool, "accepted") || exists(spool, "staged"):
		out.Phase = running
	}
	return out, ended, nil
}

// Persist this decision on first submission. A later await cannot change it.
func needsCommandWake(actor string, q *v1.RunCommandRequest) bool {
	return actor != "" && !q.Await
}

func (c *Controller) commandRequest(actor, source, dir, id string, q *v1.RunCommandRequest) (*job, error) {
	spool := filepath.Join(c.root, "commands", id)
	path := filepath.Join(spool, "request")
	var j job
	if exists(spool, "request") {
		if err := readPrivate(path, &j); err != nil {
			return nil, err
		}
		if !j.matchesCommand(q, actor, id) {
			return nil, invalid("command ID already used with different input")
		}
		if q.Cancel && !exists(spool, receiptFile) {
			return &j, markOnce(spool, cancelFile)
		}
		return &j, nil
	}
	host := cmp.Or(q.Host, source, c.host)
	if len(q.Argv) == 0 || q.Argv[0] == "" || !filepath.IsAbs(dir) {
		return nil, invalid("unknown ID or missing working directory or command")
	}
	if _, err := c.target(host); err != nil {
		return nil, invalid("select a configured command host")
	}
	if err := holder.PrepareDir(spool); err != nil {
		return nil, fmt.Errorf("prepare command: %w", err)
	}
	j = job{
		Notify:     needsCommandWake(actor, q),
		Root:       c.root,
		Dir:        dir,
		RequestDir: q.Directory,
		SourceHost: source,
		Argv:       q.Argv,
		Attempt: &v1.CommandAttempt{
			Id:        q.OperationId,
			Host:      host,
			Actor:     actor,
			Origin:    ordinary,
			Execution: id,
			Submitted: c.now().UnixMilli(),
			Manifest:  &v1.InputManifest{},
		},
	}
	if err := persist(path, &j); err != nil {
		return nil, err
	}
	return &j, nil
}

func (c *Controller) awaitCommand(ctx context.Context, dir, id string) error {
	tick := time.NewTicker(refresh)
	defer tick.Stop()
	for !exists(dir, "receipt") {
		if _, busy := c.checking.LoadOrStore(id, true); !busy {
			err := c.finishCommand(ctx, dir, id)
			if err != nil {
				return err
			}
			break
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err())
		case <-tick.C:
		}
	}
	return nil
}

func (c *Controller) finishCommand(ctx context.Context, dir, id string) error {
	defer c.checking.Delete(id)
	var j job
	if err := readPrivate(filepath.Join(dir, "request"), &j); err != nil {
		return err
	}
	if j.Attempt.GetOrigin() == directorCommand {
		return c.followDirectorCommand(ctx, id, &j)
	}
	if j.Attempt.GetOrigin() != ordinary {
		return errors.New("foreign command request")
	}
	g := c.gate(id)
	g.Lock()
	err := c.trackCommand(ctx, id, j.Attempt.Actor, j.Attempt.Id, j.Notify, false)
	g.Unlock()
	if err != nil {
		return err
	}
	r, err := c.watch(ctx, dir, id, j.Attempt.Host)
	if err != nil {
		return err
	}
	g.Lock()
	defer g.Unlock()
	r.Execution = id
	if failure := c.writeReceipt(dir, r); failure != nil {
		return failure
	}
	return c.settleCommand(id, j.Attempt.Actor)
}

func (c *Controller) resumeCommand(ctx context.Context, id string) {
	if _, busy := c.checking.Load(id); busy {
		return
	}
	if settled, err := c.commandMarker(id, "settled"); err != nil {
		return
	} else if settled {
		c.liveCommands.Delete(id)
		return
	}
	if plan, err := c.commandMarker(id, planFile); err != nil {
		return
	} else if plan {
		c.liveCommands.Store(id, true)
		c.schedule(ctx, "@"+id)
		return
	}
	// A pre-upgrade receipt has no registration. A detached worker
	// can also finish after registration but before the kick.
	if request, err := c.commandMarker(id, "request"); err != nil || !request {
		return
	}
	if receipt, err := c.commandMarker(id, receiptFile); err != nil {
		return
	} else if receipt {
		if registered, readErr := c.commandMarker(id, registeredFile); readErr != nil {
			return
		} else if !registered {
			c.liveCommands.Delete(id)
			return
		}
	}
	if _, busy := c.checking.LoadOrStore(id, true); busy {
		return
	}
	c.liveCommands.Store(id, false)
	c.wg.Go(func() {
		if err := c.finishCommand(ctx, c.planDir(id), id); err != nil && ctx.Err() == nil {
			c.log.WarnContext(ctx, "command recovery pending", "execution", id, "error", err)
		}
	})
}

// Only startup enumerates the spool. Subsequent retries visit live commands.
func (c *Controller) resumeCommands(ctx context.Context) {
	ids, err := filepath.Glob(filepath.Join(c.root, "commands", "run-*"))
	if err != nil {
		return
	}
	for _, dir := range ids {
		c.resumeCommand(ctx, filepath.Base(dir))
	}
}

func (c *Controller) retryCommands(ctx context.Context, includePlans bool) {
	c.liveCommands.Range(func(key, value any) bool {
		id, ok := key.(string)
		if ok && (includePlans || value == false) {
			c.resumeCommand(ctx, id)
		}
		return true
	})
}

func (c *Controller) commandSource(
	ctx context.Context,
	r *connect.Request[v1.RunCommandRequest],
	actor string,
) (string, string, error) {
	if actor == "" {
		return c.host, r.Msg.Directory, c.authorize(ctx, "")
	}

	if _, err := c.conversation(ctx, r.Header()); err != nil {
		return "", "", err
	}
	row, err := c.db.EngineSession(ctx, actor)
	if err != nil {
		return "", "", denied("use the active conversation")
	}
	if r.Msg.Directory != "" && !filepath.IsLocal(r.Msg.Directory) {
		return "", "", invalid("select a relative session subdirectory")
	}
	return cmp.Or(row.Host, c.host), filepath.Join(row.Dir, r.Msg.Directory), nil
}

func (j *job) sessionCommand(actor, operation, id string) bool {
	a := j.Attempt
	return a.GetOrigin() == ordinary && a.Actor == actor && a.Id == operation && a.Execution == id
}

func (j *job) matchesCommand(q *v1.RunCommandRequest, actor, id string) bool {
	return j.sessionCommand(actor, q.OperationId, id) &&
		(len(q.Argv) == 0 || cmp.Or(q.Host, j.SourceHost) == j.Attempt.Host &&
			slices.Equal(q.Argv, j.Argv) && q.Directory == j.RequestDir)
}

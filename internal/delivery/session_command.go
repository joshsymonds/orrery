package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect"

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
		if err := normalizeCommand(r.Msg); err != nil {
			return nil, err
		}
		return c.commissionedCommand(ctx, r)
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
	id := fmt.Sprintf("run-%x", sha256.Sum256([]byte(actor+"\x00"+q.OperationId)))
	gate := c.gate(id)
	gate.Lock()
	if q.Schedule != nil || exists(filepath.Join(c.root, "commands", id), planFile) {
		gate.Unlock()
		return c.scheduleSession(ctx, id, actor, source, dir, q)
	}
	j, err := c.commandRequest(actor, source, dir, id, q)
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
	if q.Cancel {
		if err := markOnce(spool, "cancel"); err != nil {
			return err
		}
	}
	select {
	case c.commandWake <- struct{}{}:
	default:
	}
	if q.Await {
		return c.awaitCommand(ctx, spool, id)
	}
	return nil
}

func commandView(spool, id, operation, host string) (*v1.RunCommandResponse, error) {
	out := &v1.RunCommandResponse{OperationId: operation, Execution: id, Host: host, Phase: pending}
	switch {
	case exists(spool, "receipt"):
		r, failure := savedReceipt(spool, id)
		if failure != nil {
			return nil, failure
		}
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
		out.Phase = "canceling"
	case exists(spool, "accepted") || exists(spool, "staged"):
		out.Phase = running
	}
	return out, nil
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
	if j.Attempt.GetOrigin() != ordinary {
		return errors.New("foreign command request")
	}
	r, err := c.watch(ctx, dir, id, j.Attempt.Host)
	if err != nil {
		return err
	}
	if !exists(dir, "receipt") {
		r.Execution = id
		return persist(filepath.Join(dir, "receipt"), r)
	}
	return nil
}

func (c *Controller) resumeCommand(ctx context.Context, id string) {
	dir := filepath.Join(c.root, "commands", id)
	if exists(dir, planFile) {
		if !exists(dir, "settled") {
			c.schedule(ctx, "@"+id)
		}
		return
	}
	if !exists(dir, "request") || exists(dir, "receipt") {
		return
	}
	if _, busy := c.checking.LoadOrStore(id, true); busy {
		return
	}
	c.wg.Go(func() {
		if err := c.finishCommand(ctx, dir, id); err != nil && ctx.Err() == nil {
			c.log.WarnContext(ctx, "command recovery pending", "execution", id, "error", err)
		}
	})
}

func (c *Controller) resumeCommands(ctx context.Context) {
	ids, err := filepath.Glob(filepath.Join(c.root, "commands", "run-*"))
	if err != nil {
		return
	}
	for _, dir := range ids {
		c.resumeCommand(ctx, filepath.Base(dir))
	}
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

func (j *job) matchesCommand(q *v1.RunCommandRequest, actor, id string) bool {
	a := j.Attempt
	return a.GetActor() == actor && a.GetId() == q.OperationId && a.GetExecution() == id &&
		(len(q.Argv) == 0 || cmp.Or(q.Host, j.SourceHost) == a.Host &&
			slices.Equal(q.Argv, j.Argv) && q.Directory == j.RequestDir)
}

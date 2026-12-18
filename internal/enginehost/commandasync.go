package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// StartCommand is separate from the CLI RPC so an older daemon cannot accept
// asynchronous work without registering a completion event.
func (s *commandService) StartCommand(
	ctx context.Context,
	req *connect.Request[v1.StartCommandRequest],
) (*connect.Response[v1.StartCommandResponse], error) {
	c, ok := s.runs.(*CommandRuns)
	if !ok || c.cfg.Store == nil {
		return nil, s.refuse()
	}
	run := req.Msg.GetRun()
	caller := req.Header().Get(protocol.HeaderSession)
	if run.GetLimit() <= 0 || run.GetLimit() > maxCommandLimitSeconds {
		return nil, commandRPCError(
			connect.CodeInvalidArgument,
			fmt.Errorf("%w: supply a positive runtime limit in seconds", ErrCommandRefused),
		)
	}
	step, err := c.cfg.Store.Step(ctx, caller)
	if err != nil && !errors.Is(err, store.ErrNoStep) {
		return nil, commandRPCError(connect.CodeInternal, err)
	}
	if err == nil && !c.commandAllowed(step) {
		return nil, commandRPCError(
			connect.CodePermissionDenied,
			fmt.Errorf("%w: this step cannot start shell work", ErrCommandRefused),
		)
	}
	var resp *v1.RunCommandResponse
	if reviewedArgv(run.GetArgv()) {
		resp, err = c.startCheck(ctx, req.Header(), run, true)
	} else {
		resp, err = c.submitCommand(ctx, caller, run, time.Duration(run.GetLimit())*time.Second, true, false)
	}
	if err != nil {
		return nil, commandRPCError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&v1.StartCommandResponse{Id: resp.GetId()}), nil
}

// The tool must never turn a read-only or shell-restricted agent into a writer.
func (c *CommandRuns) commandAllowed(step store.StepRow) bool {
	if step.End != "" || step.ReadOnlyFilesystem() || step.Role == wardenStepRole || step.Role == fleetWardenStepRole {
		return false
	}
	var inline map[string]roles.Inline
	if step.Agents != "" {
		if err := json.Unmarshal([]byte(step.Agents), &inline); err != nil {
			return false
		}
	}
	role, ok := inline[step.Agent]
	if !ok {
		named, err := roles.Get(stepGetenv(c.cfg.Environ), step.Agent)
		if err != nil {
			return false
		}
		role = named.Inline()
	}
	return (role.Tools == nil || slices.Contains(role.Tools, "Bash")) &&
		!slices.ContainsFunc(role.DisallowedTools, func(tool string) bool {
			return tool == "Bash" || strings.HasPrefix(tool, "Bash(")
		})
}

func ownCommand(ctx context.Context, st *store.Store, caller, id string) (store.CommandRun, error) {
	row, err := commandRunRow(id)
	if err != nil || caller == "" {
		return store.CommandRun{}, ErrCommandNotFound
	}
	run, err := st.CommandRunByID(ctx, row)
	if errors.Is(err, store.ErrCommandRunNotFound) || err == nil && (run.Caller != caller || run.Action != "") {
		return store.CommandRun{}, ErrCommandNotFound
	}
	if err != nil {
		return store.CommandRun{}, fmt.Errorf("read command: %w", err)
	}
	return run, nil
}

func (s *commandService) ReadCommand(
	ctx context.Context,
	req *connect.Request[v1.ReadCommandRequest],
) (*connect.Response[v1.ReadCommandResponse], error) {
	c, ok := s.runs.(*CommandRuns)
	if !ok || c.cfg.Store == nil {
		return nil, s.refuse()
	}
	id, caller := req.Msg.GetId(), req.Header().Get(protocol.HeaderSession)
	if req.Msg.GetWait() {
		defer c.cfg.Store.HoldCommandEvent(caller, id)()
	}
	run, err := ownCommand(ctx, c.cfg.Store, caller, id)
	if errors.Is(err, ErrCommandNotFound) {
		return nil, commandRPCError(connect.CodeNotFound, err)
	}
	if err != nil {
		return nil, commandRPCError(connect.CodeInternal, err)
	}
	if reviewedRow(run) && !c.authorizedCheck(ctx, req.Header(), run) {
		return nil, commandRPCError(connect.CodeNotFound, ErrCommandNotFound)
	}
	if req.Msg.GetWait() {
		run, err = c.waitCommand(ctx, run.ID)
		if err != nil {
			return nil, fmt.Errorf("wait for command: %w", err)
		}
		if reviewedRow(run) && !c.authorizedCheck(ctx, req.Header(), run) {
			return nil, commandRPCError(connect.CodeNotFound, ErrCommandNotFound)
		}
	}
	reply, err := commandResultSummary(ctx, c.cfg.Store, run, req.Msg)
	if err != nil {
		return nil, commandRPCError(connect.CodeInternal, err)
	}
	c.explainQueuedCommand(run, reply)
	if req.Msg.GetWait() {
		if err = c.cfg.Store.MarkCallerEvent(ctx, store.CommandEventID(id), caller, c.now()); err != nil {
			return nil, commandRPCError(connect.CodeInternal, err)
		}
	}
	return connect.NewResponse(reply), nil
}

func (c *CommandRuns) explainQueuedCommand(run store.CommandRun, reply *v1.ReadCommandResponse) {
	if run.State != store.CommandQueued || run.Fenced || c.cfg.Pools == nil {
		return
	}
	id := physicalCommandID(run)
	for _, pool := range c.cfg.Pools.Status().Pools {
		for _, waiter := range pool.Waiters {
			if waiter.CommandID != "" && waiter.CommandID == id {
				reply.Reason = waiter.MemberRejection
				return
			}
		}
	}
}

// Subscribe first, then re-read the durable row. Completion can race either
// operation. The wait never tails a holder, polls or cancels the execution.
func (c *CommandRuns) waitCommand(ctx context.Context, row int64) (store.CommandRun, error) {
	watcher, _, err := c.openWatch(ctx, row)
	if err != nil {
		return store.CommandRun{}, err
	}
	defer c.closeWatch(watcher)
	for {
		watcher.take()
		run, readErr := c.cfg.Store.CommandRunByID(ctx, row)
		if readErr != nil {
			return store.CommandRun{}, fmt.Errorf("read while waiting: %w", readErr)
		}
		if run.State == store.CommandEnded {
			return run, nil
		}
		if c.cfg.waitReady != nil {
			c.cfg.waitReady()
		}
		if waitErr := await(ctx, row, watcher, nil); waitErr != nil {
			return store.CommandRun{}, waitErr
		}
	}
}

func commandSummary(run store.CommandRun, req *v1.ReadCommandRequest) (*v1.ReadCommandResponse, error) {
	reply := &v1.ReadCommandResponse{Id: commandRunID(run.ID), State: run.State}
	if run.State != store.CommandEnded {
		return reply, nil
	}
	end := run.End
	reply.State = end.State
	reply.Reason = strings.ToValidUTF8(end.Reason, "�")
	if end.State == commandExited {
		code, err := int32Of("exit", end.Exit)
		if err != nil {
			return nil, err
		}
		reply.Exit = &code
	}
	if !req.GetWait() {
		reply.Stdout, reply.StdoutFrom, reply.StdoutTotal = commandPage(end.Stdout, end.StdoutFrom, req.Offset)
		reply.Stderr, reply.StderrFrom, reply.StderrTotal = commandPage(end.Stderr, end.StderrFrom, req.Offset)
	}
	return reply, nil
}

// Offsets address the original stream, even when the journal kept only its tail.
func commandPage(data []byte, from int64, offset *int64) (string, int64, int64) {
	const size = 4096
	total := from + int64(len(data))
	start := max(from, total-size)
	if offset != nil {
		start = min(total, max(from, *offset))
	}
	i := start - from
	page := data[i:min(int64(len(data)), i+size)]
	return strings.ToValidUTF8(string(page), "�"), start, total
}

// CommandWorkKind emits only the terminal status. The owner reads output separately.
func CommandWorkKind(st *store.Store) WorkKind {
	return WorkKind{
		Name: store.CommandWork,
		EndBlock: func(ctx context.Context, work store.PendingWork) (string, error) {
			run, err := ownCommand(ctx, st, work.Session, work.Work)
			if err != nil {
				return "", err
			}
			if run.State != store.CommandEnded {
				return "", errors.New("command still open")
			}
			body := fmt.Sprintf("command %s %s", work.Work, run.End.State)
			if reviewedRow(run) {
				body = fmt.Sprintf("command %s finished", work.Work)
			} else if run.End.State == commandExited {
				body += fmt.Sprintf(" exit %d", run.End.Exit)
			}
			return store.CallerEventBlock(
				"command_end",
				work.Event,
				nil,
				body+"\nRead command_result with id "+work.Work,
			), nil
		},
	}
}

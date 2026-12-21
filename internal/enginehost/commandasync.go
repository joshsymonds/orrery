package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// The proposal travels with this live StartCommand only. A resumed command,
// CLI submission or proof subscription has no such context.
type commandPlanKey struct{}
type commandPlan struct {
	writer  store.CommandWriter
	related [][]string
}

func readCommandPlan(step store.StepRow, argv, values []string) (commandPlan, error) {
	plan := commandPlan{writer: step.CommandWriter()}
	if len(values) == 0 {
		return plan, nil
	}
	related, err := protocol.DecodeRelated(values[0])
	if err != nil || len(values) != 1 || reviewedArgv(argv) || slices.ContainsFunc(related, reviewedArgv) ||
		releaseStepArgv(argv) || slices.ContainsFunc(related, releaseStepArgv) {
		return commandPlan{}, fmt.Errorf(
			"%w: omit related for invalid plans, reviewed checks or releases",
			ErrCommandRefused,
		)
	}
	plan.related = related
	return plan, nil
}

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
	plan, planErr := readCommandPlan(step, run.GetArgv(), req.Header().Values(protocol.HeaderCommandRelated))
	if planErr != nil {
		return nil, commandRPCError(connect.CodeInvalidArgument, planErr)
	}
	var resp *v1.RunCommandResponse
	if reviewedArgv(run.GetArgv()) {
		resp, err = c.startCheck(ctx, req.Header(), run, true)
	} else {
		if plan.writer.Step != "" {
			ctx = context.WithValue(ctx, commandPlanKey{}, plan)
		}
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
	if req.GetWait() {
		return reply, nil
	}
	reply.Stdout, reply.StdoutFrom, reply.StdoutTotal = commandPage(end.Stdout, end.StdoutFrom, req.Offset)
	reply.Stderr, reply.StderrFrom, reply.StderrTotal = commandPage(end.Stderr, end.StderrFrom, req.Offset)
	if req.Offset == nil && (end.State != commandExited || end.Exit != 0) {
		reply.Reason = commandContext(reply.Reason, commandStdout, end.Stdout, end.StdoutFrom, reply.StdoutFrom)
		reply.Reason = commandContext(reply.Reason, "stderr", end.Stderr, end.StderrFrom, reply.StderrFrom)
	}
	return reply, nil
}

// Keep the last page and its offsets intact. Only the default result gets a
// preview from the caller's already redacted, retained bytes. Quote the output
// as data and give its actual offset so the caller can inspect the surrounding page.
func commandContext(reason, stream string, data []byte, from, page int64) string {
	if page == 0 {
		return reason
	}
	if reason != "" {
		reason += "\n"
	}
	if page == from {
		return reason + fmt.Sprintf("Earlier %s before byte %d was not retained.", stream, from)
	}
	at := commandDiagnosticOffset(data, page-from)
	if at < 0 {
		return reason + fmt.Sprintf("No earlier %s match (command_result offset %d).", stream, from)
	}
	// Include the following line for assertions printed below a test name,
	// even when the page boundary splits the diagnostic.
	preview := data[at:min(len(data), at+keylines.LineMax)]
	line, rest, _ := strings.Cut(strings.ToValidUTF8(string(preview), "�"), "\n")
	detail, _, _ := strings.Cut(rest, "\n")
	return reason + fmt.Sprintf(
		"Last %s match for a failure pattern before this page (retained from %d, command_result offset %d) %q",
		stream,
		from,
		from+int64(at),
		strings.TrimSuffix(line+"\n"+detail, "\n"),
	)
}

// Find the last matching line starting before the page, or -1. A passing
// test's log can match the same pattern as a failing assertion.
func commandDiagnosticOffset(data []byte, page int64) int {
	for end := int(page); end > 0; {
		at := bytes.LastIndexByte(data[:end-1], '\n') + 1
		// The page can split a diagnostic. Read through it up to the usual line budget.
		line, _, _ := bytes.Cut(data[at:min(len(data), at+keylines.LineMax)], []byte{'\n'})
		if len(line) != 0 && keylines.Failure(string(line)) {
			return at
		}
		end = at
	}
	return -1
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

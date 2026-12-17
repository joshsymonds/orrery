package enginehost

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// commandUnavailableMessage is the message every Commands RPC is refused with when there are no command runs.
const commandUnavailableMessage = "command runs unavailable"

// maxCommandLimitSeconds is the largest limit, in seconds, whose duration fits in a time.Duration.
const maxCommandLimitSeconds = math.MaxInt64 / int64(time.Second)

// commandService implements the Commands RPCs over runs. A nil runs answers every RPC as unavailable.
type commandService struct {
	runs CommandRunner
}

// refuse returns the refusal every Commands RPC gets when there are no command runs: unavailable.
func (*commandService) refuse() error {
	return commandRPCError(connect.CodeUnavailable, errors.New(commandUnavailableMessage))
}

// commandRPCError returns the connect error with code and err as its message, joined the way refuse joins its errors.
func commandRPCError(code connect.Code, err error) error {
	return errors.Join(connect.NewError(code, err))
}

// RunCommand queues the command run the request asks for, for the session in protocol.HeaderSession, and answers its
// id. A refusal is InvalidArgument, or FailedPrecondition when it is about the caller's host, and carries its reason.
// A limit of zero or less is passed to Start as no limit, so Start refuses it as missing.
func (s *commandService) RunCommand(
	ctx context.Context,
	req *connect.Request[v1.RunCommandRequest],
) (*connect.Response[v1.RunCommandResponse], error) {
	if s.runs == nil {
		return nil, s.refuse()
	}
	seconds := req.Msg.GetLimit()
	if seconds > maxCommandLimitSeconds {
		return nil, commandRPCError(connect.CodeInvalidArgument, fmt.Errorf(
			"%w: --limit %d seconds is longer than a command run may be", ErrCommandRefused, seconds,
		))
	}
	var limit time.Duration
	if seconds > 0 {
		limit = time.Duration(seconds) * time.Second
	}
	caller := req.Header().Get(protocol.HeaderSession)
	var err error
	result := new(v1.RunCommandResponse)
	estimate := req.Msg.GetEstimate()
	c, managed := s.runs.(*CommandRuns)
	legacy := req.Header().Get(protocol.HeaderCommandWatch) != protocol.HeaderSession
	reviewed := reviewedArgv(req.Msg.GetArgv())
	if reviewed && (!managed || legacy || c.cfg.Store == nil) {
		return nil, s.refuse()
	}
	if reviewed {
		result, err = c.startCheck(ctx, req.Header(), req.Msg, false)
	} else if managed && legacy {
		result, err = c.submitCommand(ctx, caller, req.Msg, limit, false, true)
	} else if runner, estimated := s.runs.(EstimatedStarter); estimated {
		result, err = runner.StartEstimated(ctx, caller, req.Msg.GetArgv(), limit, req.Msg.GetDir(), estimate)
	} else if estimate != nil {
		return nil, commandRPCError(connect.CodeUnavailable, fleet.ErrSignalsUnavailable)
	} else {
		result.Id, err = s.runs.Start(ctx, caller, req.Msg.GetArgv(), limit, req.Msg.GetDir())
	}
	return commandStartResponse(result, err)
}

func commandStartResponse(result *v1.RunCommandResponse, err error) (*connect.Response[v1.RunCommandResponse], error) {
	switch {
	case errors.Is(err, fleet.ErrSignalsUnavailable):
		return nil, commandRPCError(connect.CodeUnavailable, err)
	case errors.Is(err, errCommandHostSide):
		return nil, commandRPCError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, ErrCommandRefused):
		return nil, commandRPCError(connect.CodeInvalidArgument, err)
	case err != nil:
		return nil, commandRPCError(connect.CodeInternal, err)
	}
	return connect.NewResponse(result), nil
}

// StopCommand stops the command run the request names, recording its reason. A run that is not found is NotFound, and
// one whose behavior has not landed is unimplemented. Without command runs it answers as unavailable.
func (s *commandService) StopCommand(
	ctx context.Context,
	req *connect.Request[v1.StopCommandRequest],
) (*connect.Response[v1.StopCommandResponse], error) {
	if s.runs == nil {
		return nil, s.refuse()
	}
	var err error
	if c, ok := s.runs.(*CommandRuns); ok {
		err = c.stopCaller(ctx, req.Header().Get(protocol.HeaderSession), req.Msg.GetId(), req.Msg.GetReason())
	} else {
		err = s.runs.Stop(ctx, req.Msg.GetId(), req.Msg.GetReason())
	}
	switch {
	case errors.Is(err, ErrCommandNotFound):
		return nil, commandRPCError(connect.CodeNotFound, err)
	case errors.Is(err, errors.ErrUnsupported):
		return nil, commandRPCError(connect.CodeUnimplemented, err)
	case err != nil:
		return nil, commandRPCError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&v1.StopCommandResponse{}), nil
}

// WatchCommand streams the events of the command run the request names, from the offsets the request gives, until the run
// ends. An id that names no command run is NotFound. Without command runs it answers as unavailable.
func (s *commandService) WatchCommand(
	ctx context.Context,
	req *connect.Request[v1.WatchCommandRequest],
	stream *connect.ServerStream[v1.WatchCommandResponse],
) error {
	if s.runs == nil {
		return s.refuse()
	}
	var checkAccess func() bool
	if c, ok := s.runs.(*CommandRuns); ok {
		var readErr error
		checkAccess, readErr = c.authorizeWatch(ctx, req.Header(), req.Msg.GetId())
		if errors.Is(readErr, ErrCommandNotFound) {
			return commandRPCError(connect.CodeNotFound, readErr)
		}
		if readErr != nil {
			return commandRPCError(connect.CodeInternal, readErr)
		}
	}
	from := CommandOffsets{Stdout: req.Msg.GetStdoutOffset(), Stderr: req.Msg.GetStderrOffset()}
	err := s.runs.Watch(ctx, req.Msg.GetId(), from, func(ev CommandEvent) error {
		if checkAccess != nil && !checkAccess() {
			return ErrCommandNotFound
		}
		if pair := ev.Ended; pair != nil && pair.Feedback != nil &&
			pair.Feedback.GetProvenance().GetSession() != req.Header().Get(protocol.HeaderSession) {
			pair.Feedback = nil
		}
		msg, msgErr := watchResponse(ev)
		if msgErr != nil {
			return msgErr
		}
		return stream.Send(msg)
	})
	switch {
	case errors.Is(err, ErrCommandNotFound):
		return commandRPCError(connect.CodeNotFound, err)
	case err != nil:
		return commandRPCError(connect.CodeInternal, err)
	}
	return nil
}

// watchResponse returns the WatchCommandResponse of ev, one of the four events a watch sends.
func watchResponse(ev CommandEvent) (*v1.WatchCommandResponse, error) {
	switch {
	case ev.Queued != nil:
		return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Queued{Queued: &v1.CommandQueued{
			Cpus: ev.Queued.CPUs, MemoryBytes: ev.Queued.MemoryBytes, Machine: ev.Queued.Machine,
			Reason: ev.Queued.Reason, Again: ev.Queued.Again,
		}}}, nil
	case ev.Running != nil:
		return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Running{Running: &v1.CommandRunning{
			Machine: ev.Running.Machine, Runner: ev.Running.Runner,
		}}}, nil
	case ev.Output != nil:
		return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Output{Output: &v1.CommandOutput{
			Stream: commandStreamOf(ev.Output.Stream), Offset: ev.Output.Offset, Data: ev.Output.Data,
		}}}, nil
	case ev.Ended != nil:
		exit, err := int32Of("exit", ev.Ended.Exit)
		if err != nil {
			return nil, err
		}
		return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Ended{Ended: &v1.CommandEnded{
			State: commandEndStateOf(ev.Ended.State), Exit: exit, Reason: ev.Ended.Reason, Feedback: ev.Ended.Feedback,
		}}}, nil
	}
	return nil, fmt.Errorf("command run event of no kind")
}

// commandStreamOf returns the wire stream of the output stream name, which is unspecified for a name no stream has.
func commandStreamOf(stream string) v1.CommandStream {
	switch stream {
	case commandStdout:
		return v1.CommandStream_COMMAND_STREAM_STDOUT
	case commandStderr:
		return v1.CommandStream_COMMAND_STREAM_STDERR
	}
	return v1.CommandStream_COMMAND_STREAM_UNSPECIFIED
}

// commandEndStateOf returns the wire state of the stored end state, which is unspecified for a state no run ends in.
func commandEndStateOf(state string) v1.CommandEndState {
	switch state {
	case commandExited:
		return v1.CommandEndState_COMMAND_END_STATE_EXITED
	case commandLimit:
		return v1.CommandEndState_COMMAND_END_STATE_LIMIT
	case commandStopped:
		return v1.CommandEndState_COMMAND_END_STATE_STOPPED
	case commandNotRun:
		return v1.CommandEndState_COMMAND_END_STATE_NOT_RUN
	case commandLost:
		return v1.CommandEndState_COMMAND_END_STATE_LOST
	}
	return v1.CommandEndState_COMMAND_END_STATE_UNSPECIFIED
}

// stopCaller treats the caller's id as a subscription. Warden uses Stop
// directly on the physical id and retains authority over the whole run.
func (c *CommandRuns) stopCaller(ctx context.Context, caller, id, reason string) error {
	r, err := ownCommand(ctx, c.cfg.Store, caller, id)
	if err != nil {
		return err
	}
	if r.Producer == 0 {
		return c.Stop(ctx, id, reason)
	}
	reason = "subscription withdrawn, shared execution may continue. " + reason
	withdrawal, err := c.cfg.Store.DetachCommand(ctx, r.ID, reason, c.now())
	if err != nil {
		return fmt.Errorf("withdraw command: %w", err)
	}
	// Waiters and CLI streams sleep on the physical run. Each re-reads its
	// own row, so only this caller sees the detached terminal state.
	c.publish(r.Producer, CommandEvent{Ended: &CommandEnded{State: commandStopped}})
	if withdrawal.Review != 0 && c.cfg.Wake != nil {
		c.cfg.Wake(
			ctx,
			grants.WardenWake{
				Host:    r.Host,
				At:      c.now(),
				Reasons: []grants.WakeReason{grants.WakeCheck},
				Why: []string{
					fmt.Sprintf(
						"The last subscriber left admitted command %s. It may finish and new callers can join. Reassess current demand and pressure before stopping it.",
						commandRunID(withdrawal.Review),
					),
				},
			},
		)
	}
	if stop := withdrawal.Stop; stop != 0 {
		return c.Stop(context.WithoutCancel(ctx), commandRunID(stop), "last subscriber withdrew before admission")
	}
	return nil
}

// Old CLIs sent session identity on RunCommand but never on their stream.
// Only those independent legacy requests support a headerless watch.
func (c *CommandRuns) authorizeWatch(ctx context.Context, h http.Header, id string) (func() bool, error) {
	if caller := h.Get(protocol.HeaderSession); caller != "" {
		run, err := ownCommand(ctx, c.cfg.Store, caller, id)
		if err != nil {
			return nil, err
		}
		if !reviewedRow(run) {
			return func() bool { return true }, nil
		}
		allowed := func() bool { return c.authorizedCheck(ctx, h, run) }
		if !allowed() {
			return nil, ErrCommandNotFound
		}
		return allowed, nil
	}
	row, err := commandRunRow(id)
	if err != nil {
		return nil, err
	}
	run, err := c.cfg.Store.CommandRunByID(ctx, row)
	if err != nil || !run.LegacyWatch || run.Action != "" || run.Producer != 0 || reviewedRow(run) {
		return nil, ErrCommandNotFound
	}
	return func() bool { return true }, nil
}

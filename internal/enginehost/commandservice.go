package enginehost

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// commandUnavailableMessage is the message every Commands RPC is refused with when there are no command runs.
const commandUnavailableMessage = "command runs unavailable"

// commandUnimplementedMessage is the message every Commands RPC is refused with until its behavior lands.
const commandUnimplementedMessage = "command runs are not implemented yet"

// maxCommandLimitSeconds is the largest limit, in seconds, whose duration fits in a time.Duration.
const maxCommandLimitSeconds = math.MaxInt64 / int64(time.Second)

// commandService implements the Commands RPCs over runs. A nil runs answers every RPC as unavailable.
type commandService struct {
	runs CommandRunner
}

// refuse returns the refusal every Commands RPC gets: unavailable when there are no command runs, and unimplemented
// otherwise.
func (s *commandService) refuse() error {
	if s.runs == nil {
		return commandRPCError(connect.CodeUnavailable, errors.New(commandUnavailableMessage))
	}
	return commandRPCError(connect.CodeUnimplemented, errors.New(commandUnimplementedMessage))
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
	id, err := s.runs.Start(ctx, req.Header().Get(protocol.HeaderSession), req.Msg.GetArgv(), limit, req.Msg.GetDir())
	switch {
	case errors.Is(err, errCommandHostSide):
		return nil, commandRPCError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, ErrCommandRefused):
		return nil, commandRPCError(connect.CodeInvalidArgument, err)
	case err != nil:
		return nil, commandRPCError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&v1.RunCommandResponse{Id: id}), nil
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
	err := s.runs.Stop(ctx, req.Msg.GetId(), req.Msg.GetReason())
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

// WatchCommand answers unimplemented, or unavailable with no command runs.
func (s *commandService) WatchCommand(
	context.Context,
	*connect.Request[v1.WatchCommandRequest],
	*connect.ServerStream[v1.WatchCommandResponse],
) error {
	return s.refuse()
}

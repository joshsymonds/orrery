package enginehost

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// commandUnavailableMessage is the message every Commands RPC is refused with when there are no command runs.
const commandUnavailableMessage = "command runs unavailable"

// commandUnimplementedMessage is the message every Commands RPC is refused with until its behavior lands.
const commandUnimplementedMessage = "command runs are not implemented yet"

// commandService implements the Commands RPCs over runs. A nil runs answers every RPC as unavailable.
type commandService struct {
	runs CommandRunner
}

// refuse returns the refusal every Commands RPC gets: unavailable when there are no command runs, and unimplemented
// otherwise.
func (s *commandService) refuse() error {
	if s.runs == nil {
		return errors.Join(connect.NewError(connect.CodeUnavailable, errors.New(commandUnavailableMessage)))
	}
	return errors.Join(connect.NewError(connect.CodeUnimplemented, errors.New(commandUnimplementedMessage)))
}

// RunCommand answers unimplemented, or unavailable with no command runs.
func (s *commandService) RunCommand(
	context.Context,
	*connect.Request[v1.RunCommandRequest],
) (*connect.Response[v1.RunCommandResponse], error) {
	return nil, s.refuse()
}

// StopCommand answers unimplemented, or unavailable with no command runs.
func (s *commandService) StopCommand(
	context.Context,
	*connect.Request[v1.StopCommandRequest],
) (*connect.Response[v1.StopCommandResponse], error) {
	return nil, s.refuse()
}

// WatchCommand answers unimplemented, or unavailable with no command runs.
func (s *commandService) WatchCommand(
	context.Context,
	*connect.Request[v1.WatchCommandRequest],
	*connect.ServerStream[v1.WatchCommandResponse],
) error {
	return s.refuse()
}

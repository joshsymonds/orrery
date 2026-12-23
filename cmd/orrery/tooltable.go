package main

import (
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// newToolTable returns the table of the MCP tools. Its clients call the Steps and Crons services on the session socket
// beside the daemon socket that opts names, and stamp the caller's session on their requests, read through getenv. Its
// step tools wait on opts' clock. The table opens no listener and no store.
func newToolTable(opts globals, getenv func(string) string) (*stepmcp.Table, error) {
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	client := cli.SessionHTTPClient(protocol.SessionSocketPath(socket))
	caller := connect.WithInterceptors(stepmcp.CallerInterceptor(getenv))
	steps := enginev1connect.NewStepsClient(client, cli.SessionBaseURL, caller)
	crons := enginev1connect.NewCronsClient(client, cli.SessionBaseURL, caller)
	table, err := stepmcp.NewTable(steps, stepmcp.WithCrons(crons), stepmcp.WithClock(opts.clock))
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	return table, nil
}

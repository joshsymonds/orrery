package main

import (
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// newToolTable returns the table of the MCP tools. Its cron client calls the Crons service on the session socket beside
// the daemon socket that opts names, and stamps the caller's session on its requests, read through getenv. The table
// opens no listener and no store.
func newToolTable(opts globals, getenv func(string) string) (*stepmcp.Table, error) {
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	crons := enginev1connect.NewCronsClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	table, err := stepmcp.NewTable(stepmcp.WithCrons(crons))
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	return table, nil
}

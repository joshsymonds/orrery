package main

import (
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// newToolTable returns the table of the MCP tools. Its step, epic, contract, evidence, cron, design, stage, failure and
// machine clients call the services on the session socket beside the daemon socket that opts names, and each stamps the
// caller's session on its requests, read through getenv. The table opens no listener and no store.
func newToolTable(opts globals, getenv func(string) string) (*stepmcp.Table, error) {
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	sessionSocket := protocol.SessionSocketPath(socket)
	steps := enginev1connect.NewStepsClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	epics := enginev1connect.NewEpicsClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	contracts := enginev1connect.NewContractsClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	evidence := enginev1connect.NewEvidenceClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	crons := enginev1connect.NewCronsClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	designs := enginev1connect.NewDesignsClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	stage := enginev1connect.NewStageClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	failures := enginev1connect.NewFailuresClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	machines := enginev1connect.NewMachinesClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	table, err := stepmcp.NewTable(steps, epics, contracts, evidence,
		stepmcp.WithCrons(crons), stepmcp.WithDesigns(designs), stepmcp.WithStage(stage),
		stepmcp.WithFailures(failures), stepmcp.WithMachines(machines), stepmcp.WithClock(opts.clock))
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	return table, nil
}

package main

import (
	"fmt"
	"net/http"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// newToolTable returns the table of the MCP tools. A delivery session, named by getenv's ORRERY_SESSION, gets the
// delivery tools. Other callers get step, cron and schedule tools, plus Design tools in held conversations. The clients run on
// the session socket and stamp the caller's session on their requests, read through getenv. The tools wait on opts'
// clock. The table opens no listener and no store.
func newToolTable(opts globals, getenv func(string) string) (*stepmcp.Table, error) {
	client, err := sessionClient(opts, getenv)
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	caller := connect.WithInterceptors(stepmcp.CallerInterceptor(getenv))
	commands := stepmcp.WithCommands(enginev1connect.NewCommandsClient(client, cli.SessionBaseURL, caller))
	var table *stepmcp.Table
	session := getenv(protocol.EnvSession)
	if protocol.DeliverySession(session) {
		delivery := enginev1connect.NewDeliveryClient(client, cli.SessionBaseURL, caller)
		table, err = stepmcp.NewDeliveryTable(
			delivery,
			commands,
			stepmcp.WithClock(opts.clock),
			stepmcp.WithDeliveryRole(protocol.DeliveryRoleHint(session)),
			stepmcp.WithInvestigations(enginev1connect.NewStepsClient(client, cli.SessionBaseURL, caller)),
			stepmcp.WithGoals(enginev1connect.NewGoalsClient(client, cli.SessionBaseURL, caller)),
			stepmcp.WithDesigns(enginev1connect.NewDesignsClient(client, cli.SessionBaseURL, caller)),
		)
	} else {
		steps := enginev1connect.NewStepsClient(client, cli.SessionBaseURL, caller)
		crons := enginev1connect.NewCronsClient(client, cli.SessionBaseURL, caller)
		options := []stepmcp.Option{stepmcp.WithCrons(crons), stepmcp.WithClock(opts.clock)}
		options = append(
			options,
			stepmcp.WithPlacement(
				enginev1connect.NewSessionPlacementClient(client, cli.SessionBaseURL, caller),
				session != "",
			),
			stepmcp.WithGoals(enginev1connect.NewGoalsClient(client, cli.SessionBaseURL, caller)),
			stepmcp.WithSchedules(orreryv1connect.NewSchedulesClient(client, cli.SessionBaseURL, caller)))
		if session != "" {
			designs := enginev1connect.NewDesignsClient(client, cli.SessionBaseURL, caller)
			options = append(
				options,
				stepmcp.WithDesigns(designs),
				stepmcp.WithDirector(enginev1connect.NewDeliveryClient(client, cli.SessionBaseURL, caller)),
				commands,
			)
		}
		table, err = stepmcp.NewTable(steps, options...)
	}
	if err != nil {
		return nil, fmt.Errorf("tool table: %w", err)
	}
	return table, nil
}

// sessionClient returns the HTTP client of the session socket beside the daemon socket that opts names.
func sessionClient(opts globals, getenv func(string) string) (*http.Client, error) {
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return nil, fmt.Errorf("session socket: %w", err)
	}
	return cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), nil
}

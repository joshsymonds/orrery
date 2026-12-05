package server_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// pickerHosts is the Hosts client of a controller whose picker runs its actions on the controller's own node. The
// controller is a host, so each open_pane Work the picker sends is carried out by a node.Agent over the controller's
// tmux, as a node carries out the Work it takes. The open configuration is the one picker returns, read as each Work is
// carried out. Only Call is served, since the picker's Run calls its host.
type pickerHosts struct {
	fleetv1connect.HostsClient
	tmux   *tmuxctl.Client
	picker func() (open.Config, error)
}

// pickerFleet returns the Hosts client that the picker of a controller over tmux runs its actions through, as
// pickerHosts describes.
func pickerFleet(tmux *tmuxctl.Client, picker func() (open.Config, error)) fleetv1connect.HostsClient {
	return pickerHosts{tmux: tmux, picker: picker}
}

// Call carries out the Work of req on the controller's node and answers with its Result, as the Hosts service answers a
// Call of a host that takes the Work.
func (h pickerHosts) Call(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	if h.picker == nil {
		return nil, errors.New("no picker configured for the controller's node")
	}
	cfg, err := h.picker()
	if err != nil {
		return nil, err
	}
	agent, err := node.NewAgent(node.AgentConfig{
		Holders: holderhost.NewLocal(holderhost.LocalConfig{}),
		Panes:   pickerPanes{tmux: h.tmux, cfg: cfg},
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&fleetv1.HostsCallResponse{Result: agent.Answer(ctx, req.Msg.GetWork())}), nil
}

// pickerPanes is the node.HostPanes of a controller's node in the picker tests. It serves the controller's panes over its
// tmux, and carries out each picker action as the node's open_pane op does: an action that opens or jumps to a pane
// answers the pane it reached, and otherwise the active pane of the session the action reached is looked up. A tmux with
// no server running wraps node.ErrNoServer and opens nothing.
type pickerPanes struct {
	tmux *tmuxctl.Client
	cfg  open.Config
}

// Handler serves the panes of the test's tmux as the node serves them.
func (p pickerPanes) Handler() http.Handler {
	_, handler := server.HostPanesHandler(server.HostPanesConfig{Tmux: p.tmux, Host: routingController, NewTimer: neverTimer})
	return handler
}

// Watch waits for its context, since no picker test watches the controller's panes.
func (pickerPanes) Watch(ctx context.Context, _ func(node.PaneEvent) error) error {
	<-ctx.Done()
	return fmt.Errorf("the picker test's watch ends: %w", ctx.Err())
}

// DeclinePane refuses, since no picker test declines a pane's question.
func (pickerPanes) DeclinePane(context.Context, string, string) error {
	return errors.New("no picker test declines a pane")
}

// Open carries out the picker action req names, or only looks up the pane of req's session, and answers with the session
// and pane reached and whether the action ran.
func (p pickerPanes) Open(ctx context.Context, req *fleetv1.OpenPane) (*fleetv1.OpenAnswer, error) {
	if _, err := p.tmux.ListPanes(ctx); err != nil {
		if strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "error connecting to") {
			return &fleetv1.OpenAnswer{}, fmt.Errorf("%w: %w", node.ErrNoServer, err)
		}
		return &fleetv1.OpenAnswer{}, fmt.Errorf("panehost: list panes: %w", err)
	}
	answer := &fleetv1.OpenAnswer{Session: req.GetSession(), Acted: true}
	if action := req.GetAction(); action != nil {
		target, err := open.ExecuteAction(ctx, p.cfg, open.Action{
			Kind:    open.ActionKind(action.GetKind()),
			Pane:    action.GetPane(),
			Dir:     action.GetDir(),
			Prompt:  action.GetPrompt(),
			Session: action.GetSession(),
		})
		if err != nil {
			return &fleetv1.OpenAnswer{}, fmt.Errorf("panehost: picker action: %w", err)
		}
		answer.Session, answer.Pane = target.Session, target.Pane
	}
	if answer.Pane == "" {
		out, err := p.tmux.Run(ctx, "display-message", "-p", "-t", "="+answer.Session+":", "#{pane_id}")
		if err != nil {
			return answer, fmt.Errorf("panehost: session %q pane: %w", answer.Session, err)
		}
		answer.Pane = strings.TrimSpace(out)
	}
	return answer, nil
}

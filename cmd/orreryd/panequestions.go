package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// paneQuestions reads the questions of the controller's own panes from its tmux server and declines them there.
// newPaneQuestions builds it, and hostPaneQuestions serves the controller's panes through it.
type paneQuestions struct {
	server tmuxctl.Server
}

// paneAgent is what hostPaneQuestions asks of another host's agent: its Panes service, which lists the host's panes
// with their questions, and the decline of one pane's question. *node.Client satisfies it.
type paneAgent interface {
	Panes() orreryv1connect.PanesClient
	DeclinePane(ctx context.Context, pane, questionHash string) error
}

// hostPaneQuestions is the enginehost.PaneQuestions of orreryd. A pane on the controller's own host, named controller,
// is read and declined through local, and a pane on another host through that host's agent. A host that is neither is
// refused as a pane no host lists. PaneSeen ends the pane's pending notice through the notice router, keyed by the
// pane's host.
type hostPaneQuestions struct {
	controller string
	local      *paneQuestions
	agents     map[string]paneAgent
	router     enginehost.Router
}

// questionServer returns the tmux server the pane questions read: the server opts names, or the default socket the
// daemon watches when it names none.
func questionServer(opts options) tmuxctl.Server {
	if opts.server == (tmuxctl.Server{}) {
		return opts.defaultServer
	}
	return opts.server
}

// newPaneQuestions returns the paneQuestions that reads and declines panes on server.
func newPaneQuestions(server tmuxctl.Server) *paneQuestions {
	return &paneQuestions{server: server}
}

// controllerPaneQuestions returns the PaneQuestions the manager reads and declines panes through: the controller's own
// panes, named opts.orrery, on the server questionServer names, and each host of clients through its agent. Each pane
// seen is reported to router.
func controllerPaneQuestions(
	opts options,
	router enginehost.Router,
	clients map[string]*node.Client,
) *hostPaneQuestions {
	agents := make(map[string]paneAgent, len(clients))
	for name, client := range clients {
		agents[name] = client
	}
	return &hostPaneQuestions{
		controller: opts.orrery,
		local:      newPaneQuestions(questionServer(opts)),
		agents:     agents,
		router:     router,
	}
}

// isLocal reports whether host is the controller's own, which an empty host names too. A host that is neither the
// controller nor one of the agents is an error wrapping enginehost.ErrNoPane, since no host lists the pane.
func (h *hostPaneQuestions) isLocal(host string) (bool, error) {
	if host == "" || host == h.controller {
		return true, nil
	}
	if _, ok := h.agents[host]; !ok {
		return false, fmt.Errorf("host %q is neither the controller nor an agent: %w", host, enginehost.ErrNoPane)
	}
	return false, nil
}

// PaneQuestion reads pane's question on host: from the controller's tmux for its own host, and from the host agent's
// pane listing for another. A pane the host does not list is enginehost.ErrNoPane.
func (h *hostPaneQuestions) PaneQuestion(ctx context.Context, host, pane string) (enginehost.PaneQuestion, error) {
	local, err := h.isLocal(host)
	if err != nil {
		return enginehost.PaneQuestion{}, err
	}
	if local {
		return h.local.PaneQuestion(ctx, pane)
	}
	resp, err := h.agents[host].Panes().List(ctx, connect.NewRequest(&v1.PanesListRequest{}))
	if err != nil {
		return enginehost.PaneQuestion{}, fmt.Errorf("pane %s on %s: list panes: %w", pane, host, err)
	}
	listed := resp.Msg.GetPanes()
	i := slices.IndexFunc(listed, func(candidate *v1.Pane) bool { return candidate.GetId() == pane })
	if i < 0 {
		return enginehost.PaneQuestion{}, fmt.Errorf("no pane %s on %s: %w", pane, host, enginehost.ErrNoPane)
	}
	found := listed[i]
	return enginehost.PaneQuestion{
		Waiting: found.GetState() == string(protocol.StateWaiting),
		Hash:    found.GetQuestionHash(),
		Changed: found.GetChanged(),
	}, nil
}

// DeclinePane declines the question questionHash names on pane on host: on the controller's tmux for its own host, and
// through the host's agent for another. The agent's refusals keep their meaning: a question that is not open wraps
// enginehost.ErrQuestionNotOpen, and a pane in a tmux mode enginehost.ErrPaneInMode.
func (h *hostPaneQuestions) DeclinePane(ctx context.Context, host, pane, questionHash string) error {
	local, err := h.isLocal(host)
	if err != nil {
		return err
	}
	if local {
		return h.local.DeclinePane(ctx, pane, questionHash)
	}
	err = h.agents[host].DeclinePane(ctx, pane, questionHash)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, node.ErrQuestionNotOpen):
		return fmt.Errorf("pane %s on %s: %w: %w", pane, host, enginehost.ErrQuestionNotOpen, err)
	case errors.Is(err, node.ErrPaneInMode):
		return fmt.Errorf("pane %s on %s: %w: %w", pane, host, enginehost.ErrPaneInMode, err)
	default:
		return fmt.Errorf("pane %s on %s: %w", pane, host, err)
	}
}

// PaneSeen reports pane on host seen at seen to the notice router, keyed by that host. The router ends the pane's
// pending notice when that notice was recorded at or before seen, and forwards the seen to the phone. A nil router does
// nothing.
func (h *hostPaneQuestions) PaneSeen(ctx context.Context, host, pane string, seen time.Time) {
	if h.router == nil {
		return
	}
	h.router.Seen(ctx, notice.Key{Pane: pane, Host: host}, seen.Unix())
}

// PaneQuestion reads pane's waiting state, the hash of its question and its changed time from its tmux server. It
// returns an error wrapping enginehost.ErrNoPane when the server lists no pane with that id, or when the server is not
// running, since it lists none. Any other read failure is returned wrapped with the pane's id.
func (p *paneQuestions) PaneQuestion(ctx context.Context, pane string) (enginehost.PaneQuestion, error) {
	client, err := tmuxClient(p.server)
	if err != nil {
		return enginehost.PaneQuestion{}, fmt.Errorf("pane %s: %w", pane, err)
	}
	panes, err := client.ListPanes(ctx)
	if err != nil {
		if paneServerNotRunning(err) {
			return enginehost.PaneQuestion{}, fmt.Errorf("pane %s: server not running: %w", pane, enginehost.ErrNoPane)
		}
		return enginehost.PaneQuestion{}, fmt.Errorf("pane %s: list panes: %w", pane, err)
	}
	i := slices.IndexFunc(panes, func(listed protocol.Pane) bool { return listed.ID == pane })
	if i < 0 {
		return enginehost.PaneQuestion{}, fmt.Errorf("no pane %s: %w", pane, enginehost.ErrNoPane)
	}
	found := panes[i]
	return enginehost.PaneQuestion{
		Waiting: found.State == protocol.StateWaiting,
		Hash:    protocol.QuestionHash(found.Question),
		Changed: found.Changed,
	}, nil
}

// DeclinePane sends pane its guarded Escape for the question questionHash names, through cli.Decline on the pane's tmux
// server. A refusal because the pane is in a tmux mode wraps enginehost.ErrPaneInMode, and a refusal because the
// question is not open wraps enginehost.ErrQuestionNotOpen and keeps the reason in its text: no question, a hash that
// does not match, or a question not visible on the pane. Any other error is returned wrapped with the pane's id.
func (p *paneQuestions) DeclinePane(ctx context.Context, pane, questionHash string) error {
	client, err := tmuxClient(p.server)
	if err != nil {
		return fmt.Errorf("pane %s: %w", pane, err)
	}
	err = cli.Decline(ctx, client, pane, questionHash)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, cli.ErrPaneInMode):
		return fmt.Errorf("pane %s: %w", pane, enginehost.ErrPaneInMode)
	case errors.Is(err, cli.ErrQuestionRefused):
		return fmt.Errorf("pane %s: %w: %w", pane, enginehost.ErrQuestionNotOpen, err)
	default:
		return fmt.Errorf("pane %s: %w", pane, err)
	}
}

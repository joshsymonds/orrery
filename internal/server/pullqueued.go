package server

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/cli"
	"github.com/joshsymonds/vada/internal/conversation"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/tmuxctl"
)

// PullQueued answers Panes.PullQueued. The pane is checked first, and its live session and transcript come from
// livePane, as Conversation's do. The pull itself runs by pullQueued under the pane's text lock.
func (s panesServer) PullQueued(
	ctx context.Context,
	req *connect.Request[v1.PullQueuedRequest],
) (*connect.Response[v1.PullQueuedResponse], error) {
	expected := req.Msg.GetExpectedSession()
	if err := checkPaneAction(ctx, s.tmux, req.Msg.GetPane(), expected); err != nil {
		return nil, connectError(err)
	}
	pane, path, err := s.livePane(ctx, req.Msg.GetPane())
	if err != nil {
		return nil, connectError(err)
	}
	if err = checkSession(pane.GetVadaId(), expected); err != nil {
		return nil, connectError(err)
	}
	text, err := s.pullQueued(ctx, pane, path, expected)
	if err != nil {
		return nil, connectError(err)
	}
	return connect.NewResponse(&v1.PullQueuedResponse{Text: text}), nil
}

// pullQueued takes back the messages Claude Code's queue holds for pane, as cli.PullQueued does, and returns their
// text. It holds the pane's text lock from the queue read to the end of the pull, so no text is sent to the pane in
// between. It fails with a routeError: 410 when the queue holds no uncanceled message, and 409 when the input box is
// not empty or Claude Code no longer runs in the pane. Each is checked before a key is sent. When cli.PullQueued fails
// after taking text, the box still holds that text, so the failure is the same 409 as a box that holds typed text.
func (s panesServer) pullQueued(ctx context.Context, pane *v1.Pane, path, expected string) (string, error) {
	id := pane.GetId()
	mu := s.textLocks.lock(id)
	mu.Lock()
	defer mu.Unlock()
	waiting, err := s.queues.Waiting(path, protocol.Idle(protocol.State(pane.GetState()), pane.GetHeld()))
	if err != nil {
		return "", transcriptError(err)
	}
	if !uncanceledWaiting(waiting) {
		return "", routeError{status: http.StatusGone, message: "nothing queued"}
	}
	text, err := cli.PullQueued(ctx, s.tmux.ForSession(id, expected), id, path)
	switch {
	case errors.Is(err, tmuxctl.ErrSessionChanged):
		return "", paneActionError(err)
	case errors.Is(err, cli.ErrClaudeGone):
		return "", claudeGoneError()
	case errors.Is(err, cli.ErrInputBusy):
		return "", routeError{status: http.StatusConflict, message: "input not empty"}
	case errors.Is(err, cli.ErrNothingQueued):
		return "", routeError{status: http.StatusGone, message: "nothing queued"}
	case err != nil && text != "":
		return "", routeError{status: http.StatusConflict, message: "input not empty"}
	case err != nil:
		return "", internalError(err)
	}
	return text, nil
}

// uncanceledWaiting reports whether waiting holds a message that the person did not cancel.
func uncanceledWaiting(waiting []conversation.Waiting) bool {
	for _, msg := range waiting {
		if !msg.Canceled {
			return true
		}
	}
	return false
}

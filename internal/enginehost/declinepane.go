package enginehost

import (
	"context"
	"errors"
	"fmt"
)

// ErrPaneInMode reports a pane Decline of a pane in a tmux mode, such as copy mode, which takes the Escape key in place
// of the pane. Nothing is sent to the pane.
var ErrPaneInMode = errors.New("pane is in a tmux mode")

// DeclinePane declines the open question on pane, which asks questionHash, by sending the pane its guarded Escape. The
// pane is the one with that id on host, or on the controller's own host when host is empty. Once the Escape is sent, it
// reports the pane seen at the manager's time, which ends the pane's pending notice. A refused call sends nothing and
// reports nothing. It returns an error wrapping ErrQuestionNotOpen when pane or questionHash is empty, when the pane is
// not waiting, or when it asks another question now. It returns an error wrapping ErrNoPane when the host lists no pane
// with that id, and one wrapping ErrPutOffUnavailable when the manager has no Panes.
func (m *Manager) DeclinePane(ctx context.Context, host, pane, questionHash string) error {
	defer m.calls.enter()()
	if pane == "" {
		return fmt.Errorf("decline: pane id is empty: %w", ErrQuestionNotOpen)
	}
	if questionHash == "" {
		return fmt.Errorf("decline pane %s: question_hash is empty: %w", pane, ErrQuestionNotOpen)
	}
	if m.panes == nil {
		return fmt.Errorf("decline pane %s: %w", pane, ErrPutOffUnavailable)
	}
	host = m.paneHost(host)
	question, err := m.panes.PaneQuestion(ctx, host, pane)
	if err != nil {
		return fmt.Errorf("decline: %w", err)
	}
	if !question.Waiting {
		return fmt.Errorf("pane %s on %s has no open question: %w", pane, host, ErrQuestionNotOpen)
	}
	if question.Hash != questionHash {
		return fmt.Errorf("pane %s on %s asks another question now: question hash mismatch: it is %s, not %s: %w",
			pane, host, question.Hash, questionHash, ErrQuestionNotOpen)
	}
	if err = m.panes.DeclinePane(ctx, host, pane, questionHash); err != nil {
		return fmt.Errorf("decline: %w", err)
	}
	m.panes.PaneSeen(ctx, host, pane, m.now())
	return nil
}

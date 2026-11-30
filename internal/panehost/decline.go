package panehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/node"
)

// DeclinePane declines the open question of pane on the host's DefaultServer by sending it a guarded Escape, through
// cli.Decline. A pane in a tmux mode wraps node.ErrPaneInMode, and a question the guard refuses, as one the pane does not
// ask or does not show, wraps node.ErrQuestionNotOpen. Any other failure is returned wrapped with the pane's id.
func (h *Host) DeclinePane(ctx context.Context, pane, questionHash string) error {
	err := cli.Decline(ctx, h.tmux, pane, questionHash)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, cli.ErrPaneInMode):
		return fmt.Errorf("pane %s: %w: %w", pane, node.ErrPaneInMode, err)
	case errors.Is(err, cli.ErrQuestionRefused):
		return fmt.Errorf("pane %s: %w: %w", pane, node.ErrQuestionNotOpen, err)
	default:
		return fmt.Errorf("pane %s: %w", pane, err)
	}
}

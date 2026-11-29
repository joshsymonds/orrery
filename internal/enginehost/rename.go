package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// Rename sets the title of the headless session id to title, the owner's words. The title is cleaned by
// store.CleanTitle, and a blank or over-long title is refused as store.ErrBadTitle. An id that names no engine session
// is refused as ErrNoSession. The title writer stores a title only where a session has none, so the owner's title
// stays.
func (m *Manager) Rename(ctx context.Context, id, title string) error {
	defer m.calls.enter()()
	clean, err := store.CleanTitle(title)
	if err != nil {
		return fmt.Errorf("rename session %s: %w", id, err)
	}
	err = m.store.RenameSession(ctx, id, clean)
	switch {
	case errors.Is(err, store.ErrNoEngineSession):
		return fmt.Errorf("rename session %s: %w: %w", id, ErrNoSession, err)
	case err != nil:
		return fmt.Errorf("rename session %s: %w", id, err)
	}
	return nil
}

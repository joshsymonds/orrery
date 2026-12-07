package daemon

import (
	"context"
	"log/slog"

	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// EndGoneSessions runs the gone check on server, with observers as the observers of the state changes it makes.
func EndGoneSessions(ctx context.Context, server tmuxctl.Server, observers ...Observer) {
	h := &frameHandler{cfg: Config{Observers: observers}, logger: slog.New(slog.DiscardHandler)}
	h.endGoneSessions(ctx, server)
}

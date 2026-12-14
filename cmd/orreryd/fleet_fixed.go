package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// Keep independent registrations under relay shutdown. A missing managed
// journal or unavailable deployment leaves ordinary host traffic alone.
func (h *sessionHost) serveFixed(
	ctx context.Context,
	relay *hostrelay.Relay,
	controller string,
	logger *slog.Logger,
) error {
	lifetime, cancel := context.WithCancel(ctx)
	var serving sync.WaitGroup
	if read := enginehost.FixedOwnerReads(h.fixedController); read != nil {
		for _, peer := range h.fixedPeers {
			if controller == "" || peer.Binding.Controller.Name != controller {
				continue
			}
			serving.Go(func() {
				if err := relay.ServeExchanges(peer)(lifetime, peer.Binding.Owner, read); err != nil {
					logger.WarnContext(
						lifetime,
						"fixed owner unavailable",
						"host",
						peer.Binding.Worker.Name,
						"err",
						err,
					)
				}
			})
		}
	}
	err := relay.Serve(lifetime)
	cancel()
	serving.Wait()
	if err != nil {
		return fmt.Errorf("serve fixed relay: %w", err)
	}
	return nil
}

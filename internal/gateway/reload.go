package gateway

import (
	"context"
	"log/slog"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// Run re-reads the route registry and the usage limit readings every interval until ctx ends, and returns when it ends.
// A read that succeeds replaces what requests are served from, so a changed seat or account applies to the next request.
// A read that fails is logged at warn and leaves what the gateway served before.
func (g *Gateway) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.clock.After(g.interval):
		}
		g.reload(ctx)
	}
}

// reload reads the route registry once and swaps the snapshot requests are served from when the read succeeds. The swap
// is one atomic store, and a request loads the snapshot once when it starts, so a request sees either the snapshot
// before the swap or the one after it, never a mix of the two. It then reads the usage limit readings, which a failover
// judges by.
func (g *Gateway) reload(ctx context.Context) {
	snap, err := g.routes.RoutesSnapshot(ctx)
	if err != nil {
		g.logger.WarnContext(ctx, "re-read the route registry; serving the last routes", slog.Any("error", err))
	} else {
		g.snapshot.Store(&snap)
	}
	g.readReadings(ctx)
}

// readReadings reads the usage limit readings the ledger holds and swaps them in for failover when the read succeeds. A
// gateway with no readings reader holds none. A read that fails is logged at warn and leaves the readings it held.
func (g *Gateway) readReadings(ctx context.Context) {
	if g.readingsReader == nil {
		return
	}
	rows, err := g.readingsReader.Readings(ctx)
	if err != nil {
		g.logger.WarnContext(ctx, "read the limit readings; failover judges the last readings", slog.Any("error", err))
		return
	}
	g.readings.Store(&rows)
}

// loadReadings returns the usage limit readings the last successful read gave, or none when no read has succeeded.
func (g *Gateway) loadReadings() []ledger.Reading {
	if readings := g.readings.Load(); readings != nil {
		return *readings
	}

	return nil
}

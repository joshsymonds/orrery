package main

import (
	"context"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/providercli"
	"github.com/joshsymonds/orrery/internal/roles"
)

// Keep slow provider calls independent of heartbeats and control traffic.
func reportSubscriptions(ctx context.Context, cfg fleetagent.Config) {
	if cfg.StateDir == "" {
		return
	}
	ticker := time.NewTicker(providercli.Refresh)
	defer ticker.Stop()
	for {
		for _, h := range []string{roles.HarnessAntigravity, roles.HarnessMuse} {
			p, err := providercli.Resolve(cfg.StateDir, h)
			if err != nil {
				continue
			}
			q, err := p.Quota(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil && cfg.Logger != nil {
				cfg.Logger.WarnContext(ctx, "provider quota unavailable", "provider", h, "error", err)
			}
			_, err = cfg.Fleet.Report(
				ctx,
				connect.NewRequest(&fleet.ReportRequest{Body: &fleet.ReportRequest_ProviderQuota{ProviderQuota: q}}),
			)
			if err != nil && cfg.Logger != nil {
				cfg.Logger.WarnContext(ctx, "send provider quota", "provider", h, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

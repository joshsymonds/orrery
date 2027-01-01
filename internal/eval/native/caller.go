package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	rpc "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
)

// CheckCaller verifies that an ordinary evaluation caller is stopped at the
// configured placement. Use the owner's Stop while the session is live and
// keep it stopped throughout the campaign. A clean exit records the same
// state, so inspection cannot establish who stopped it.
func CheckCaller(ctx context.Context, cfg Config) error {
	if !ordinary(cfg.Caller) || cfg.Generation < 0 {
		return errors.New("ordinary evaluation caller and nonnegative generation required")
	}
	client := &http.Client{
		Transport:     &http.Transport{DialContext: cfg.dial},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	placements := rpc.NewSessionPlacementClient(client, baseURL)
	resp, err := placements.InspectSession(ctx, request(cfg, &v1.InspectSessionRequest{Id: cfg.Caller}))
	if err != nil {
		return fmt.Errorf("inspect evaluation caller: %w", err)
	}
	p := resp.Msg.Placement
	if p == nil || p.Id != cfg.Caller {
		return errors.New("missing or mismatched evaluation caller placement")
	}
	if p.Phase != "placed" || p.Generation != cfg.Generation || p.ActualGeneration != cfg.Generation {
		return fmt.Errorf("evaluation caller must be placed at generation %d (phase %q, requested %d, actual %d)",
			cfg.Generation, p.Phase, p.Generation, p.ActualGeneration)
	}
	// Manager.admitEvent holds step ends for "stopped". An idle shutdown
	// preserves the last turn state (often "done") and allows a resume.
	if p.State != "stopped" {
		return fmt.Errorf("evaluation caller must be stopped by the owner before launch (state %q)", p.State)
	}
	return nil
}

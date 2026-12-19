package suite

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// The final answer alone does not settle a delivery. Wait for the owner
// projection of the closure verdict and the metadata of that same turn.
func (rt *runtime) ordinaryIdle(ctx context.Context, rec journeys.Recorder) error {
	event := journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "ordinary-closure", Phase: "wait"}
	rec.Emit(event)
	delay := 20 * time.Millisecond
	for {
		page, err := rt.client.Sessions.ListHeadless(ctx, connect.NewRequest(new(v1.ListHeadlessRequest)))
		if err != nil {
			return fmt.Errorf("read closed delivery: %w", err)
		}
		for _, s := range page.Msg.GetSessions() {
			if s.GetId() == sessionID && s.GetState() == "done" && s.GetEnded() &&
				s.GetConversationSummary() == "The released greeting is verified." {
				event.Phase = "met"
				rec.Emit(event)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 500*time.Millisecond)
		}
	}
}

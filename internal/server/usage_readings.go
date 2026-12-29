package server

import (
	"context"

	"connectrpc.com/connect"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
)

// Readings answers the usage limit readings the ledger holds, one for each account and claim. A nil ledger answers
// unavailable, and a read that fails answers unavailable.
func (u usageServer) Readings(
	ctx context.Context,
	_ *connect.Request[vadav1.UsageReadingsRequest],
) (*connect.Response[vadav1.UsageReadingsResponse], error) {
	if u.ledger == nil {
		return nil, listError(connect.CodeUnavailable, usageUnavailable)
	}
	readings, snapshot, err := u.usageSnapshot(ctx)
	if err != nil {
		return nil, listError(connect.CodeUnavailable, "read readings")
	}
	messages := make([]*vadav1.UsageReading, 0, len(readings))
	for _, reading := range readings {
		messages = append(messages, &vadav1.UsageReading{
			Account:     reading.Account,
			Claim:       reading.Claim,
			Utilization: reading.Utilization,
			Reset_:      reading.Reset,
			Status:      reading.Status,
			Observed:    reading.Observed,
			Dropped:     reading.Dropped,
		})
	}
	return connect.NewResponse(&vadav1.UsageReadingsResponse{Readings: messages, AccountSnapshot: snapshot}), nil
}

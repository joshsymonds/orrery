package server

import (
	"context"

	"connectrpc.com/connect"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
)

// usageDirectoryWindow is the fixed message for a directory read whose window ends before it starts.
const usageDirectoryWindow = "directory window ends before it starts"

// DirectoryTotals answers each directory's requests over a span, from the finalized requests the ledger holds: their
// number, their tokens by kind, the billed cost, and the number of them whose cost is unknown. A nil ledger answers
// unavailable, and a window that ends before it starts answers invalid argument.
func (u usageServer) DirectoryTotals(
	ctx context.Context,
	req *connect.Request[vadav1.UsageDirectoryTotalsRequest],
) (*connect.Response[vadav1.UsageDirectoryTotalsResponse], error) {
	if u.ledger == nil {
		return nil, listError(connect.CodeUnavailable, usageUnavailable)
	}
	from, to := req.Msg.GetFrom(), req.Msg.GetTo()
	if to < from {
		return nil, listError(connect.CodeInvalidArgument, usageDirectoryWindow)
	}
	totals, err := u.ledger.DirectoryTotals(ctx, from, to)
	if err != nil {
		return nil, listError(connect.CodeInternal, "read directory totals")
	}
	directories := make([]*vadav1.UsageDirectoryTotal, 0, len(totals))
	for _, total := range totals {
		directories = append(directories, &vadav1.UsageDirectoryTotal{
			Directory:           total.Directory,
			Requests:            total.Requests,
			InputTokens:         total.InputTokens,
			OutputTokens:        total.OutputTokens,
			CacheReadTokens:     total.CacheReadTokens,
			CacheWriteTokens:    total.CacheWriteTokens,
			BilledCostNanoUsd:   total.BilledCostNanoUSD,
			UnknownCostRequests: total.UnknownCostRequests,
		})
	}
	return connect.NewResponse(&vadav1.UsageDirectoryTotalsResponse{Directories: directories}), nil
}

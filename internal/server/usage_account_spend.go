package server

import (
	"cmp"
	"context"
	"slices"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
)

// AccountSpend answers, for each billed account, what its seat's finalized requests cost over the last day, the last 7
// days and the last 31 days before the request's to, and how many of its requests in the 31 days have an unknown cost.
// The ledger totals each seat's requests whatever account their rows name, and the store names the seat each billed
// account holds, so a billed account's spend is its seat's. A subscription account has no entry, and a billed account
// with no request in the window answers zeros. A nil ledger or sessions reader answers unavailable.
func (u usageServer) AccountSpend(
	ctx context.Context,
	req *connect.Request[orreryv1.UsageAccountSpendRequest],
) (*connect.Response[orreryv1.UsageAccountSpendResponse], error) {
	if u.ledger == nil || u.sessions == nil {
		return nil, listError(connect.CodeUnavailable, usageUnavailable)
	}
	owners, err := usageOwners(ctx, u.sessions)
	if err != nil {
		return nil, err
	}
	seats := make([]string, 0, len(owners.Billed))
	for seat := range owners.Billed {
		seats = append(seats, seat)
	}
	windows, err := u.ledger.AccountSpend(ctx, req.Msg.GetTo(), seats)
	if err != nil {
		return nil, listError(connect.CodeInternal, "read account spend")
	}
	bySeat := make(map[string]ledger.SeatWindows, len(windows))
	for _, seatWindows := range windows {
		bySeat[seatWindows.Seat] = seatWindows
	}
	accounts := make([]*orreryv1.UsageAccountSpend, 0, len(owners.Billed))
	for seat, account := range owners.Billed {
		accounts = append(accounts, usageAccountSpend(account, bySeat[seat]))
	}
	slices.SortFunc(accounts, func(a, b *orreryv1.UsageAccountSpend) int {
		return cmp.Compare(a.GetAccount(), b.GetAccount())
	})
	return connect.NewResponse(&orreryv1.UsageAccountSpendResponse{Accounts: accounts}), nil
}

// usageAccountSpend returns the spend message of the billed account, from the windows its seat's requests made. A seat
// with no request in the windows has zero windows.
func usageAccountSpend(account string, spend ledger.SeatWindows) *orreryv1.UsageAccountSpend {
	return &orreryv1.UsageAccountSpend{
		Account:                 account,
		Billed_1DNanoUsd:        spend.Billed1dNanoUSD,
		Billed_7DNanoUsd:        spend.Billed7dNanoUSD,
		Billed_31DNanoUsd:       spend.Billed31dNanoUSD,
		UnknownCostRequests_31D: spend.Unknown31dRequests,
	}
}

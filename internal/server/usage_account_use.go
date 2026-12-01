package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// usageAccountWindow is the fixed message for an account use read whose window ends before it starts.
const usageAccountWindow = "account window ends before it starts"

// AccountUse answers, for each account a request ran on over a span, the directories its requests ran in with the
// number of sessions in each, and the epics whose step sessions ran on it. The ledger holds each request's seat and
// account, and the store holds which billed account names each seat, so the account of each request is read from both
// and mapped with ledger.AccountMap. A nil ledger or sessions reader answers unavailable, and a window that ends before
// it starts answers invalid argument.
func (u usageServer) AccountUse(
	ctx context.Context,
	req *connect.Request[orreryv1.UsageAccountUseRequest],
) (*connect.Response[orreryv1.UsageAccountUseResponse], error) {
	if u.ledger == nil || u.sessions == nil {
		return nil, listError(connect.CodeUnavailable, usageUnavailable)
	}
	from, to := req.Msg.GetFrom(), req.Msg.GetTo()
	if to < from {
		return nil, listError(connect.CodeInvalidArgument, usageAccountWindow)
	}
	owners, err := accountOwners(ctx, u.sessions)
	if errors.Is(err, store.ErrUnavailable) {
		return nil, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err != nil {
		return nil, listError(connect.CodeInternal, "read accounts")
	}
	uses, err := u.ledger.AccountUse(ctx, from, to, owners)
	if err != nil {
		return nil, listError(connect.CodeInternal, "read account use")
	}
	var claudeSessions []string
	for _, use := range uses {
		claudeSessions = append(claudeSessions, use.ClaudeSessions...)
	}
	epics, err := u.sessions.StepEpics(ctx, claudeSessions)
	if errors.Is(err, store.ErrUnavailable) {
		return nil, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err != nil {
		return nil, listError(connect.CodeInternal, "read step epics")
	}
	answered := make([]*orreryv1.UsageAccountUse, 0, len(uses))
	for _, use := range uses {
		answered = append(answered, &orreryv1.UsageAccountUse{
			Account:     use.Account,
			Directories: usageAccountDirectories(use.Directories),
			Epics:       usageAccountEpics(use.ClaudeSessions, epics),
		})
	}
	return connect.NewResponse(&orreryv1.UsageAccountUseResponse{Accounts: answered}), nil
}

// accountOwners reads the billed account that names each seat, and the stored accounts, from the store. Those are the
// accounts a request's seat and account can name, so they are what the ledger maps each request by.
func accountOwners(ctx context.Context, sessions *store.Reader) (ledger.AccountMap, error) {
	billed, err := sessions.BilledSeats(ctx)
	if err != nil {
		return ledger.AccountMap{}, fmt.Errorf("read billed seats: %w", err)
	}
	stored, err := sessions.Accounts(ctx)
	if err != nil {
		return ledger.AccountMap{}, fmt.Errorf("read stored accounts: %w", err)
	}
	owners := ledger.AccountMap{Billed: billed, Stored: make(map[string]bool, len(stored))}
	for _, account := range stored {
		owners.Stored[account.ID] = true
	}
	return owners, nil
}

// usageAccountDirectories returns the directories of an account's use as messages, in the order they are given.
func usageAccountDirectories(directories []ledger.DirectorySessions) []*orreryv1.UsageAccountDirectory {
	answered := make([]*orreryv1.UsageAccountDirectory, 0, len(directories))
	for _, d := range directories {
		answered = append(answered, &orreryv1.UsageAccountDirectory{Directory: d.Directory, Sessions: d.Sessions})
	}
	return answered
}

// usageAccountEpics returns the sorted, distinct epics whose step sessions are among claudeSessions, as epics maps each
// Claude session to the epics its steps ran on.
func usageAccountEpics(claudeSessions []string, epics map[string][]string) []string {
	ids := map[string]bool{}
	for _, claude := range claudeSessions {
		for _, epic := range epics[claude] {
			ids[epic] = true
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

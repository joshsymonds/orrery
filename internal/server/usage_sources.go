package server

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// Bracket the ledger transaction with the store revision. If account metadata
// changed in between, neither pairing is safe: a later reply could otherwise
// roll back one component while advancing the sum. Both counters are positive
// signed integers, so their sum fits the unsigned wire revision across restarts.
func (u usageServer) usageSnapshot(ctx context.Context) ([]ledger.Reading, *v1.UsageAccountSnapshot, error) {
	var accounts store.UsageAccountListing
	var listingErr error
	if u.sessions != nil {
		accounts, listingErr = store.ReadUsageAccountListing(ctx, u.sessions)
		if listingErr != nil {
			return nil, nil, fmt.Errorf("read accounts: %w", listingErr)
		}
	}
	for {
		readings, inventory, err := u.ledger.UsageReadings(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("read usage: %w", err)
		}
		if inventory.Generation == 0 {
			return readings, nil, nil
		}
		if u.sessions != nil {
			after, readErr := store.ReadUsageAccountListing(ctx, u.sessions)
			if readErr != nil {
				return nil, nil, fmt.Errorf("recheck accounts: %w", readErr)
			}
			if after.Revision != accounts.Revision {
				accounts = after
				continue
			}
		}
		return readings, accountSnapshot(inventory, accounts), nil
	}
}

func accountSnapshot(inventory ledger.UsageInventory, accounts store.UsageAccountListing) *v1.UsageAccountSnapshot {
	active := inventory.Active()
	stored := make(map[string]store.UsageAccount, len(accounts.Accounts))
	for _, a := range accounts.Accounts {
		stored[a.ID] = a
	}
	generation, revision := inventory.Generation, accounts.Revision
	if generation <= 0 || revision < 0 {
		return nil
	}
	result := &v1.UsageAccountSnapshot{
		Complete: true,
		Revision: uint64(generation) + uint64(revision),
	}
	rows := make(map[ledger.UsageScope]*v1.UsageAccountSnapshot_Row)
	// Memberships are ordered by provider, scope and path. All paths must agree
	// before a row can name a routing target, even if one of two IDs was removed.
	for len(active.Sources) > 0 {
		scope := active.Sources[0].UsageScope
		n := 1
		for n < len(active.Sources) && active.Sources[n].UsageScope == scope {
			n++
		}
		group := active.Sources[:n]
		active.Sources = active.Sources[n:]
		account, linked := linkedAccount(group, stored)
		if strings.HasPrefix(scope.Key, "stored:") && !linked && accounts.Revision > 0 {
			continue
		}
		row := usageRow(group)
		if linked {
			row.Label = account.Name
			row.StoredAccountId = new(account.ID)
			row.IsDefault = new(account.ID == accounts.Default)
		}
		rows[scope] = row
		result.Rows = append(result.Rows, row)
	}
	for _, w := range active.Windows {
		if row := rows[w.UsageScope]; row != nil {
			if w.Status != nil && *w.Status == "unavailable" {
				row.Unavailable = true
			}
			row.Windows = append(row.Windows, usageWindow(w))
		}
	}
	return result
}

func linkedAccount(sources []ledger.UsageSource, accounts map[string]store.UsageAccount) (store.UsageAccount, bool) {
	var id string
	for _, src := range sources {
		if src.StoredAccountID == "" || src.Key == src.SourceKey {
			continue
		}
		if id != "" && id != src.StoredAccountID {
			return store.UsageAccount{}, false
		}
		id = src.StoredAccountID
		account, ok := accounts[id]
		if !ok || account.Kind != string(src.StoredKind) ||
			(src.StoredKind == ledger.StoredBilled && account.Seat != src.Seat) {
			return store.UsageAccount{}, false
		}
		provider := account.Provider
		switch provider {
		case "anthropic":
			provider = string(ledger.ProviderClaude)
		case "openai":
			provider = string(ledger.ProviderCodex)
		}
		if provider != string(src.Provider) {
			return store.UsageAccount{}, false
		}
	}
	return accounts[id], id != ""
}

func usageRow(sources []ledger.UsageSource) *v1.UsageAccountSnapshot_Row {
	first := sources[0]
	identity := &v1.UsageAccountSnapshot_Identity{Provider: string(first.Provider)}
	row := &v1.UsageAccountSnapshot_Row{Identity: identity, Label: "Account unknown"}
	if first.Key == first.SourceKey {
		identity.Key = &v1.UsageAccountSnapshot_Identity_SourceKey{SourceKey: first.Key}
	} else {
		identity.Key = &v1.UsageAccountSnapshot_Identity_AccountKey{AccountKey: first.Key}
		row.Label = "Account"
	}
	for _, src := range sources {
		path := &v1.UsageAccountSnapshot_Source{Key: src.SourceKey, Kind: string(src.Kind)}
		if src.Host != "" {
			path.Host = new(src.Host)
		}
		if src.Seat != "" {
			path.Seat = new(src.Seat)
		}
		row.Sources = append(row.Sources, path)
	}
	return row
}

func usageWindow(window ledger.UsageWindow) *v1.UsageAccountSnapshot_Window {
	out := &v1.UsageAccountSnapshot_Window{
		Claim:           window.Claim,
		DurationSeconds: window.DurationSeconds,
		Utilization:     window.Utilization,
		ObservedAt:      window.ObservedAt,
		ResetAt:         window.ResetAt,
		Status:          window.Status,
		Limited:         window.Limited,
		StaleAt:         window.StaleAt,
	}
	if window.PeriodKey != "" {
		out.PeriodKey = new(window.PeriodKey)
	}
	if window.UtilizationObservedAt != nil &&
		(window.ObservedAt == nil || *window.UtilizationObservedAt != *window.ObservedAt) {
		out.UtilizationObservedAt = window.UtilizationObservedAt
	}
	return out
}

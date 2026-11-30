package designnotice

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/store"
)

// needsDecision is the verdict of a steelman return that asks the owner to decide its open items.
const needsDecision = "NEEDS_DECISION"

// steelmanBody is the body of a steelman notice, as its desk notice shows it.
const steelmanBody = "returned NEEDS_DECISION, open items wait for your disposition"

// steelmanCandidates returns the steelman notices of record: one for each counted steelman return whose verdict is
// NEEDS_DECISION and that holds an open ledger item, keyed by the step that ran the return. A return with no open item
// has none, so its notice ends once its last item is disposed. A Pass whose Store reads no ledger has none.
func (p *Pass) steelmanCandidates(ctx context.Context, record store.DesignRecord) ([]candidate, error) {
	if p.ledgers == nil {
		return nil, nil
	}
	returns, err := stage.CountedReturns(ctx, p.ledgers, record.ID)
	if err != nil {
		return nil, fmt.Errorf("read steelman returns of design %s: %w", record.ID, err)
	}
	var candidates []candidate
	for _, ret := range returns {
		if ret.Verdict != needsDecision || !hasOpen(ret.Items) {
			continue
		}
		key := store.DesignNoticeKey{Design: record.ID, DesignStep: ret.Step}
		candidates = append(candidates, candidate{key: key, told: key, notice: designNotice{
			Kind: kindSteelman, Title: record.Title + " · steelman", Body: steelmanBody,
		}})
	}
	return candidates, nil
}

// hasOpen reports whether any of items is open.
func hasOpen(items []stage.ReturnItem) bool {
	for _, item := range items {
		if item.Disposition == store.DispositionOpen {
			return true
		}
	}
	return false
}

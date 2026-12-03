package upkeep

import (
	"context"
)

// settle settles the upkeep epics whose ends the store can see: each one's items close, or return to open, as its epic
// ended, and its slot frees. A failure is logged, and the next pass tries it again.
func (p *Pass) settle(ctx context.Context) {
	settled, err := p.store.SettleUpkeepEpics(ctx, p.now())
	if err != nil {
		p.logger.ErrorContext(ctx, "settle upkeep epics", "err", err)
	}
	for _, epic := range settled {
		p.logger.InfoContext(ctx, "settled upkeep epic", "epic", epic.Epic, "phase", epic.SettledPhase)
	}
}

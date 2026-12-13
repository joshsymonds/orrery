package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// FleetRulingConfig selects the independent admission driver. The broker owns
// the queue and incident storage. The driver owns judge invocation, not grants.
type FleetRulingConfig struct {
	Queue     fleet.RulingQueue
	Incidents fleet.Incidents
	Judge     fleet.Judge
}

// JudgeFleet calls only the configured judge. Even a successful batch is a
// proposal: the broker must compare and commit it before any effect. Discard
// partial returns on failure, including a return for a different board.
func (f *FleetWarden) JudgeFleet(ctx context.Context, board fleet.BoardPage) (fleet.Batch, error) {
	cfg := f.cfg.Rulings
	if cfg == nil || cfg.Queue == nil || cfg.Incidents == nil || cfg.Judge == nil {
		return fleet.Batch{}, fleet.ErrRulingsUnavailable
	}
	batch, err := cfg.Judge(ctx, board, cfg.Queue)
	if err != nil {
		return fleet.Batch{}, fmt.Errorf("judge fleet snapshot %q: %w", board.Snapshot.ID, err)
	}
	if board.Snapshot.ID == "" || batch.Snapshot != board.Snapshot {
		return fleet.Batch{}, fleet.ErrStaleRuling
	}
	return batch, nil
}

// FleetRuled checks construction, not availability. Command gates must see
// the same mode as their underlying broker and keep using Acquire so that
// the command's queue and placement observers still receive its events.
func FleetRuled(pools PoolCommands) bool {
	selected, ok := pools.(interface{ Ruled() bool })
	return ok && selected.Ruled()
}

func (q *commandQueue) Ruled() bool { return FleetRuled(q.PoolCommands) }

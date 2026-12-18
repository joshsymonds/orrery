package enginehost

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

type stepCommandReader interface {
	OpenStepCommands(context.Context, string) ([]store.CommandRun, error)
}

// liveCommandClocks keeps the tool's wall time separate from time under a grant.
// Only the command ID ties a wait to a run. On requeue the previous launch
// can still be recorded, so prefer the broker's current wait.
func (r *stepRun) liveCommandClocks(ctx context.Context, at time.Time) string {
	reader, ok := r.store.(stepCommandReader)
	if !ok || r.id == "" {
		return ""
	}
	runs, err := reader.OpenStepCommands(ctx, r.id)
	if err != nil {
		return "Open command state unavailable.\n"
	}
	if len(runs) == 0 {
		return ""
	}
	waits := commandWaiters(r.pools)
	var out strings.Builder
	for _, run := range firstRows(runs) {
		id := commandRunID(run.ID)
		w, waiting := waits[physicalCommandID(run)]
		switch {
		case waiting:
			since := w.Since
			if since.IsZero() {
				since = run.Created
			}
			reason := w.ReasonText()
			if reason != "" {
				reason = ", " + reason
			}
			fmt.Fprintf(&out, "%s queued for %s%s.\n", id, judgeAge(at, since), reason)
		case run.State == store.CommandRunning:
			fmt.Fprintf(
				&out,
				"%s running on %s for %s since launch.\n",
				id,
				JudgeText(run.Machine, judgeLabelBytes),
				judgeAge(at, run.Launched),
			)
		default:
			fmt.Fprintf(&out, "%s queued for %s, no launch recorded.\n", id, judgeAge(at, run.Created))
		}
	}
	if more := len(runs) - len(firstRows(runs)); more > 0 {
		fmt.Fprintf(&out, "%d more open commands.\n", more)
	}
	return out.String()
}

func physicalCommandID(run store.CommandRun) string {
	if run.Producer != 0 {
		return commandRunID(run.Producer)
	}
	return commandRunID(run.ID)
}

func commandWaiters(pools PoolCommands) map[string]grants.WaiterStatus {
	waits := map[string]grants.WaiterStatus{}
	if pools != nil {
		for _, pool := range pools.Status().Pools {
			for _, w := range pool.Waiters {
				if w.CommandID != "" {
					waits[w.CommandID] = w
				}
			}
		}
	}
	return waits
}

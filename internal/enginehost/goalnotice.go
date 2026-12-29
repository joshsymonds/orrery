package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const noticeGoalComplete = "complete"

// commitGoal routes a transition only after its revision and operation receipt
// commit. Another writer winning the revision, later accounting and a replayed
// operation cannot send the same notice again.
func (c *Goals) commitGoal(ctx context.Context, g *goal.State, ops []store.EngineOp) error {
	n, err := c.goalNotice(ctx, g)
	if err != nil {
		return err
	}
	if err = c.DB.ApplyEngine(ctx, ops, time.Now()); err != nil {
		return errors.Join(err)
	}
	if n.Session != "" {
		c.Manager.notifyNotice(ctx, n)
	}
	return nil
}

func (c *Goals) goalNotice(ctx context.Context, g *goal.State) (Notice, error) {
	if g.Caller != goalOwner || c.Manager == nil || c.Manager.notifier == nil {
		return Notice{}, nil
	}
	var detail string
	switch g.Status {
	case noticeGoalComplete:
		detail = g.Evidence
	case goalBlocked, goalLimited:
		detail = g.Reason
	default:
		return Notice{}, nil
	}
	prior, err := c.load(ctx, g.Session)
	if err != nil || prior.ID == g.ID && prior.Status == g.Status {
		return Notice{}, err
	}
	row, err := c.DB.EngineSession(ctx, g.Session)
	if err != nil {
		return Notice{}, fmt.Errorf("read Goal notice session: %w", err)
	}
	return Notice{
		Session: g.Session, Dir: row.Dir, State: string(protocol.StateDone),
		Body: fmt.Sprintf("Goal %s · %.400s", g.Status, strings.TrimSpace(detail)),
	}, nil
}

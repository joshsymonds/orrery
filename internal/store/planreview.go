package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PlanReviewEvent distinguishes a Planner's advice from owner instructions
// and from a request to judge fulfillment.
const PlanReviewEvent = "plan review"

// Record advice and its delivery obligation in the same transaction as the
// action. ListOwedDesignLines reads the current recipient and checks the
// recorded membership again. No Change is stopped or released by this event.
func requestPlanReview(ctx context.Context, q *sqlcgen.Queries, a PlannerAction, at time.Time) error {
	if strings.TrimSpace(a.Reason) == "" {
		return RefusalError("give the Director a reason to revisit the Plan")
	}
	p, err := q.ActiveReviewPlan(ctx, a.Epic)
	if errors.Is(err, sql.ErrNoRows) {
		return RefusalError("no active Plan includes this Change; handle recovery within the Change")
	}
	if err != nil {
		return fmt.Errorf("resolve active Plan for %s: %w", a.Epic, err)
	}
	words := fmt.Sprintf("Planner requests review of %s Plan %d for %s. "+
		"Read plan_get with this change and part progress. Compare the current Plan with the owner agreement before plan_decide. "+
		"Owner (2026-12-12): “the Director and Orchestrator should have latitude to use their intelligence properly”. "+
		"Preserve acceptance and scope. See change_get decision %s. Planner's reason: %s",
		p.Contract, p.Revision, a.Epic, actionDecisionID(a), a.Reason)
	return appendDesignLogLine(ctx, q, DesignLogLine{
		Design: p.Design, Maker: LogMakerOrreryd, What: PlanReviewEvent, At: at.Unix(),
		IDs: []string{p.Contract, a.Epic, strconv.FormatInt(p.Revision, 10)}, Words: CapTurnText(words),
	})
}

package server

import (
	"encoding/json"
	"fmt"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/goal"
)

func showGoal(row *v1.HeadlessSession, data []byte, now time.Time, detail bool) {
	if len(data) == 0 {
		return
	}
	var g goal.State
	if json.Unmarshal(data, &g) != nil {
		row.GoalSummary = "Goal unavailable"
		return
	}
	g.Expire(now)
	summary := fmt.Sprintf("Goal · %s · %.200s", g.Status, g.Objective)
	if g.Open() && !g.Until.IsZero() {
		summary += " · " + g.Until.Sub(now).Round(time.Second).String() + " left"
	}
	if g.TokenBudget > 0 {
		summary += fmt.Sprintf(" · %d tokens left", max(0, g.TokenBudget-g.Allocated-g.Tokens))
	}
	if g.Incomplete {
		summary += " · usage incomplete"
	}
	row.GoalSummary = summary
	if !detail {
		return
	}
	row.GoalSummary += fmt.Sprintf(" · %d continuations · %.180s · %.180s", g.Continuations, g.Reason, g.Progress)
	switch g.Status {
	case "active", "waiting":
		row.GoalActions = []string{"pause", "cancel"}
	case "paused", "blocked":
		row.GoalActions = []string{"resume", "cancel"}
	}
	const recent = 8
	for _, entry := range g.History[max(0, len(g.History)-recent):] {
		row.GoalHistory = append(
			row.GoalHistory,
			fmt.Sprintf(
				"%s %s %.120s %.120s %.120s",
				entry.At.Format(time.RFC3339),
				entry.Status,
				entry.Reason,
				entry.Progress,
				entry.Evidence,
			),
		)
	}
}

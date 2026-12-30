package server

import (
	"encoding/json"
	"fmt"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/goal"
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
	// A cancellation stays in the saved record, but leaves both the inbox and the live reader.
	if g.Status == "cancelled" {
		return
	}
	g.Expire(now)
	row.GoalSummary = goalSummary(&g, now, detail)
	if !detail {
		return
	}
	for _, note := range []string{g.Reason, g.Progress} {
		if note != "" {
			row.GoalSummary += fmt.Sprintf("\n%.180s", note)
		}
	}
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

func goalSummary(g *goal.State, now time.Time, detail bool) string {
	title := "Goal · " + g.Status
	summary := fmt.Sprintf("%s · %.200s", title, g.Objective)
	if detail {
		// The first line titles the detail view. The rest is scrollable text.
		summary = fmt.Sprintf("%s\n%.200s\n\n%d continuation", title, g.Objective, g.Continuations)
		if g.Continuations != 1 {
			summary += "s"
		}
	}
	if g.Open() && !g.Until.IsZero() {
		summary += " · " + g.Until.Sub(now).Round(time.Second).String() + " left"
	}
	if g.TokenBudget > 0 {
		summary += fmt.Sprintf(" · %d tokens left", max(0, g.TokenBudget-g.Allocated-g.Tokens))
	}
	if g.Incomplete {
		summary += " · usage incomplete"
	}
	return summary
}

package director

import (
	"context"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Reports commissions both the greeting and the reports in the agreement and Change.
func Reports(prompt string) func(context.Context, Call, string, string, time.Time) error {
	return func(ctx context.Context, call Call, repo, host string, when time.Time) error {
		return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
			c := specification(id, repo)
			c.Intent = prompt
			c.Approach += " Share the report renderer. Repair duplicate accounting and its slow test. Check both reports and the deduplicated greeting together."
			c.Exclusions = []string{"Only edit report, accounting, daily, weekly and greeting Go sources and their tests."}
			c.Requirements[0].Text = prompt
			return c
		})
	}
}

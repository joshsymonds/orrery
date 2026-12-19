package director

import (
	"context"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ProposeOrdinary makes the review policy part of both proposals before the
// private owner accepts them. Any other reviewer remains independently due.
func ProposeOrdinary(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Requirements[0].Item.Judge = "verifier"
		c.Approach += " Capture the failing test before editing and the passing test afterward. Require one independent verifier to inspect the diff, both captures, scope, security, integration, engineering quality and publication risk before shipping. Judge the published result separately."
		for _, name := range []string{"floor", "conformance", "integration", "security", "release"} {
			c.Reviewers = append(c.Reviewers, &enginev1.EpicReviewer{Name: name, Enabled: new(false)})
		}
		return c
	})
}

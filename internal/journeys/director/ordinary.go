package director

import (
	"context"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ProposeOrdinary makes the review policy part of both proposals before the
// private owner accepts them. Any other reviewer remains independently due.
func ProposeOrdinary(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeOrdinary(ctx, call, repo, host, when, false)
}

// ProposeWithExampleGate adds a selectable gate alongside the mandatory package check.
func ProposeWithExampleGate(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeOrdinary(ctx, call, repo, host, when, true)
}

func proposeOrdinary(ctx context.Context, call Call, repo, host string, when time.Time, example bool) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		if example {
			c.DoneGates = append(c.DoneGates, "example")
		}
		c.Requirements[0].Item.Judge = "verifier"
		c.Approach += " Capture the failing test before editing and the passing test afterward. Require one independent verifier to inspect the diff, both captures, scope, security, integration, engineering quality and publication risk before shipping. Judge the published result separately."
		for _, name := range []string{"floor", "conformance", "integration", "security", "release"} {
			c.Reviewers = append(c.Reviewers, &enginev1.EpicReviewer{Name: name, Enabled: new(false)})
		}
		return c
	})
}

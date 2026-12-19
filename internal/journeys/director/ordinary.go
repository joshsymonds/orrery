package director

import (
	"context"
	"slices"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ProposeDefaultRoster leaves all reviewer assignments to the project's
// defaults in both the agreement and the Change.
func ProposeDefaultRoster(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, greeting)
}

// ProposeWithExampleGate adds a selectable gate alongside the mandatory package check.
func ProposeWithExampleGate(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeWithGate(ctx, call, repo, host, when, "example")
}

// ProposeParsimony retains the project-specific reviewer and commissions both Done gates.
func ProposeParsimony(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposeWithGate(ctx, call, repo, host, when, "check_changed")
}

func proposeWithGate(ctx context.Context, call Call, repo, host string, when time.Time, extra string) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.DoneGates = append(c.DoneGates, extra)
		return c
	})
}

// ProposeIntegration keeps the project's integration reviewer independently
// required alongside the release review in both agreement and Change.
func ProposeIntegration(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Reviewers = slices.DeleteFunc(
			c.Reviewers,
			func(r *enginev1.EpicReviewer) bool { return r.GetName() == "integration" },
		)
		return c
	})
}

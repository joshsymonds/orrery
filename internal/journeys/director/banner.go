package director

import (
	"context"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Banner pins the owner's lettering separately from the program's font.
func Banner(commit string) *enginev1.DesignBlueprint {
	return &enginev1.DesignBlueprint{
		Id: "banner", Revision: 1, Title: "Greeting banner",
		References: []*enginev1.EvidenceSource{{Commit: commit, Path: "design/hello.png"}},
		Scenarios: []*enginev1.BlueprintScenario{{
			Id: "render", Stimulus: "Run greeting --banner.",
			Expected: "Display HELLO as drawn, including the spacing.", Requirements: []string{requirement},
		}},
		Clarifications: []string{"The PNG encoding may vary. Preserve the monochrome pixel art."},
	}
}

// ProposeBanner commissions the same greeting in text and as a bitmap.
func ProposeBanner(ctx context.Context, call Call, repo, host string, when time.Time, commit string) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := commissionedGreeting(id, repo)
		c.Intent += " The --banner option must match design/hello.png."
		c.Requirements[0].Text += " Render the same greeting as the agreed banner with --banner."
		c.Requirements[0].Item.Artifacts = []string{"banner.png"}
		if id == ContractID {
			c.Blueprints = []*enginev1.DesignBlueprint{Banner(commit)}
		}
		return c
	})
}

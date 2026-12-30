package delivery

import (
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestUpgradeEnvironmentChoice(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.steps = placementSteps(nil)
	ctx := t.Context()
	s := y.state("legacy")
	s.Generation, s.Execution, s.DirectorSession = 1, active, "conversation"
	s.Agreements = []*v1.AgreeRequest{{DesignId: s.id, Repository: y.repo, Base: y.base, AuthorizeWork: true}}
	s.Environment = y.source(ctx, s)
	y.prerequisite(
		s,
		"configure environment for "+y.repo+" with owner control (activate host or approve project inputs)",
	)
	if err := y.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := y.upgrade(ctx, y.state(s.id)); err != nil {
		t.Fatal(err)
	}
	got := y.state(s.id)
	if got.Environment.GetRecipe().GetActivate() != hostTools || !got.Notices[0].Acknowledged {
		t.Fatalf("old configuration hold survived restart: %v", got.Environment)
	}
}

func TestUpgradeKeepsOtherEnvironmentHolds(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.steps = placementSteps(nil)
	ctx := t.Context()
	s := y.state("restore")
	s.Generation, s.Execution, s.DirectorSession = 1, active, "conversation"
	s.Agreements = []*v1.AgreeRequest{{DesignId: s.id, Repository: y.repo, Base: y.base, AuthorizeWork: true}}
	s.Environment = y.source(ctx, s)
	y.prerequisite(s, "restore the agreed project checkout")
	if err := y.upgrade(ctx, s); err != nil {
		t.Fatal(err)
	}
	if s.Environment.Version != "" || s.Notices[0].Acknowledged {
		t.Fatal("upgrade silently replaced a checkout recovery hold with host tools")
	}
}

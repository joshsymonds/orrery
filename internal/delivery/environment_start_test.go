package delivery

import (
	"os"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/workspace"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestUpgradeRejectsReplacementCheckout(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.steps = placementSteps(nil)
	ctx := t.Context()
	if err := workspace.Pin(ctx, y.repo, y.base); err != nil {
		t.Fatal(err)
	}
	// A second checkout may have independently agreed to the exact same base.
	parent := *y
	parent.repo = y.dir
	parent.git("clone", "--quiet", "--no-local", y.repo, y.repo+"-other")
	if err := workspace.Pin(ctx, y.repo+"-other", y.base); err != nil {
		t.Fatal(err)
	}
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
	old := y.repo + "-previous"
	if err := os.Rename(y.repo, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(y.repo+"-other", y.repo); err != nil {
		t.Fatal(err)
	}
	if err := y.upgrade(t.Context(), y.state("legacy")); err != nil {
		t.Fatal(err)
	}
	if got := y.state("legacy"); got.Environment.Version != "" || got.Environment.Status.Phase != waiting {
		t.Fatal("resumed work on a replacement checkout containing the agreed commit")
	}
}

func TestMissingProfilePointerHoldsDesign(t *testing.T) {
	y, prior := activationSource(t)
	if err := os.Remove(profilePath(y.root, sourceKey(prior.Environment))); err != nil {
		t.Fatal(err)
	}
	y.knownSources = nil // Recover from the surviving version after restart.
	next := y.environmentDesign("next", y.base)
	if next.Environment.Version != "" || next.Environment.Status.Phase != waiting || next.publishProfile != nil {
		t.Fatal("replaced a damaged approval with host tools")
	}
}

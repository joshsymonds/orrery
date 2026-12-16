package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// TestFleetR9_RecoverySeams checks the test seams the recovery work is built on: the judge the activated fleet rules
// with, the exercise fence that refuses without the controller's decision, the reviewed permission that refuses while
// nothing is bound, and the installed fixture defaults that every other test keeps.
func TestFleetR9_RecoverySeams(t *testing.T) {
	t.Run("judge selection", testRecoveryJudgeSelection)
	t.Run("absent decision refusal", testRecoveryAbsentDecision)
	t.Run("unbound reviewed permission refusal", testRecoveryUnboundReviewed)
	t.Run("installed fixture defaults", testRecoveryInstalledDefaults)
}

// testRecoveryJudgeSelection checks that a seam with no judge leaves the driver's rulings to the production default,
// and that an injected judge is the one the activated fleet rules with.
func testRecoveryJudgeSelection(t *testing.T) {
	if got := fleetRulingsOf(options{}); got != nil {
		t.Fatalf("no fleet runtime seam set rulings %+v, want the production default", got)
	}
	if got := fleetRulingsOf(options{fleetRuntime: &fleetRuntimeSeam{}}); got != nil {
		t.Fatalf("a seam with no judge set rulings %+v, want the ordinary Steps judge", got)
	}
	refused := errors.New("injected judge")
	called := false
	judge := func(context.Context, fleet.BoardPage, fleet.PageReader) (fleet.Batch, error) {
		called = true
		return fleet.Batch{}, refused
	}
	got := fleetRulingsOf(options{fleetRuntime: &fleetRuntimeSeam{judge: judge}})
	if got == nil || got.Judge == nil {
		t.Fatal("an injected judge was not selected for the activated fleet")
	}
	if _, err := got.Judge(t.Context(), fleet.BoardPage{}, nil); !errors.Is(err, refused) || !called {
		t.Fatalf("selected judge returned %v, want the injected judge's answer", err)
	}
}

// testRecoveryAbsentDecision checks that the exercise fence refuses with no controller decision, and that a fence is
// built once the decision is supplied, so the refusal is about the decision alone.
func testRecoveryAbsentDecision(t *testing.T) {
	state := ControllerState{FleetInstallation: enginehost.FleetInstallation{
		Clock: heldClock{at: time.Unix(1_800_000_000, 0)},
	}}
	operator := enginehost.ProofOperatorFence(func(
		context.Context, fleetproof.Intervention, func(enginehost.ProofOperatorRead) error,
	) error {
		return nil
	})
	fence, err := ProofServicePorts{Operator: operator}.exerciseFence(state, InstalledServices{})
	if !errors.Is(err, fleetproof.ErrUnavailable) || fence != nil {
		t.Fatalf("exercise fence without a decision = %v, %v; want the unavailable refusal", fence != nil, err)
	}
	decision := fleettransport.ActivityDecisionSource(func(
		context.Context, fleettransport.ActivityLease,
	) (fleettransport.ScopedDecision, error) {
		return fleettransport.ScopedDecision{}, errors.New("no decision supplied")
	})
	fence, err = ProofServicePorts{Operator: operator, Decision: decision}.exerciseFence(state, InstalledServices{})
	if err != nil || fence == nil {
		t.Fatalf("exercise fence with a decision = %v, %v; want a fence", fence != nil, err)
	}
}

// testRecoveryUnboundReviewed checks that ordinary work binds no reviewed permission, and that reviewed work is refused
// while no fixed reviewed binding exists, so a site never carries a permission it did not verify.
func testRecoveryUnboundReviewed(t *testing.T) {
	var site fleetinstall.SiteWork
	if err := site.BindFixedReviewed(fleettransport.OwnerEvidence{}, fleetinstall.DeploymentID{}); err != nil {
		t.Fatalf("ordinary work bound a reviewed permission: %v", err)
	}
	reviewed := fleettransport.OwnerEvidence{
		Reviewed:         &fleettransport.ReviewedPermission{},
		ReviewedRevision: strings.Repeat("a", 40),
	}
	err := site.BindFixedReviewed(reviewed, fleetinstall.DeploymentID{Generation: "generation"})
	if !errors.Is(err, fleettransport.ErrReviewedPermission) {
		t.Fatalf("reviewed work with no fixed reviewed binding = %v, want the reviewed permission refusal", err)
	}
}

// testRecoveryInstalledDefaults checks that the installed fixture keeps the run-test profile for both projects by
// default, and that a chosen profile reaches only the noncontroller project the fixture was given.
func testRecoveryInstalledDefaults(t *testing.T) {
	standard := newInstalledHome(t)
	if !installedProjectIs(standard, 0, defaultProfile()) || !installedProjectIs(standard, 1, defaultProfile()) {
		t.Fatal("the default installed fixture no longer declares the run-test profile for both projects")
	}
	custom := installedProfile{
		declaration: strings.Replace(
			installedDeclaration,
			`argv=["run-test"]`,
			`argv=["/usr/bin/env","go","run","./scripts/proofproject","run","go-whole"]`,
			1,
		),
		argv: []string{"/usr/bin/env", "go", "run", "./scripts/proofproject", "run", "go-whole"},
	}
	h := productionFixtureOn(t, newInstalledHomeWith(t, custom))
	if !installedProjectIs(h.installedHome, 0, defaultProfile()) || !installedProjectIs(h.installedHome, 1, custom) {
		t.Fatal("the chosen profile did not reach the noncontroller project alone")
	}
}

// installedProjectIs reports whether the project at index of the home's policy records the profile's declaration and
// argv.
func installedProjectIs(h *installedHome, index int, profile installedProfile) bool {
	projects := h.deployment.Projects
	return len(projects) > index && projects[index].DeclarationSHA256 == policyHash(profile.declaration) &&
		len(projects[index].Rules) == 1 && slices.Equal(projects[index].Rules[0].Argv, profile.argv)
}

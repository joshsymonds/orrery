package main

import (
	"errors"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// reviewedTransfer is the reviewed transfer the verified installed release grants for the policy fixture's print profile.
func reviewedTransfer() fleetinstall.TransferRule {
	return fleetinstall.TransferRule{
		Profile:   "print",
		Argv:      []string{"print", "proof"},
		Redaction: fleetinstall.RedactionLocal,
		Outputs: fleet.Outputs{
			Paths:    []string{"proof/result.json", "proof/member.txt", "proof/diagnostic.dump"},
			MaxBytes: 32,
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryReturn,
		},
		Uses: []ft.MaterialUse{ft.Code},
		Reviewed: &fleetinstall.ReviewedRoles{
			Result:     "proof/result.json",
			Members:    []string{"proof/member.txt"},
			Diagnostic: "proof/diagnostic.dump",
		},
	}
}

// TestFleetR9_ReviewedProjectRelease checks that a project-source origin maps reviewed outputs only when the
// independently verified installed release grants the identical transfer. The project's own rule never grants it alone.
func TestFleetR9_ReviewedProjectRelease(t *testing.T) {
	reviewed := reviewedTransfer()
	want, err := reviewed.ReviewedOutputs()
	if err != nil {
		t.Fatal(err)
	}
	// projectRule declares the reviewed rule in the working tree, lets enclose change the enclosing rule, and repins the
	// policy it carries.
	projectRule := func(
		t *testing.T,
		granted []fleetinstall.TransferRule,
		grantErr error,
		enclose func(*fleetinstall.Rule),
	) *policyFixture {
		t.Helper()
		f := newPolicyFixture(t, false)
		declared := reviewedTransfer()
		f.d.Projects[0].Rules[0].Transfer = &declared
		enclose(&f.d.Projects[0].Rules[0])
		policy, caps, pinErr := f.d.Pins()
		if pinErr != nil {
			t.Fatal(pinErr)
		}
		f.runtime.Pins.Policy, f.runtime.Pins.Capabilities = policy, caps
		f.granted, f.grantErr = granted, grantErr
		return f
	}
	project := func(t *testing.T, granted []fleetinstall.TransferRule, grantErr error) *policyFixture {
		t.Helper()
		return projectRule(t, granted, grantErr, func(*fleetinstall.Rule) {})
	}
	t.Run("granted-by-verified-release", func(t *testing.T) {
		f := project(t, []fleetinstall.TransferRule{reviewed}, nil)
		origin, readErr := f.services.origins(t.Context(), "press", f.repo)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !reflect.DeepEqual(origin.ReviewedOutputs, map[string][]ft.ReviewedOutput{"print": want}) {
			t.Fatalf("project reviewed outputs: %+v", origin.ReviewedOutputs)
		}
	})
	t.Run("missing-from-release", func(t *testing.T) {
		f := project(t, nil, nil)
		origin, readErr := f.services.origins(t.Context(), "press", f.repo)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if origin.ReviewedOutputs != nil {
			t.Fatalf("ungranted project mapped reviewed outputs: %+v", origin.ReviewedOutputs)
		}
	})
	t.Run("unverified-release", func(t *testing.T) {
		unverified := errors.New("installed release unverified")
		f := project(t, []fleetinstall.TransferRule{reviewed}, unverified)
		_, readErr := f.services.origins(t.Context(), "press", f.repo)
		if !errors.Is(readErr, unverified) {
			t.Fatalf("unverified release read: %v", readErr)
		}
	})
	t.Run("stale-argv", func(t *testing.T) {
		stale := reviewedTransfer()
		stale.Argv = []string{"print", "other"}
		f := project(t, []fleetinstall.TransferRule{stale}, nil)
		origin, readErr := f.services.origins(t.Context(), "press", f.repo)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if origin.ReviewedOutputs != nil {
			t.Fatalf("stale argv mapped reviewed outputs: %+v", origin.ReviewedOutputs)
		}
	})
	t.Run("mismatched-roles", func(t *testing.T) {
		swapped := reviewedTransfer()
		swapped.Reviewed = &fleetinstall.ReviewedRoles{
			Result:     "proof/result.json",
			Members:    []string{"proof/diagnostic.dump"},
			Diagnostic: "proof/member.txt",
		}
		f := project(t, []fleetinstall.TransferRule{swapped}, nil)
		origin, readErr := f.services.origins(t.Context(), "press", f.repo)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if origin.ReviewedOutputs != nil {
			t.Fatalf("mismatched roles mapped reviewed outputs: %+v", origin.ReviewedOutputs)
		}
	})
	// The granted transfer matches, but the enclosing rule names another profile, argv or report. Its transfer's
	// permission must not map, since the mapping is keyed by the rule's own profile.
	for _, tc := range []struct {
		name    string
		enclose func(*fleetinstall.Rule)
	}{
		{"mismatched-enclosing-profile", func(r *fleetinstall.Rule) { r.Profile = "other" }},
		{"mismatched-enclosing-argv", func(r *fleetinstall.Rule) { r.Argv = []string{"print", "other"} }},
		{"mismatched-enclosing-report", func(r *fleetinstall.Rule) { r.Report = "proof/member.txt" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := projectRule(t, []fleetinstall.TransferRule{reviewed}, nil, tc.enclose)
			origin, readErr := f.services.origins(t.Context(), "press", f.repo)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if origin.ReviewedOutputs != nil {
				t.Fatalf("%s mapped reviewed outputs: %+v", tc.name, origin.ReviewedOutputs)
			}
		})
	}
}

// TestFleetR9_ReviewedOutputsAgreeWithRule checks that an installed rule maps reviewed outputs only when its transfer names
// the rule's own profile, argv and report. A disagreeing rule refuses the origin instead of mapping under the wrong profile.
func TestFleetR9_ReviewedOutputsAgreeWithRule(t *testing.T) {
	agreeing := func() fleetinstall.Rule {
		transfer := reviewedTransfer()
		return fleetinstall.Rule{Profile: "print", Argv: []string{"print", "proof"}, Transfer: &transfer}
	}
	if _, err := reviewedOutputs([]fleetinstall.Rule{agreeing()}); err != nil {
		t.Fatalf("agreeing rule refused: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*fleetinstall.Rule)
	}{
		{"profile", func(r *fleetinstall.Rule) { r.Profile = "other" }},
		{"argv", func(r *fleetinstall.Rule) { r.Argv = []string{"print", "other"} }},
		{"report", func(r *fleetinstall.Rule) { r.Report = "proof/member.txt" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := agreeing()
			tc.mutate(&rule)
			if outputs, err := reviewedOutputs([]fleetinstall.Rule{rule}); err == nil {
				t.Fatalf("disagreeing %s mapped reviewed outputs: %+v", tc.name, outputs)
			}
		})
	}
}

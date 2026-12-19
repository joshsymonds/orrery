package main

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Only the private ordinary controller installs the integrated release review. A normal controller keeps its own
// release judgment.
func TestReleaseReviewOnlyInThePrivateController(t *testing.T) {
	t.Parallel()
	h := &sessionHost{proofRuns: &enginehost.ProofCoordinator{}}
	h.installReleaseReview(&productionStages{}, nil)
	if installed := h.proofRuns.Release != nil; installed != ordinary.Enabled() {
		t.Fatalf("release review installed=%t, private delivery enabled=%t", installed, ordinary.Enabled())
	}
}

// The review judges only release claims under the activation's own actor, before reading anything.
func TestReleaseReviewRefusesOtherAuthority(t *testing.T) {
	t.Parallel()
	release, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "director", Authority: "pin", Change: "c", Node: "release", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	claims := []enginehost.ReleaseClaim{{}}
	for name, auth := range map[string]proof.RunAuthority{
		"another stage": authorityFor(proof.StageKey{Activation: release, Stage: "fulfillment"}, "director"),
		"another actor": authorityFor(proof.StageKey{Activation: release, Stage: "release"}, "someone"),
		"no activation": authorityFor(proof.StageKey{Stage: "release"}, "director"),
	} {
		// No store is installed: any read would fail differently.
		r := &releaseReview{stages: &productionStages{}}
		if _, err := r.JudgeRelease(t.Context(), auth, claims); !errors.Is(err, proof.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r := &releaseReview{stages: &productionStages{}}
	auth := authorityFor(proof.StageKey{Activation: release, Stage: "release"}, "director")
	if _, err := r.JudgeRelease(t.Context(), auth, nil); !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("judged an empty release review: %v", err)
	}
}

func authorityFor(key proof.StageKey, actor string) proof.RunAuthority {
	var auth proof.RunAuthority
	auth.Access.Principal.ID = actor
	auth.Access.Stage = key
	return auth
}

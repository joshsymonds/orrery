package main

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// TestProductionStageScopedRecovery drives the resume and retirement paths over a real reservation. Resume and
// retirement read only the stage or activation they were given, and an invalid target is still refused.
func TestProductionStageScopedRecovery(t *testing.T) {
	p, pin, stages, policy := proofProductionFixture(t)
	ctx := t.Context()
	row := activationChange(t, p, pin, stages)
	req := selectProductionHead(t, p, row, row.Base, row.Base, row.StoredBase)
	var binding proof.StageBinding
	for _, b := range policy.Bindings {
		if b.Stage == "release" {
			binding = b
		}
	}
	plan, key := prepareProductionRelease(t, p, req, binding)
	a := plan.Authority
	a.Access.Stage = key
	completeProductionProof(t, p, a, plan, binding, pin)

	if err := p.resumeBinding(ctx, a); err != nil {
		t.Fatalf("resume of the reserved stage: %v", err)
	}
	noIsolation := a
	noIsolation.Isolation = ""
	if err := p.resumeBinding(ctx, noIsolation); !errors.Is(err, proof.ErrInvalid) {
		t.Fatalf("resume without isolation: %v", err)
	}
	foreignStage := a
	foreignStage.Access.Stage.Stage = "missing"
	if err := p.resumeBinding(ctx, foreignStage); !errors.Is(err, proof.ErrInvalid) {
		t.Fatalf("resume of a stage outside the pin: %v", err)
	}
	if err := p.InvalidateStage(ctx, a, key.Activation, "candidate replaced"); err != nil {
		t.Fatal(err)
	}
	remaining, err := p.st.StageRunAuthorities(ctx)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("retired memberships %v: %v", remaining, err)
	}
}

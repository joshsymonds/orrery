package fleettransport

import (
	"testing"
)

// TestFleetR9_WorkspaceCarriesIndependentPermission proves that the workspace an
// attempt installs from is built by the production ownedAttempt.workspace from
// the Authority's policy, so approved reviewed material verifies there, while
// ordinary work and missing or tampered authorization stay refused.
func TestFleetR9_WorkspaceCarriesIndependentPermission(t *testing.T) {
	ctx := t.Context()

	t.Run("approved-work-verifies-through-workspace", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		permission := reviewedPermissionOf(t, binding)
		policy := ws.Policy
		policy.Reviewed = binding
		policy.ReviewedPermission = &permission
		a := &ownedAttempt{owner: Ownership{Plan: ws.Plan, Root: ws.Root}}
		got := a.workspace(policy)
		if got.Reviewed == nil || *got.Reviewed != permission {
			t.Fatal("approved workspace did not carry the authority's permission")
		}
		_, reviewed, err := verifyReviewedMaterial(got, blobs)
		isoMust(t, err)
		if !reviewed {
			t.Fatal("approved workspace verified as ordinary work")
		}
		if _, err := NewInstaller().Install(ctx, got, blobs); err != nil {
			t.Fatalf("approved workspace refused by the installer: %v", err)
		}
	})

	t.Run("ordinary-work-verifies-without-permission", func(t *testing.T) {
		fx := fixtureSource(t, "")
		bindSource(t, &fx)
		plan, _, err := sourceTestBuilder().Build(ctx, fx.execution, fx.access)
		sourceOK(t, err)
		a := &ownedAttempt{owner: Ownership{Plan: plan, Root: t.TempDir()}}
		got := a.workspace(fx.access.Policy)
		if got.Reviewed != nil {
			t.Fatal("ordinary workspace carries a reviewed permission")
		}
		_, reviewed, err := verifyReviewedMaterial(got, sourceBlobs{})
		isoMust(t, err)
		if reviewed {
			t.Fatal("ordinary work verified as reviewed")
		}
	})

	t.Run("missing-or-tampered-authorization-refused", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		approved := reviewedPermissionOf(t, binding)
		cases := map[string]func(p *Policy){
			"missing-permission": func(p *Policy) { p.ReviewedPermission = nil },
			"tampered-tool-closure": func(p *Policy) {
				perm := approved
				perm.Tool.ClosureSHA256 = fixtureHash("other closure")
				p.ReviewedPermission = &perm
			},
			"tampered-transfer": func(p *Policy) {
				perm := approved
				perm.Transfer = fixtureHash("other transfer")
				p.ReviewedPermission = &perm
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				permission := approved
				policy := ws.Policy
				policy.Reviewed = binding
				policy.ReviewedPermission = &permission
				mutate(&policy)
				a := &ownedAttempt{owner: Ownership{Plan: ws.Plan, Root: ws.Root}}
				if _, _, err := verifyReviewedMaterial(a.workspace(policy), blobs); err == nil {
					t.Fatal("reviewed material verified without valid authorization")
				}
			})
		}
	})

	t.Run("workspace-holds-a-snapshot", func(t *testing.T) {
		ws, _, binding := reviewedTransfer(t)
		permission := reviewedPermissionOf(t, binding)
		wantProof := permission.Proof
		policy := ws.Policy
		policy.Reviewed = binding
		policy.ReviewedPermission = &permission
		a := &ownedAttempt{owner: Ownership{Plan: ws.Plan, Root: ws.Root}}
		got := a.workspace(policy)
		if got.Reviewed == nil {
			t.Fatal("workspace did not carry the authority's permission")
		}
		if got.Reviewed == policy.ReviewedPermission {
			t.Fatal("workspace aliases the authority's permission")
		}
		policy.ReviewedPermission.Proof++
		if got.Reviewed.Proof != wantProof {
			t.Fatal("later authority mutation reached the workspace")
		}
		got.Reviewed.Deployment = "mutated"
		if policy.ReviewedPermission.Deployment == "mutated" {
			t.Fatal("workspace mutation reached the authority's permission")
		}
	})
}

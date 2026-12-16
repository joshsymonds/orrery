package fleettransport

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
)

// rehydrateCase is the destination's view of an approved attempt with no
// preloaded private binding: only the independent permission, the locally
// released output mapping, the verified blobs, the grant and the approved revision.
func rehydrateCase(t *testing.T) (Workspace, sourceBlobs, Grant, string, ReviewedPermission) {
	t.Helper()
	ws, blobs, binding := reviewedTransfer(t)
	permission := reviewedPermissionOf(t, binding)
	ws.Policy.Reviewed = nil
	ws.Policy.ReviewedPermission = nil
	ws.Policy.ReviewedOutputs = slices.Clone(binding.Outputs)
	ws.Reviewed = &permission
	return ws, blobs, Grant{Request: proto.CloneOf(binding.Request.Message)}, binding.Source.Revision, permission
}

// reconstructReviewedBinding verifies the blobs and rebuilds the approved binding
// from the destination's own authority. Only tests call it: production rebuilds
// over material it has already verified during install.
func reconstructReviewedBinding(
	ws Workspace, blobs sourceBlobs, grant Grant, revision string,
) (*ReviewedBinding, error) {
	if ws.Reviewed == nil {
		return nil, ErrReviewedPermission
	}
	material, reviewed, err := verifyReviewedMaterial(ws, blobs)
	if err != nil {
		return nil, err
	}
	if !reviewed {
		return nil, ErrReviewed
	}
	return rebuildReviewedBinding(ws, material, grant, revision)
}

// TestFleetR9_ReviewedRehydrate proves the destination rebuilds the complete
// approved binding after receipt from authenticated permission, not from private
// binding bytes, and refuses every substitution, stale or missing authority.
func TestFleetR9_ReviewedRehydrate(t *testing.T) {
	t.Run("permission-only-rebuilds-binding", func(t *testing.T) {
		ws, blobs, grant, revision, permission := rehydrateCase(t)
		if ws.Policy.Reviewed != nil {
			t.Fatal("destination was given a preloaded private binding")
		}
		got, err := reconstructReviewedBinding(ws, blobs, grant, revision)
		isoMust(t, err)
		if !permission.Matches(got) {
			t.Fatal("rebuilt binding does not match the independent permission")
		}
		if err := got.Authorize(grant, ws.Plan.Fence, &permission); err != nil {
			t.Fatalf("rebuilt binding refused by Authorize: %v", err)
		}
		exchange, _, err := got.Encoded()
		isoMust(t, err)
		if !proto.Equal(exchange, ws.Plan.Manifest.GetReviewed()) {
			t.Fatal("rebuilt binding does not reproduce the manifest descriptor exactly")
		}
		if got.Source.Revision != revision || got.Request.RequestID != ws.Plan.Fence.GetRequestId() ||
			got.Request.AttemptID != ws.Plan.Fence.GetAttemptId() {
			t.Fatal("rebuilt binding names a different revision or attempt than approved")
		}
	})

	t.Run("refuses-substitution-stale-and-missing-authority", func(t *testing.T) {
		cases := map[string]func(ws *Workspace, grant *Grant, revision *string, permission *ReviewedPermission, blobs sourceBlobs){
			"missing-permission": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				ws.Reviewed = nil
			},
			"absent-released-mapping": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				ws.Policy.ReviewedOutputs = nil
			},
			"mapping-digest-mismatch": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				outputs := slices.Clone(ws.Policy.ReviewedOutputs)
				outputs[0].MaxBytes++
				ws.Policy.ReviewedOutputs = outputs
			},
			"missing-grant-request": func(_ *Workspace, grant *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				grant.Request = nil
			},
			"grant-request-other-id": func(_ *Workspace, grant *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				grant.Request = proto.CloneOf(grant.Request)
				grant.Request.RequestId = "substituted-request"
			},
			"other-approved-revision": func(_ *Workspace, _ *Grant, revision *string, _ *ReviewedPermission, _ sourceBlobs) {
				*revision = strings.Repeat("9", 40)
			},
			"stale-attempt": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				ws.Plan.Fence = proto.CloneOf(ws.Plan.Fence)
				ws.Plan.Fence.AttemptId = "stale-attempt"
			},
			"tampered-tool-closure": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				ws.Reviewed.Tool.ClosureSHA256 = fixtureHash("other closure")
			},
			"tampered-transfer": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, _ sourceBlobs) {
				ws.Reviewed.Transfer = fixtureHash("other transfer")
			},
			"missing-recipe-blob": func(ws *Workspace, _ *Grant, _ *string, _ *ReviewedPermission, blobs sourceBlobs) {
				delete(blobs, ws.Plan.Manifest.GetReviewed().GetRequest().GetSha256())
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				ws, blobs, grant, revision, permission := rehydrateCase(t)
				mutate(&ws, &grant, &revision, &permission, blobs)
				if _, err := reconstructReviewedBinding(ws, blobs, grant, revision); err == nil {
					t.Fatal("reviewed binding rebuilt without valid authority")
				}
			})
		}
	})
}

// openCounts records every blob open, so a test can prove each digest is read once.
type openCounts struct {
	sourceBlobs
	opens map[string]int
}

func (c *openCounts) Open(ctx context.Context, digest string) (io.ReadCloser, error) {
	c.opens[digest]++
	return c.sourceBlobs.Open(ctx, digest)
}

// TestFleetR9_ReviewedInstallRebuild proves the installer rebuilds the approved
// binding from the verified input Authorize captured, compares any preloaded
// binding for exact agreement without replacing it, and refuses input or
// mappings that do not reproduce the approved binding.
func TestFleetR9_ReviewedInstallRebuild(t *testing.T) {
	t.Run("installer-rebuilds-from-verified-input", func(t *testing.T) {
		ws, blobs, grant, revision, _ := rehydrateCase(t)
		ws.Policy.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: revision}
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		isoMust(t, err)
		got := installed.Workspace.Policy.Reviewed
		if got == nil {
			t.Fatal("installed workspace carries no rebuilt approved binding")
		}
		exchange, _, err := got.Encoded()
		isoMust(t, err)
		if !proto.Equal(exchange, ws.Plan.Manifest.GetReviewed()) {
			t.Fatal("rebuilt binding does not reproduce the manifest descriptor")
		}
	})

	t.Run("exact-preloaded-binding-kept", func(t *testing.T) {
		ws, blobs, grant, revision, _ := rehydrateCase(t)
		preloaded, err := reconstructReviewedBinding(ws, blobs, grant, revision)
		isoMust(t, err)
		ws.Policy.Reviewed = preloaded
		ws.Policy.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: revision}
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		isoMust(t, err)
		if installed.Workspace.Policy.Reviewed != preloaded {
			t.Fatal("exact preloaded binding was replaced")
		}
	})

	t.Run("mismatched-preloaded-binding-refused", func(t *testing.T) {
		ws, blobs, grant, revision, _ := rehydrateCase(t)
		rebuilt, err := reconstructReviewedBinding(ws, blobs, grant, revision)
		isoMust(t, err)
		ws.Policy.Reviewed = substituted(rebuilt, func(b *ReviewedBinding) { b.Deployment = "other-deployment" })
		ws.Policy.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: revision}
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("installer accepted a preloaded binding that disagrees with the verified input")
		}
	})

	t.Run("refuses-unverified-input", func(t *testing.T) {
		cases := map[string]func(ws *Workspace, grant *Grant, revision *string){
			"changed-approved-revision": func(_ *Workspace, _ *Grant, revision *string) {
				*revision = strings.Repeat("9", 40)
			},
			"missing-approved-revision": func(_ *Workspace, _ *Grant, revision *string) { *revision = "" },
			"missing-grant-request":     func(_ *Workspace, grant *Grant, _ *string) { grant.Request = nil },
			"mapping-digest-mismatch": func(ws *Workspace, _ *Grant, _ *string) {
				outputs := slices.Clone(ws.Policy.ReviewedOutputs)
				outputs[0].MaxBytes++
				ws.Policy.ReviewedOutputs = outputs
			},
			"missing-permission": func(ws *Workspace, _ *Grant, _ *string) { ws.Reviewed = nil },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				ws, blobs, grant, revision, _ := rehydrateCase(t)
				mutate(&ws, &grant, &revision)
				ws.Policy.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: revision}
				if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
					t.Fatal("installer accepted a binding rebuilt from unverified input")
				}
			})
		}
	})

	// Reviewed material with verified install input must be refused before any
	// workspace is materialized when the independent permission or the released
	// output ceiling is missing. Nothing is installed silently without a binding.
	t.Run("refuses-reviewed-install-without-permission-or-ceiling", func(t *testing.T) {
		cases := map[string]func(ws *Workspace){
			"no-released-ceiling":       func(ws *Workspace) { ws.Policy.ReviewedOutputs = nil },
			"no-independent-permission": func(ws *Workspace) { ws.Reviewed = nil },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				ws, blobs, grant, revision, _ := rehydrateCase(t)
				mutate(&ws)
				ws.Policy.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: revision}
				if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
					t.Fatal("reviewed install proceeded without its permission and released ceiling")
				}
				entries, err := os.ReadDir(ws.Root)
				if err != nil || len(entries) != 0 {
					t.Fatalf("workspace materialized before refusal: entries=%d err=%v", len(entries), err)
				}
			})
		}
	})

	t.Run("installer-opens-each-blob-once", func(t *testing.T) {
		ws, blobs, grant, revision, _ := rehydrateCase(t)
		ws.Policy.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: revision}
		counted := &openCounts{sourceBlobs: blobs, opens: map[string]int{}}
		_, err := NewInstaller().Install(t.Context(), ws, counted)
		isoMust(t, err)
		for digest, n := range counted.opens {
			if n > 1 {
				t.Fatalf("blob %s opened %d times", digest, n)
			}
		}
	})
}

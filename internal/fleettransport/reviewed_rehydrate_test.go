package fleettransport

import (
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

package fleettransport

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// approvedSourceBinding approves the authenticated code tree that the ordinary
// build of this fixture resolved, for the exact grant, attempt and tool.
func approvedSourceBinding(t *testing.T, fx sourceFixture, ordinary *wire.Manifest) *ReviewedBinding {
	t.Helper()
	source := ReviewedSource{Revision: ordinary.GetPins().GetCodeRevision().GetCommit()}
	for _, file := range ordinary.GetCode() {
		source.Files = append(source.Files, ReviewedFile{
			Path:      file.GetPath(),
			Mode:      file.GetMode() & 0o777,
			SHA256:    file.GetContent().GetSha256(),
			SizeBytes: file.GetContent().GetSizeBytes(),
		})
	}
	slices.SortFunc(source.Files, func(a, b ReviewedFile) int { return strings.Compare(a.Path, b.Path) })
	grant := fx.execution.Grant
	return &ReviewedBinding{
		Version:    ReviewedVersion,
		Source:     source,
		Candidate:  strings.Repeat("a", 40),
		Proof:      3,
		Deployment: "deploy-7",
		Request: ReviewedRequest{
			RequestID: grant.Request.GetRequestId(),
			AttemptID: grant.Attempt.GetRecordId(),
			Message:   proto.CloneOf(grant.Request),
		},
		Tool: ReviewedTool{
			Entry:         fx.access.Policy.Tool.Entry,
			LockSHA256:    fx.access.Policy.Tool.LockSHA256,
			ClosureSHA256: fx.access.Policy.Tool.ClosureSHA256,
		},
		Outputs: []ReviewedOutput{{
			Path:     "out/report.xml",
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/report.xml",
		}},
	}
}

func TestFleetR9_ReviewedMaterial(t *testing.T) {
	t.Run("source-builder-attaches-approved-descriptor", func(t *testing.T) {
		fx := fixtureSource(t, "")
		bindSource(t, &fx)
		ordinary, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
		sourceOK(t, err)

		binding := approvedSourceBinding(t, fx, ordinary.Manifest)
		exchange, _, err := binding.Encoded()
		sourceOK(t, err)

		exec := fx.execution
		exec.Reviewed = binding
		plan, _, err := sourceTestBuilder().Build(t.Context(), exec, fx.access)
		sourceOK(t, err)
		if !proto.Equal(plan.Manifest.GetReviewed(), exchange) {
			t.Fatal("builder did not attach the exact approved descriptor")
		}
		digest, err := ManifestSHA256(plan.Manifest)
		sourceOK(t, err)
		if plan.Fence.GetManifestSha256() != digest {
			t.Fatal("fence does not bind the manifest carrying the descriptor")
		}
	})

	t.Run("source-builder-refuses-unauthenticated-tree", func(t *testing.T) {
		fx := fixtureSource(t, "")
		bindSource(t, &fx)
		ordinary, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
		sourceOK(t, err)

		binding := approvedSourceBinding(t, fx, ordinary.Manifest)
		binding.Source.Files[0].SHA256 = fixtureHash("substituted")
		exec := fx.execution
		exec.Reviewed = binding
		if _, _, err := sourceTestBuilder().Build(t.Context(), exec, fx.access); err == nil {
			t.Fatal("builder accepted a reviewed tree that differs from the authenticated code tree")
		}
	})
}

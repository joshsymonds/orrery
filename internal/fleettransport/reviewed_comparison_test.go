package fleettransport

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedFilesOf is the reviewed file list of one authenticated tree, sorted by path.
func reviewedFilesOf(files []*wire.File) []ReviewedFile {
	out := make([]ReviewedFile, 0, len(files))
	for _, file := range files {
		out = append(out, ReviewedFile{
			Path:      file.GetPath(),
			Mode:      file.GetMode() & 0o777,
			SHA256:    file.GetContent().GetSha256(),
			SizeBytes: file.GetContent().GetSizeBytes(),
		})
	}
	slices.SortFunc(out, func(a, b ReviewedFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// comparisonBinding approves the earlier comparison base that the ordinary build
// authenticated, under the base commit it names, file for file.
func comparisonBinding(t *testing.T, fx sourceFixture, ordinary *wire.Manifest) *ReviewedBinding {
	t.Helper()
	binding := approvedSourceBinding(t, fx, ordinary)
	cmp := ordinary.GetComparison()
	if cmp == nil {
		t.Fatal("ordinary build carries no comparison")
	}
	binding.Source = ReviewedSource{Revision: cmp.GetBase().GetCommit(), Files: reviewedFilesOf(cmp.GetBaseFiles())}
	return binding
}

// withApproval returns the fixture with the binding and its independently derived
// permission set on both the execution and the access.
func withApproval(t *testing.T, fx sourceFixture, binding *ReviewedBinding) sourceFixture {
	t.Helper()
	permission := reviewedPermissionOf(t, binding)
	fx.execution.Reviewed = binding
	fx.access.Reviewed = &permission
	return fx
}

// comparisonFixture returns the fixture with the ordinary build of its candidate,
// after checking that the comparison base really differs from the candidate.
func comparisonFixture(t *testing.T) (sourceFixture, *wire.Manifest) {
	t.Helper()
	fx := fixtureSource(t, "")
	bindSource(t, &fx)
	ordinary, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
	sourceOK(t, err)
	cmp := ordinary.Manifest.GetComparison()
	if cmp == nil || cmp.GetBase().GetCommit() != fx.base || cmp.GetBase().GetCommit() == fx.head {
		t.Fatal("fixture has no earlier comparison base distinct from the candidate")
	}
	if indexSource(cmp.GetBaseFiles()).digest() == indexSource(ordinary.Manifest.GetCode()).digest() {
		t.Fatal("fixture comparison base has the candidate's files")
	}
	return fx, ordinary.Manifest
}

// comparisonTransfer runs the real source build and transfer for an approved
// comparison binding, then delivers the reviewed blobs and the permission.
func comparisonTransfer(t *testing.T) (Workspace, sourceBlobs, *ReviewedBinding) {
	t.Helper()
	fx, manifest := comparisonFixture(t)
	binding := comparisonBinding(t, fx, manifest)
	approved := withApproval(t, fx, binding)
	ws, blobs := approved.transfer(t)
	_, exact, err := binding.Encoded()
	sourceOK(t, err)
	for digest, data := range exact {
		blobs[digest] = data
	}
	ws.Reviewed = permissionPtr(reviewedPermissionOf(t, binding))
	return ws, blobs, binding
}

func TestFleetR9_ReviewedComparison(t *testing.T) {
	t.Run("builder-attaches-authentic-comparison", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		binding := comparisonBinding(t, fx, ordinary)
		exchange, _, err := binding.Encoded()
		sourceOK(t, err)
		approved := withApproval(t, fx, binding)
		plan, _, err := sourceTestBuilder().Build(t.Context(), approved.execution, approved.access)
		sourceOK(t, err)
		if !proto.Equal(plan.Manifest.GetReviewed(), exchange) {
			t.Fatal("builder did not attach the exact approved comparison descriptor")
		}
		if !proto.Equal(plan.Manifest.GetPins().GetCodeRevision(), ordinary.GetPins().GetCodeRevision()) {
			t.Fatal("reviewed comparison changed the candidate code revision")
		}
		digest, err := ManifestSHA256(plan.Manifest)
		sourceOK(t, err)
		if plan.Fence.GetManifestSha256() != digest {
			t.Fatal("fence does not bind the manifest carrying the comparison descriptor")
		}
	})

	t.Run("destination-accepts-authentic-comparison-source", func(t *testing.T) {
		ws, blobs, binding := comparisonTransfer(t)
		exchange, exact, err := binding.Encoded()
		sourceOK(t, err)
		source, err := reviewedSourceBlob(ws.Plan.Manifest, blobs)
		sourceOK(t, err)
		if !bytes.Equal(source, exact[exchange.GetSource().GetSha256()]) {
			t.Fatal("destination did not verify the exact approved comparison source")
		}
	})

	t.Run("relabelled-candidate-bytes-refused", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		binding := comparisonBinding(t, fx, ordinary)
		// Keep the base revision, but present the candidate's own files as the base.
		binding.Source.Files = reviewedFilesOf(ordinary.GetCode())
		exec := withApproval(t, fx, binding)
		_, _, err := sourceTestBuilder().Build(t.Context(), exec.execution, exec.access)
		if !errors.Is(err, errSource) {
			t.Fatalf("builder error %v, want refusal of candidate bytes under the base revision", err)
		}
	})

	t.Run("swapped-contents-and-revision-refused", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		binding := comparisonBinding(t, fx, ordinary)
		// The candidate revision carries the base's files, the reverse of a relabel.
		binding.Source.Revision = fx.head
		exec := withApproval(t, fx, binding)
		_, _, err := sourceTestBuilder().Build(t.Context(), exec.execution, exec.access)
		if !errors.Is(err, errSource) {
			t.Fatalf("builder error %v, want refusal of base files under the candidate revision", err)
		}
	})

	t.Run("missing-approval-reads-nothing", func(t *testing.T) {
		fx, ordinary := comparisonFixture(t)
		binding := comparisonBinding(t, fx, ordinary)
		fx.execution.Reviewed = binding
		fx.access.Reviewed = nil
		builder, snaps := countingBuilder()
		if _, _, err := builder.Build(t.Context(), fx.execution, fx.access); !errors.Is(err, ErrReviewedPermission) {
			t.Fatalf("builder error %v, want reviewed permission refusal", err)
		}
		if snaps.reads != 0 {
			t.Fatalf("builder read %d source snapshots before the permission was checked", snaps.reads)
		}
	})

	t.Run("destination-refuses-altered-comparison", func(t *testing.T) {
		ws, blobs, _ := comparisonTransfer(t)
		if _, err := reviewedSourceBlob(ws.Plan.Manifest, blobs); err != nil {
			t.Fatalf("approved comparison refused before tampering: %v", err)
		}
		ws.Plan.Manifest.Comparison.BaseFiles[0].Path = "renamed.go"
		if _, err := reviewedSourceBlob(ws.Plan.Manifest, blobs); err == nil {
			t.Fatal("destination accepted a comparison descriptor over an altered base file")
		}
	})

	t.Run("destination-refuses-relabelled-base-commit", func(t *testing.T) {
		ws, blobs, _ := comparisonTransfer(t)
		ws.Plan.Manifest.Comparison.Base.Commit = strings.Repeat("9", 40)
		if _, err := reviewedSourceBlob(ws.Plan.Manifest, blobs); err == nil {
			t.Fatal("destination accepted a comparison descriptor under another base commit")
		}
	})

	t.Run("destination-refuses-missing-permission", func(t *testing.T) {
		ws, blobs, _ := comparisonTransfer(t)
		ws.Reviewed = nil
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("destination installed a comparison descriptor with no permission")
		}
	})
}

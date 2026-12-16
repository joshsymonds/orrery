package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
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
		Reporter:   strings.Repeat("c", 64),
		Selection:  strings.Repeat("e", 64),
		Request: ReviewedRequest{
			RequestID: grant.Request.GetRequestId(),
			AttemptID: grant.Attempt.GetRecordId(),
			Message:   proto.CloneOf(grant.Request),
			Recipe:    reviewedRecipe(),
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
			MaxBytes: 1 << 20,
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
		permission := reviewedPermissionOf(t, binding)
		fx.access.Reviewed = &permission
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
		// The permission is derived from the substituted binding, so only the tree check can refuse it.
		permission := reviewedPermissionOf(t, binding)
		fx.access.Reviewed = &permission
		if _, _, err := sourceTestBuilder().Build(t.Context(), exec, fx.access); !errors.Is(err, errSource) {
			t.Fatalf("builder error %v, want tree refusal", err)
		}
	})

	t.Run("receiver-accepts-reviewed-uploads", func(t *testing.T) {
		binding := reviewedBinding()
		exchange, blobs, err := binding.Encoded()
		sourceOK(t, err)
		root := filepath.Join(t.TempDir(), "install")
		sourceOK(t, os.MkdirAll(filepath.Join(filepath.Dir(root), "upload"), 0o700))
		uploads, err := uploadsFor(Ownership{Root: root, Plan: Plan{Manifest: &wire.Manifest{Reviewed: exchange}}})
		sourceOK(t, err)
		for digest, data := range blobs {
			if err := uploads.put(&wire.Chunk{Sha256: digest, Data: data}); err != nil {
				t.Fatalf("rooted receiver refused reviewed upload: %v", err)
			}
		}
	})

	t.Run("receiver-refuses-conflicting-reuse", func(t *testing.T) {
		binding := reviewedBinding()
		exchange, _, err := binding.Encoded()
		sourceOK(t, err)
		// The same digest used by an ordinary file with a different size is refused.
		manifest := &wire.Manifest{
			Reviewed: exchange,
			Code: []*wire.File{{Path: "x", Content: &wire.Blob{
				Sha256: exchange.GetSource().GetSha256(), SizeBytes: exchange.GetSource().GetSizeBytes() + 1,
			}}},
		}
		ownership := Ownership{Root: filepath.Join(t.TempDir(), "install"), Plan: Plan{Manifest: manifest}}
		if _, err := uploadsFor(ownership); err == nil {
			t.Fatal("receiver accepted one digest with two sizes")
		}
	})

	t.Run("workspace-receives-reviewed-blobs", func(t *testing.T) {
		binding := reviewedBinding()
		exchange, blobs, err := binding.Encoded()
		sourceOK(t, err)
		manifest := &wire.Manifest{Reviewed: exchange}
		got, err := receiveSource(t.Context(), manifest, memBlobs(blobs))
		sourceOK(t, err)
		for digest, data := range blobs {
			if !bytes.Equal(got[digest], data) {
				t.Fatal("workspace did not receive the exact reviewed blob")
			}
		}
		if _, err := receiveSource(t.Context(), manifest, memBlobs{}); err == nil {
			t.Fatal("workspace accepted a reviewed descriptor without its blobs")
		}
	})

	t.Run("installer-installs-approved-material", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		ws.Reviewed = permissionPtr(reviewedPermissionOf(t, binding))
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		sourceOK(t, err)
		exchange, exact, err := binding.Encoded()
		sourceOK(t, err)
		if installed.Reviewed == nil || installed.Reviewed.Root != installed.Reports {
			t.Fatal("installed reviewed layout is not rooted at the reporter root")
		}
		if err := binding.CheckLayout(*installed.Reviewed); err != nil {
			t.Fatalf("installed layout does not hold every approved output: %v", err)
		}
		requireFile(t, filepath.Join(installed.ReviewerRoot, "source.json"), exact[exchange.GetSource().GetSha256()])
		requireFile(t, installed.RequestFile, exact[exchange.GetRequest().GetSha256()])
		if filepath.Dir(installed.ReviewerRoot) == installed.Reports || installed.ReviewerRoot == installed.Tree {
			t.Fatal("reviewer root is not separate from the reporter root or the candidate tree")
		}
	})

	t.Run("installer-refuses-without-independent-permission", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("installer installed reviewed material with no permission")
		}
		mismatched := reviewedPermissionOf(t, binding)
		mismatched.Tool.ClosureSHA256 = fixtureHash("other closure")
		ws.Reviewed = permissionPtr(mismatched)
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("installer accepted a permission for a different tool closure")
		}
	})

	t.Run("installer-refuses-tree-that-differs-from-descriptor", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		ws.Reviewed = permissionPtr(reviewedPermissionOf(t, binding))
		if _, _, err := verifyReviewedMaterial(ws, blobs); err != nil {
			t.Fatalf("approved material refused before tampering: %v", err)
		}
		ws.Plan.Manifest.Code[0].Path = "renamed.go"
		if _, _, err := verifyReviewedMaterial(ws, blobs); err == nil {
			t.Fatal("installer accepted a reviewed descriptor over a renamed file")
		}
	})

	t.Run("installer-refuses-request-for-another-fence", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		ws.Reviewed = permissionPtr(reviewedPermissionOf(t, binding))
		if _, _, err := verifyReviewedMaterial(ws, blobs); err != nil {
			t.Fatalf("approved material refused for its own fence: %v", err)
		}
		ws.Plan.Fence = proto.CloneOf(ws.Plan.Fence)
		ws.Plan.Fence.RequestId = "other-request"
		if _, _, err := verifyReviewedMaterial(ws, blobs); err == nil {
			t.Fatal("installer accepted a private request for a different fence")
		}
	})

	t.Run("installer-refuses-permission-without-request", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		permission := reviewedPermissionOf(t, binding)
		permission.Request = ""
		ws.Reviewed = permissionPtr(permission)
		if _, _, err := verifyReviewedMaterial(ws, blobs); err == nil {
			t.Fatal("installer accepted a permission that names no Warden request")
		}
	})

	t.Run("installer-refuses-permission-for-another-request", func(t *testing.T) {
		ws, blobs, binding := reviewedTransfer(t)
		permission := reviewedPermissionOf(t, binding)
		permission.Request = "other-request"
		ws.Reviewed = permissionPtr(permission)
		if _, _, err := verifyReviewedMaterial(ws, blobs); err == nil {
			t.Fatal("installer accepted a permission for another Warden request")
		}
	})

	t.Run("ordinary-work-has-no-reviewed-material", func(t *testing.T) {
		fx := fixtureSource(t, "")
		bindSource(t, &fx)
		ordinary, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
		sourceOK(t, err)
		ws, blobs := fx.transfer(t)
		material, present, err := verifyReviewedMaterial(ws, blobs)
		if present || err != nil || material.source != nil || material.request != nil {
			t.Fatalf("ordinary work reported reviewed material: present=%t err=%v", present, err)
		}
		ws.Reviewed = permissionPtr(reviewedPermissionOf(t, approvedSourceBinding(t, fx, ordinary.Manifest)))
		if _, _, err := verifyReviewedMaterial(ws, blobs); err == nil {
			t.Fatal("ordinary work accepted a reviewed permission")
		}
	})

	t.Run("installer-refuses-present-zero-permission-for-reviewed-work", func(t *testing.T) {
		ws, blobs, _ := reviewedTransfer(t)
		ws.Reviewed = permissionPtr(ReviewedPermission{})
		material, present, err := verifyReviewedMaterial(ws, blobs)
		if present || err == nil || material.source != nil || material.request != nil {
			t.Fatalf("installer accepted a zero permission: present=%t err=%v", present, err)
		}
	})

	t.Run("installer-refuses-present-zero-permission-for-ordinary-work", func(t *testing.T) {
		fx := fixtureSource(t, "")
		bindSource(t, &fx)
		_, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
		sourceOK(t, err)
		ws, blobs := fx.transfer(t)
		ws.Reviewed = permissionPtr(ReviewedPermission{})
		material, present, err := verifyReviewedMaterial(ws, blobs)
		if present || err == nil || material.source != nil || material.request != nil {
			t.Fatalf("ordinary work accepted a zero permission: present=%t err=%v", present, err)
		}
	})
}

func permissionPtr(p ReviewedPermission) *ReviewedPermission { return &p }

// reviewedTransfer runs the real source build and transfer for an approved
// binding of the fixture, then delivers the reviewed blobs the controller uploads.
func reviewedTransfer(t *testing.T) (Workspace, sourceBlobs, *ReviewedBinding) {
	t.Helper()
	fx := fixtureSource(t, "")
	bindSource(t, &fx)
	ordinary, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
	sourceOK(t, err)
	binding := approvedSourceBinding(t, fx, ordinary.Manifest)
	fx.execution.Reviewed = binding
	permission := reviewedPermissionOf(t, binding)
	fx.access.Reviewed = &permission
	ws, blobs := fx.transfer(t)
	_, exact, err := binding.Encoded()
	sourceOK(t, err)
	for digest, data := range exact {
		blobs[digest] = data
	}
	return ws, blobs, binding
}

func requireFile(t *testing.T, name string, want []byte) {
	t.Helper()
	info, err := os.Stat(name)
	sourceOK(t, err)
	if info.Mode().Perm() != reviewedFileMode {
		t.Fatalf("%s has mode %v, want %v", filepath.Base(name), info.Mode().Perm(), reviewedFileMode)
	}
	got, err := os.ReadFile(name)
	sourceOK(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from the approved blob", filepath.Base(name))
	}
}

// countingSnapshots counts every read of source objects through the snapshot port.
type countingSnapshots struct {
	fleet.LocalResolver
	reads int
}

func (c *countingSnapshots) Snapshot(ctx context.Context, req fleet.SnapshotRequest) (fleet.Snapshot, error) {
	c.reads++
	return c.LocalResolver.Snapshot(ctx, req)
}

func countingBuilder() (Builder, *countingSnapshots) {
	snaps := &countingSnapshots{}
	return NewBuilder(SourceConfig{Binder: fleet.LocalBinder{}, Snapshots: snaps}), snaps
}

func TestFleetR9_ReviewedSourceGrant(t *testing.T) {
	// reviewedFixture builds the ordinary manifest and returns the approved binding for it.
	reviewedFixture := func(t *testing.T) (sourceFixture, *ReviewedBinding) {
		t.Helper()
		fx := fixtureSource(t, "")
		bindSource(t, &fx)
		ordinary, _, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
		sourceOK(t, err)
		return fx, approvedSourceBinding(t, fx, ordinary.Manifest)
	}

	t.Run("absent-permission-reads-nothing", func(t *testing.T) {
		fx, binding := reviewedFixture(t)
		exec := fx.execution
		exec.Reviewed = binding
		builder, snaps := countingBuilder()
		if _, _, err := builder.Build(t.Context(), exec, fx.access); err == nil {
			t.Fatal("builder accepted reviewed work without a permission")
		}
		if snaps.reads != 0 {
			t.Fatalf("builder read %d source snapshots before the permission was checked", snaps.reads)
		}
	})

	t.Run("different-permission-reads-nothing", func(t *testing.T) {
		fx, binding := reviewedFixture(t)
		exec := fx.execution
		exec.Reviewed = binding
		permission := reviewedPermissionOf(t, binding)
		permission.Proof++
		fx.access.Reviewed = &permission
		builder, snaps := countingBuilder()
		if _, _, err := builder.Build(t.Context(), exec, fx.access); !errors.Is(err, ErrReviewedPermission) {
			t.Fatalf("builder error %v, want reviewed permission refusal", err)
		}
		if snaps.reads != 0 {
			t.Fatalf("builder read %d source snapshots before the permission was checked", snaps.reads)
		}
	})

	t.Run("earlier-reviewed-commit-never-falls-back-to-candidate", func(t *testing.T) {
		fx, binding := reviewedFixture(t)
		// The reviewed commit is pinned separately and is an earlier commit than the candidate.
		binding.Source.Revision = fx.middle
		exec := fx.execution
		exec.Reviewed = binding
		permission := reviewedPermissionOf(t, binding)
		fx.access.Reviewed = &permission
		plan, _, err := sourceTestBuilder().Build(t.Context(), exec, fx.access)
		if !errors.Is(err, errSource) {
			t.Fatalf("builder error %v, want refusal of a reviewed commit other than the candidate", err)
		}
		if plan.Manifest != nil {
			t.Fatal("builder returned an ordinary plan for reviewed work it refused")
		}
	})
}

// comparisonInstall is an approved earlier base transferred for installation,
// with the candidate's own approved binding for swap checks.
type comparisonInstall struct {
	ws        Workspace
	blobs     sourceBlobs
	binding   *ReviewedBinding
	candidate *ReviewedBinding
}

func comparisonInstallFixture(t *testing.T) comparisonInstall {
	t.Helper()
	fx, ordinary := comparisonFixture(t)
	binding := comparisonBinding(t, fx, ordinary)
	approved := withApproval(t, fx, binding)
	ws, blobs := approved.transfer(t)
	_, exact, err := binding.Encoded()
	sourceOK(t, err)
	for digest, data := range exact {
		blobs[digest] = data
	}
	ws.Reviewed = permissionPtr(reviewedPermissionOf(t, binding))
	return comparisonInstall{ws: ws, blobs: blobs, binding: binding, candidate: approvedSourceBinding(t, fx, ordinary)}
}

func TestFleetR10_ReviewedComparisonInstall(t *testing.T) {
	t.Run("installs-independently-approved-base", func(t *testing.T) {
		fixture := comparisonInstallFixture(t)
		installed, err := NewInstaller().Install(t.Context(), fixture.ws, fixture.blobs)
		sourceOK(t, err)
		exchange, exact, err := fixture.binding.Encoded()
		sourceOK(t, err)
		sourceBytes := exact[exchange.GetSource().GetSha256()]
		requireFile(t, filepath.Join(installed.ReviewerRoot, "source.json"), sourceBytes)
		requireFile(t, installed.RequestFile, exact[exchange.GetRequest().GetSha256()])

		var named ReviewedSource
		sourceOK(t, json.Unmarshal(sourceBytes, &named))
		base := fixture.ws.Plan.Manifest.GetComparison().GetBase().GetCommit()
		if named.Revision != base ||
			named.Revision == fixture.ws.Plan.Manifest.GetPins().GetCodeRevision().GetCommit() {
			t.Fatalf("installed source names revision %q, want the earlier base %q",
				named.Revision, base)
		}
		if !slices.Equal(named.Files, reviewedFilesOf(fixture.ws.Plan.Manifest.GetComparison().GetBaseFiles())) {
			t.Fatal("installed source does not carry the approved base files")
		}
	})

	t.Run("refuses-swapped-candidate-descriptor-under-base-permission", func(t *testing.T) {
		fixture := comparisonInstallFixture(t)
		// The candidate's whole approved descriptor, internally consistent with its own
		// commitment, replaces the base's. Only the base permission can refuse it.
		candidate, candidateExact, err := fixture.candidate.Encoded()
		sourceOK(t, err)
		base, _, err := fixture.binding.Encoded()
		sourceOK(t, err)
		// Deliver only what the candidate descriptor names: the base source blob is no longer referenced.
		delete(fixture.blobs, base.GetSource().GetSha256())
		fixture.ws.Plan.Manifest.Reviewed = candidate
		// The fence binds the swapped manifest, so only the permission can refuse the material.
		digest, err := ManifestSHA256(fixture.ws.Plan.Manifest)
		sourceOK(t, err)
		fixture.ws.Plan.Fence = proto.CloneOf(fixture.ws.Plan.Fence)
		fixture.ws.Plan.Fence.ManifestSha256 = digest
		for digest, data := range candidateExact {
			fixture.blobs[digest] = data
		}
		if _, err := NewInstaller().Install(t.Context(), fixture.ws, fixture.blobs); !errors.Is(err, errSource) {
			t.Fatalf("installer error %v, want refusal of candidate material under the base permission", err)
		}
	})

	t.Run("refuses-candidate-bytes-under-base-digest", func(t *testing.T) {
		fixture := comparisonInstallFixture(t)
		candidate, candidateExact, err := fixture.candidate.Encoded()
		sourceOK(t, err)
		base, _, err := fixture.binding.Encoded()
		sourceOK(t, err)
		// The candidate's bytes are stored under the digest the base descriptor names.
		fixture.blobs[base.GetSource().GetSha256()] = candidateExact[candidate.GetSource().GetSha256()]
		if _, err := NewInstaller().Install(t.Context(), fixture.ws, fixture.blobs); !errors.Is(err, errSource) {
			t.Fatalf("installer error %v, want refusal of candidate bytes under the base digest", err)
		}
	})

	t.Run("refuses-private-request-for-another-fence", func(t *testing.T) {
		fixture := comparisonInstallFixture(t)
		fixture.ws.Plan.Fence = proto.CloneOf(fixture.ws.Plan.Fence)
		fixture.ws.Plan.Fence.RequestId = "other-request"
		if _, err := NewInstaller().Install(t.Context(), fixture.ws, fixture.blobs); !errors.Is(err, errSource) {
			t.Fatalf("installer error %v, want refusal of the base for a different fence request", err)
		}
	})

	t.Run("refuses-permission-for-another-request", func(t *testing.T) {
		fixture := comparisonInstallFixture(t)
		permission := *fixture.ws.Reviewed
		permission.Request = "other-request"
		fixture.ws.Reviewed = permissionPtr(permission)
		if _, err := NewInstaller().Install(t.Context(), fixture.ws, fixture.blobs); !errors.Is(err, errSource) {
			t.Fatalf("installer error %v, want refusal of a base permission for another Warden request", err)
		}
	})
}

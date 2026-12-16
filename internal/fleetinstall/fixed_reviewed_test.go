//go:build linux

package fleetinstall

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const fixedReviewedGeneration = "deploy-gen"

// fixedReviewedRig is a real scoped fixed SiteWork on the build rig's grant,
// with the journal read and the reviewed facts that read names. Every fact the
// approval names agrees with the local command until a case edits it.
type fixedReviewedRig struct {
	site       SiteWork
	read       ft.OwnerEvidence
	perm       ft.ReviewedPermission
	deployment DeploymentID
}

func newFixedReviewedRig(t *testing.T) *fixedReviewedRig {
	t.Helper()
	rig := newBuildRig(t)
	pins := proto.CloneOf(rig.req.Pins)
	pins.CodeRevision = &fv.FleetRevision{Commit: strings.Repeat("a", 40)}
	pins.ToolEntry = "devenv"
	pins.LockSha256 = strings.Repeat("b", 64)
	// The grant's request carries the command's pins, so the journal and the
	// projection name the same commit, tool entry and lock.
	rig.req.Pins = pins
	f := &fixedReviewedRig{site: rig.local, deployment: DeploymentID{Generation: fixedReviewedGeneration}}
	// The destination's local tool pin is blank. The verified occurrence's Job
	// carries the closure, as the installed policy reads it when no local pin exists.
	f.site.Job.ClosureSHA256 = strings.Repeat("c", 64)
	f.site.ReviewedOutputs = []ft.ReviewedOutput{{
		Path: "report", Required: true, Delivery: wire.Delivery_DELIVERY_RETURN,
		Private: "result.json", MaxBytes: 100,
	}}
	f.site.fixed = &CommandProjection{
		Pins:  pins,
		Fence: proto.CloneOf(rig.plan.Fence),
		Route: rig.work.Route,
		Argv:  rig.req.Argv,
	}
	read, err := rig.journal(t.Context(), ft.Key{RequestID: "job", AttemptID: "attempt"})
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := ft.ReviewedOutputsDigest(f.site.ReviewedOutputs)
	if err != nil {
		t.Fatal(err)
	}
	f.perm = ft.ReviewedPermission{
		Transfer:   strings.Repeat("3", 64),
		Proof:      3,
		Deployment: fixedReviewedGeneration,
		Tool: ft.ReviewedTool{
			Entry:         pins.ToolEntry,
			LockSHA256:    pins.LockSha256,
			ClosureSHA256: f.site.Job.ClosureSHA256,
		},
		Candidate: pins.CodeRevision.Commit,
		Request:   f.site.fixed.Fence.GetRequestId(),
		Attempt:   f.site.fixed.Fence.GetAttemptId(),
		Reporter:  strings.Repeat("d", 64),
		Selection: strings.Repeat("e", 64),
		Outputs:   outputs,
	}
	read.Reviewed = &f.perm
	read.ReviewedRevision = pins.CodeRevision.Commit
	f.read = read
	return f
}

func TestFleetR9_FixedReviewedBinding(t *testing.T) {
	t.Run("ordinary-no-op", func(t *testing.T) {
		f := newFixedReviewedRig(t)
		site := f.site
		if err := site.BindFixedReviewed(ft.OwnerEvidence{}, f.deployment); err != nil || site.reviewed != nil {
			t.Fatalf("ordinary work bound: %v (%+v)", err, site.reviewed)
		}
	})

	t.Run("matching-binds-immutable-copy", func(t *testing.T) {
		f := newFixedReviewedRig(t)
		site := f.site
		if err := site.BindFixedReviewed(f.read, f.deployment); err != nil {
			t.Fatalf("matching reviewed facts refused: %v", err)
		}
		if site.reviewed == nil || *site.reviewed != f.perm {
			t.Fatalf("bound %+v, want %+v", site.reviewed, f.perm)
		}
		// The bound copy never aliases the read's permission.
		f.perm.Proof = 99
		if site.reviewed.Proof != 3 {
			t.Fatalf("bound permission aliases the read: %+v", site.reviewed)
		}
	})

	t.Run("blank-local-verified-job-binds-without-writing-pins", func(t *testing.T) {
		f := newFixedReviewedRig(t)
		site := f.site
		if site.Local.Tool.ClosureSHA256 != "" {
			t.Fatalf("fixture local pin not blank: %q", site.Local.Tool.ClosureSHA256)
		}
		if err := site.BindFixedReviewed(f.read, f.deployment); err != nil || site.reviewed == nil {
			t.Fatalf("blank local pin with verified job refused: %v", err)
		}
		if site.Local.Tool.ClosureSHA256 != "" || site.Job.ClosureSHA256 != f.perm.Tool.ClosureSHA256 {
			t.Fatalf("binding wrote an independent pin: local=%q job=%q",
				site.Local.Tool.ClosureSHA256, site.Job.ClosureSHA256)
		}
	})

	t.Run("matching-local-pin-binds", func(t *testing.T) {
		f := newFixedReviewedRig(t)
		f.site.Local.Tool.ClosureSHA256 = strings.Repeat("c", 64)
		site := f.site
		if err := site.BindFixedReviewed(f.read, f.deployment); err != nil || site.reviewed == nil {
			t.Fatalf("local pin equal to the verified job refused: %v", err)
		}
	})

	t.Run("comparison-base-revision-accepted", func(t *testing.T) {
		f := newFixedReviewedRig(t)
		base := strings.Repeat("8", 40)
		f.site.Job.Binding.Checkout.Comparison = base
		f.read.ReviewedRevision = base
		site := f.site
		if err := site.BindFixedReviewed(f.read, f.deployment); err != nil || site.reviewed == nil {
			t.Fatalf("authenticated comparison base refused: %v", err)
		}
	})

	t.Run("refused-partial-mismatched-or-missing-facts", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*fixedReviewedRig)
		}{
			{"no-fixed-projection", func(f *fixedReviewedRig) { f.site.fixed = nil }},
			{"preparation-work", func(f *fixedReviewedRig) { f.site.Job.Preparing = true }},
			{"pair-without-revision", func(f *fixedReviewedRig) { f.read.ReviewedRevision = "" }},
			{"revision-without-pair", func(f *fixedReviewedRig) { f.read.Reviewed = nil }},
			{"cancelled-grant", func(f *fixedReviewedRig) { f.read.Intent.CancelRequested = true }},
			{"other-attempt-fence", func(f *fixedReviewedRig) {
				fence := proto.CloneOf(f.site.fixed.Fence)
				fence.AttemptId = "other-attempt"
				f.site.fixed.Fence = fence
			}},
			{"other-route", func(f *fixedReviewedRig) { f.site.fixed.Route = fleet.Route{Name: "elsewhere"} }},
			{"other-deployment", func(f *fixedReviewedRig) { f.perm.Deployment = "stale" }},
			{"absent-deployment-generation", func(f *fixedReviewedRig) { f.deployment = DeploymentID{} }},
			{"other-candidate", func(f *fixedReviewedRig) { f.perm.Candidate = strings.Repeat("9", 40) }},
			{"revision-not-pinned-or-base", func(f *fixedReviewedRig) {
				f.read.ReviewedRevision = strings.Repeat("8", 40)
			}},
			{"zero-proof", func(f *fixedReviewedRig) { f.perm.Proof = 0 }},
			{"malformed-reporter", func(f *fixedReviewedRig) { f.perm.Reporter = "XYZ" }},
			{"absent-selection", func(f *fixedReviewedRig) { f.perm.Selection = "" }},
			{"malformed-transfer", func(f *fixedReviewedRig) { f.perm.Transfer = "ABC" }},
			{"other-outputs", func(f *fixedReviewedRig) { f.perm.Outputs = strings.Repeat("7", 64) }},
			{"no-local-reviewed-outputs", func(f *fixedReviewedRig) { f.site.ReviewedOutputs = nil }},
			{"other-tool-entry", func(f *fixedReviewedRig) { f.perm.Tool.Entry = "other" }},
			{"other-tool-lock", func(f *fixedReviewedRig) { f.perm.Tool.LockSHA256 = strings.Repeat("6", 64) }},
			{"other-tool-closure", func(f *fixedReviewedRig) { f.perm.Tool.ClosureSHA256 = strings.Repeat("5", 64) }},
			{"absent-job-closure", func(f *fixedReviewedRig) { f.site.Job.ClosureSHA256 = "" }},
			{"malformed-job-closure", func(f *fixedReviewedRig) { f.site.Job.ClosureSHA256 = "XYZ" }},
			{"other-job-closure", func(f *fixedReviewedRig) { f.site.Job.ClosureSHA256 = strings.Repeat("5", 64) }},
			{"conflicting-local-closure", func(f *fixedReviewedRig) {
				f.site.Local.Tool.ClosureSHA256 = strings.Repeat("5", 64)
			}},
			{"other-request", func(f *fixedReviewedRig) { f.perm.Request = "other-request" }},
			{"other-attempt", func(f *fixedReviewedRig) { f.perm.Attempt = "other-attempt" }},
		}
		for _, c := range cases {
			f := newFixedReviewedRig(t)
			c.mutate(f)
			site := f.site
			err := site.BindFixedReviewed(f.read, f.deployment)
			if !errors.Is(err, ErrApprovalStale) || site.reviewed != nil {
				t.Fatalf("%s bound: %v (%+v)", c.name, err, site.reviewed)
			}
		}
	})
}

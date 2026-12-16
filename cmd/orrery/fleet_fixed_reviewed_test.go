package main

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func fixedReviewedPermission() *ft.ReviewedPermission {
	return &ft.ReviewedPermission{
		Transfer:   "transfer-1",
		Proof:      1,
		Deployment: "deployment-1",
		Tool:       ft.ReviewedTool{Entry: "devenv", LockSHA256: "lock-1", ClosureSHA256: "closure-1"},
		Candidate:  "candidate-1",
		Request:    "request-1",
		Attempt:    "attempt-1",
		Reporter:   "reporter-1",
		Selection:  "selection-1",
		Outputs:    "outputs-1",
	}
}

// fixedReviewedPair is the journal pair of a reviewed final plan: a tool-bearing
// manifest with an approved permission and revision.
func fixedReviewedPair() ft.OwnerEvidence {
	return ft.OwnerEvidence{
		Intent: ft.Intent{Plan: ft.Plan{Manifest: &wire.Manifest{Tool: &wire.Tool{ClosureSha256: "closure-1"}}}},
		Selection: &ft.FixedSelection{
			SSHHost: "builder.example",
			Freshness: fleet.Freshness{
				ObservedAt:    time.Unix(100, 0),
				ValidUntil:    time.Unix(200, 0),
				Authenticated: true,
			},
		},
		ApprovalDigest:   "approval-1",
		Reviewed:         fixedReviewedPermission(),
		ReviewedRevision: "revision-1",
	}
}

// fixedOrdinaryPair is the journal pair of ordinary work: no permission and no revision.
func fixedOrdinaryPair() ft.OwnerEvidence {
	read := fixedReviewedPair()
	read.Reviewed, read.ReviewedRevision = nil, ""
	return read
}

// The accepted journal pair is bound once at the initial accept. Every later
// use must read the same pair back. Live freshness is excluded from the bound
// digest because it is observation state, not approval identity.
func TestFixedReviewedPairBinding(t *testing.T) {
	var saved siteReceipt
	if !saved.bound(fixedReviewedPair(), true) {
		t.Fatal("initial accept did not record the journal pair")
	}

	fresh := fixedReviewedPair()
	fresh.Selection.Freshness = fleet.Freshness{
		ObservedAt:    time.Unix(300, 0),
		ValidUntil:    time.Unix(400, 0),
		Authenticated: true,
	}
	if !saved.bound(fresh, false) {
		t.Fatal("changed live freshness alone rejected an unchanged journal pair")
	}

	changed := map[string]func(*ft.OwnerEvidence){
		"selection host": func(e *ft.OwnerEvidence) { e.Selection.SSHHost = "other.example" },
		"approval":       func(e *ft.OwnerEvidence) { e.ApprovalDigest = "approval-2" },
		"revision":       func(e *ft.OwnerEvidence) { e.ReviewedRevision = "revision-2" },
		"permission":     func(e *ft.OwnerEvidence) { e.Reviewed.Candidate = "candidate-2" },
		"missing pair":   func(e *ft.OwnerEvidence) { e.Selection = nil },
		"missing permission": func(e *ft.OwnerEvidence) {
			e.Reviewed = nil
		},
		"downgraded to ordinary": func(e *ft.OwnerEvidence) {
			e.Reviewed, e.ReviewedRevision = nil, ""
		},
	}
	for name, change := range changed {
		read := fixedReviewedPair()
		change(&read)
		if saved.bound(read, false) {
			t.Errorf("%s changed after accept but the saved binding still matched", name)
		}
	}

	var unsaved siteReceipt
	if unsaved.bound(fixedReviewedPair(), false) {
		t.Fatal("a reviewed final receipt with no saved binding matched a later journal pair")
	}
}

// Only the reviewed permission and its revision change; the selection and
// approval digest stay the same. The saved binding must still reject it.
func TestFixedReviewedPermissionSameRevision(t *testing.T) {
	var saved siteReceipt
	if !saved.bound(fixedReviewedPair(), true) {
		t.Fatal("initial accept did not record the journal pair")
	}
	for name, change := range map[string]func(*ft.ReviewedPermission){
		"proof":      func(p *ft.ReviewedPermission) { p.Proof = 2 },
		"reporter":   func(p *ft.ReviewedPermission) { p.Reporter = "reporter-2" },
		"selection":  func(p *ft.ReviewedPermission) { p.Selection = "selection-2" },
		"tool entry": func(p *ft.ReviewedPermission) { p.Tool.Entry = "other" },
	} {
		read := fixedReviewedPair()
		change(read.Reviewed)
		if saved.bound(read, false) {
			t.Errorf("%s changed on the same revision but the saved binding still matched", name)
		}
	}
}

// The digest is saved in receipts, so the encoded pair is pinned: a change to its
// encoding would reject every receipt already accepted under the old bytes.
func TestFixedReviewedPairDigestIsPinned(t *testing.T) {
	got, err := pairDigest(fixedReviewedPair())
	if err != nil {
		t.Fatal(err)
	}
	const want = "777e57966ce5d7a19f59c7574c2025edb5eb39b6c228712f0a8eed1dbe09621a"
	if got != want {
		t.Fatalf("pair digest = %s, want %s", got, want)
	}
}

// Ordinary receipts saved before the comparison existed carry no digest. They must keep working.
func TestFixedReviewedOrdinaryLegacyReceipt(t *testing.T) {
	var saved siteReceipt
	if !saved.bound(fixedOrdinaryPair(), false) {
		t.Fatal("legacy ordinary receipt with no comparison was refused")
	}
	if !saved.bound(fixedOrdinaryPair(), true) || saved.Comparison != "" {
		t.Fatal("ordinary initial accept recorded a comparison")
	}
}

// A cold preparation has a permission but no tool. Its behavior is unchanged: no comparison is recorded or required.
func TestFixedReviewedColdPreparation(t *testing.T) {
	read := fixedReviewedPair()
	read.Intent.Plan.Manifest = &wire.Manifest{}
	var saved siteReceipt
	if !saved.bound(read, true) || saved.Comparison != "" {
		t.Fatal("cold preparation recorded a comparison")
	}
	if !saved.bound(read, false) {
		t.Fatal("cold preparation without comparison was refused")
	}
}

// Comparison is required for a reviewed final plan: a receipt without one must not pass.
func TestFixedReviewedFinalRequiresComparison(t *testing.T) {
	var saved siteReceipt
	if saved.bound(fixedReviewedPair(), false) {
		t.Fatal("reviewed final plan with no saved comparison was accepted")
	}
}

// A partial reviewed pair is refused on every path.
func TestFixedReviewedPartialPair(t *testing.T) {
	partial := map[string]func(*ft.OwnerEvidence){
		"revision without permission": func(e *ft.OwnerEvidence) { e.Reviewed = nil },
		"permission without revision": func(e *ft.OwnerEvidence) { e.ReviewedRevision = "" },
	}
	for name, change := range partial {
		read := fixedReviewedPair()
		change(&read)
		var saved siteReceipt
		if saved.bound(read, true) {
			t.Errorf("%s: initial accept recorded a partial pair", name)
		}
		if saved.bound(read, false) {
			t.Errorf("%s: a partial pair matched without a saved comparison", name)
		}
	}
}

// fixedReviewedChain builds a valid grant chain for one request. The preparation plan
// has no tool. The final plan adds a tool and recomputes the manifest fence.
func fixedReviewedChain(t *testing.T) (*fv.FleetRequest, ft.Grant, ft.Plan, ft.Plan) {
	t.Helper()
	req := &fv.FleetRequest{
		RequestId: "request-1",
		Keys:      []*fv.FleetWorkKey{{Repository: "/paper", WorkId: "first"}},
		Pins:      &fv.FleetPins{},
	}
	grant := publicationGrant(req, &fv.FleetMachine{MachineId: "machine-1", Incarnation: "incarnation-1"})
	for _, r := range []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		r.RequestId = req.RequestId
	}
	preparation, err := ft.PreparationPlan(grant, strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	manifest := &wire.Manifest{Pins: req.Pins, Tool: &wire.Tool{ClosureSha256: "closure-1"}}
	final := ft.Plan{Manifest: manifest, Fence: proto.CloneOf(preparation.Fence)}
	final.Fence.ManifestSha256, err = ft.ManifestSHA256(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return req, grant, preparation, final
}

// fixedReviewedRead is what the owner journal returns for a live grant chain.
func fixedReviewedRead(req *fv.FleetRequest, grant ft.Grant, plan ft.Plan, reviewed bool) ft.OwnerEvidence {
	read := ft.OwnerEvidence{
		Intent:         ft.Intent{Plan: plan, Grant: grant},
		Selection:      fixedReviewedPair().Selection,
		ApprovalDigest: "approval-1",
		Pins:           []*fv.FleetPins{req.Pins},
		History: fleet.History{
			Request: req,
			Records: []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt},
		},
	}
	if reviewed {
		read.Reviewed = fixedReviewedPermission()
		read.ReviewedRevision = "revision-1"
	}
	return read
}

// Real accepts: each receipt is tested through accepts with a grant chain that
// ActiveGrant accepts, so the comparison is exercised end to end at the gate.
func TestFixedReviewedAcceptsWithActiveGrant(t *testing.T) {
	req, grant, preparation, final := fixedReviewedChain(t)
	scoped := workerRecord{Deployment: fi.Deployment{Scoped: true}}

	// Cold preparation is unchanged: it accepts and records no comparison.
	var cold siteReceipt
	prep := fixedReviewedRead(req, grant, preparation, true)
	if !cold.accepts(scoped, prep, preparation.Fence, true) || cold.Comparison != "" {
		t.Fatal("cold preparation through accepts changed behavior")
	}

	// The reviewed final plan records a comparison on its initial accept.
	var saved siteReceipt
	read := fixedReviewedRead(req, grant, final, true)
	if !saved.accepts(scoped, read, final.Fence, true) || saved.Comparison == "" {
		t.Fatal("reviewed final initial accept did not record the comparison")
	}
	if !saved.accepts(scoped, read, final.Fence, false) {
		t.Fatal("reviewed final unchanged journal pair was refused on later use")
	}

	drift := fixedReviewedRead(req, grant, final, true)
	drift.Reviewed.Proof = 2
	if saved.accepts(scoped, drift, final.Fence, false) {
		t.Fatal("reviewed final accepted a changed permission on the same revision")
	}

	ordinary := fixedReviewedRead(req, grant, final, false)
	if saved.accepts(scoped, ordinary, final.Fence, false) {
		t.Fatal("reviewed final receipt accepted a downgrade to ordinary work")
	}

	// A legacy ordinary receipt with no comparison keeps working.
	var legacy siteReceipt
	if !legacy.accepts(scoped, fixedReviewedRead(req, grant, final, false), final.Fence, false) {
		t.Fatal("legacy ordinary receipt was refused")
	}

	// A receipt with no comparison is refused for a reviewed final plan.
	var missing siteReceipt
	if missing.accepts(scoped, read, final.Fence, false) {
		t.Fatal("reviewed final plan with no saved comparison was accepted")
	}
}

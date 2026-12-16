//go:build linux

package fleetinstall_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// bindingRig is one real reviewed occurrence built on the transfer fixture: a
// complete ft.ReviewedBinding, the local selection that names it, and the
// destination's own verifiers for the scope and the transfer transcript.
type bindingRig struct {
	binding   *ft.ReviewedBinding
	selection fi.ReviewedSelection
	scope     fi.ReviewedScopeVerifier
	transfers fi.TransferVerifier
	grant     ft.Grant
	occ       fi.TransferOccurrence
	transfer  []byte
	projected []byte
}

func bindingFixture(t *testing.T) bindingRig {
	t.Helper()
	occ, tv, _, _ := transferFixture(t)
	cmd := occ.Command
	grant, _, err := tv.Scope.Journal(t.Context(), ft.Key{})
	if err != nil {
		t.Fatal(err)
	}
	transfer, err := occ.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	commit := cmd.Pins.CodeRevision.Commit
	binding := &ft.ReviewedBinding{
		Version: ft.ReviewedVersion,
		Source: ft.ReviewedSource{
			Revision: commit,
			Files: []ft.ReviewedFile{
				{Path: "src/main.go", Mode: 0o644, SHA256: strings.Repeat("3", 64), SizeBytes: 21},
			},
		},
		Candidate:  commit,
		Proof:      3,
		Deployment: "deploy-7",
		Reporter:   strings.Repeat("c", 64),
		Selection:  strings.Repeat("e", 64),
		Request: ft.ReviewedRequest{
			RequestID: cmd.Fence.GetRequestId(),
			AttemptID: cmd.Fence.GetAttemptId(),
			Message:   grant.Request,
			Recipe:    []byte(`{"root":"root","artifacts":"artifacts","pin":{"repository":"repository"}}`),
		},
		Tool: ft.ReviewedTool{
			Entry:         cmd.Pins.ToolEntry,
			LockSHA256:    cmd.Pins.LockSha256,
			ClosureSHA256: strings.Repeat("6", 64),
		},
		Outputs: []ft.ReviewedOutput{
			{
				Path:     "report",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "members/report",
				MaxBytes: 128,
			},
			{
				Path:     "dump",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "result.json",
				MaxBytes: 128,
			},
		},
	}
	selection := fi.ReviewedSelection{Command: cmd, Binding: binding, Transfer: transfer}
	projected, err := selection.Projection()
	if err != nil {
		t.Fatalf("projection of real binding: %v", err)
	}
	// The journal holds the command itself; the transfer fixture journal holds
	// the transcript, which only the transfer verifier may read.
	commandData, err := cmd.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	scopeJournal := fi.ScopeVerifier{
		Installed: tv.Scope.Installed,
		Journal:   func(context.Context, ft.Key) (ft.Grant, []byte, error) { return grant, commandData, nil },
	}
	selector := func(context.Context, ft.Key) (fi.ReviewedSelection, error) { return selection, nil }
	return bindingRig{
		binding:   binding,
		selection: selection,
		scope:     fi.ReviewedScopeVerifier{Scope: scopeJournal, Derived: fi.ReviewedDerived(selector)},
		transfers: tv,
		grant:     grant,
		occ:       occ,
		transfer:  transfer,
		projected: projected,
	}
}

// tamperedCopy is an independent copy of a binding, so a test can change one
// fact of the approval without changing the local selection it is checked against.
func tamperedCopy(b *ft.ReviewedBinding) *ft.ReviewedBinding {
	c := *b
	c.Source.Files = slices.Clone(b.Source.Files)
	c.Outputs = slices.Clone(b.Outputs)
	c.Request.Recipe = slices.Clone(b.Request.Recipe)
	c.Request.Message = proto.CloneOf(b.Request.Message)
	return &c
}

// releasedCeiling is the released rule's reviewed mapping for the fixture selection, written out as its own literal.
// It is deliberately not copied from the approval's binding: the ceiling is the independent side that bounds it.
func releasedCeiling() []ft.ReviewedOutput {
	return []ft.ReviewedOutput{
		{
			Path:     "report",
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/report",
			MaxBytes: 128,
		},
		{
			Path:     "dump",
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "result.json",
			MaxBytes: 128,
		},
	}
}

func TestFleetR9_ReviewedBindingAuthority(t *testing.T) {
	rig := bindingFixture(t)
	cmd := rig.selection.Command
	route := cmd.Route
	base := ft.Access{
		ReleaseCommit: strings.Repeat("9", 40),
		Candidate:     fleet.Candidate{Destination: cmd.Installation.Destination},
		Policy:        ft.Policy{ReviewedOutputs: releasedCeiling()},
	}
	sources := func(approved *fi.ReviewedApproval) fi.ReviewedSources {
		return fi.ReviewedSources{
			Approvals: func(context.Context, ft.Grant, fleet.Route) (*fi.ReviewedApproval, error) {
				return approved, nil
			},
			Scope:     rig.scope,
			Transfers: rig.transfers,
		}
	}
	apply := func(approved *fi.ReviewedApproval, a ft.Access) (ft.Access, error) {
		return sources(approved).Apply(t.Context(), rig.grant, route, a)
	}
	full := &fi.ReviewedApproval{Projection: rig.projected, Transfer: rig.transfer, Binding: rig.binding}

	t.Run("projection-digests-from-binding", func(t *testing.T) {
		scope, err := fi.DecodeReviewedScope(rig.projected)
		if err != nil {
			t.Fatal(err)
		}
		exchange, _, err := rig.binding.Encoded()
		if err != nil {
			t.Fatal(err)
		}
		commitment, err := rig.binding.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		outputs, err := ft.ReviewedOutputsDigest(rig.binding.Outputs)
		if err != nil {
			t.Fatal(err)
		}
		if scope.Transfer != commitment || scope.Transfer != exchange.GetTransferSha256() ||
			scope.Source != exchange.GetSource().GetSha256() || scope.Recipe != exchange.GetRequest().GetSha256() ||
			scope.Mapping != outputs || scope.Occurrence != sha256Hex(rig.transfer) ||
			scope.Request != cmd.RequestSHA256 || scope.Candidate != rig.binding.Candidate {
			t.Fatalf("projection digests not derived from the binding and transcript: %+v", scope)
		}
	})

	t.Run("real-binding-authorized", func(t *testing.T) {
		access, err := apply(full, base)
		if err != nil {
			t.Fatalf("real binding refused: %v", err)
		}
		if access.Reviewed == nil || access.Policy.Reviewed == nil || access.Policy.ReviewedPermission == nil ||
			*access.Policy.ReviewedPermission != *access.Reviewed {
			t.Fatalf("binding or permission not carried: %+v", access)
		}
		if access.ReleaseCommit != base.ReleaseCommit {
			t.Fatalf("site access not preserved: %+v", access)
		}
		if err := access.Policy.Reviewed.Authorize(rig.grant, cmd.Fence, access.Policy.ReviewedPermission); err != nil {
			t.Fatalf("carried binding does not authorize: %v", err)
		}
		commitment, err := rig.binding.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		// The Access owns its copy: changing the approval afterwards changes nothing.
		rig.binding.Outputs[0].Private = "changed-after-apply"
		carried, err := access.Policy.Reviewed.Commitment()
		if err != nil || carried != commitment || access.Policy.Reviewed.Outputs[0].Private != "members/report" {
			t.Fatalf("carried binding aliases the approval: %v", err)
		}
		rig.binding.Outputs[0].Private = "members/report"
	})

	t.Run("permission-only-unchanged", func(t *testing.T) {
		access, err := apply(&fi.ReviewedApproval{Projection: rig.projected, Transfer: rig.transfer}, base)
		if err != nil {
			t.Fatalf("permission-only approval refused: %v", err)
		}
		if access.Reviewed == nil || access.Policy.Reviewed != nil || access.Policy.ReviewedPermission != nil {
			t.Fatalf("permission-only access changed: %+v", access)
		}
	})

	t.Run("binding-alone-refused", func(t *testing.T) {
		if access, err := apply(&fi.ReviewedApproval{Transfer: rig.transfer, Binding: rig.binding}, base); err == nil ||
			access.Reviewed != nil || access.Policy.Reviewed != nil {
			t.Fatalf("binding granted permission without a verified projection: %v", err)
		}
		if access, err := apply(
			&fi.ReviewedApproval{Projection: rig.projected, Binding: rig.binding},
			base,
		); err == nil ||
			access.Reviewed != nil ||
			access.Policy.Reviewed != nil {
			t.Fatalf("binding granted permission without a verified transfer: %v", err)
		}
	})

	t.Run("site-supplied-binding-refused", func(t *testing.T) {
		preset := base
		preset.Policy.Reviewed = rig.binding
		if _, err := apply(full, preset); !errors.Is(err, ft.ErrReviewedPermission) {
			t.Fatalf("site binding replaced the verified one: %v", err)
		}
	})

	t.Run("tampered-binding-refused", func(t *testing.T) {
		mutations := map[string]func(*ft.ReviewedBinding){
			"output-private": func(b *ft.ReviewedBinding) { b.Outputs[0].Private = "members/other" },
			"output-bound":   func(b *ft.ReviewedBinding) { b.Outputs[1].MaxBytes = 64 },
			"source-file":    func(b *ft.ReviewedBinding) { b.Source.Files[0].SHA256 = strings.Repeat("4", 64) },
			"source-revision": func(b *ft.ReviewedBinding) {
				b.Source.Revision = strings.Repeat("7", 40)
			},
			"recipe": func(b *ft.ReviewedBinding) {
				b.Request.Recipe = []byte(`{"root":"other","artifacts":"artifacts","pin":{"repository":"repository"}}`)
			},
			"tool-closure": func(b *ft.ReviewedBinding) { b.Tool.ClosureSHA256 = strings.Repeat("8", 64) },
			"reporter":     func(b *ft.ReviewedBinding) { b.Reporter = strings.Repeat("d", 64) },
			"selection":    func(b *ft.ReviewedBinding) { b.Selection = strings.Repeat("f", 64) },
			"attempt":      func(b *ft.ReviewedBinding) { b.Request.AttemptID = "other-attempt" },
			"request-argv": func(b *ft.ReviewedBinding) {
				m := proto.CloneOf(b.Request.Message)
				m.Argv = append(slices.Clone(m.Argv), "extra")
				b.Request.Message = m
			},
		}
		for name, mutate := range mutations {
			tampered := tamperedCopy(rig.binding)
			mutate(tampered)
			access, err := apply(
				&fi.ReviewedApproval{Projection: rig.projected, Transfer: rig.transfer, Binding: tampered},
				base,
			)
			if err == nil || access.Reviewed != nil || access.Policy.Reviewed != nil ||
				access.Policy.ReviewedPermission != nil {
				t.Fatalf("%s tamper accepted: %v", name, err)
			}
			// The released ceiling is present here, so the refusal must come from the binding itself.
			if !strings.Contains(err.Error(), "authorize reviewed binding") {
				t.Fatalf("%s tamper refused for another reason than the binding: %v", name, err)
			}
		}
	})

	t.Run("absent-released-ceiling-refused", func(t *testing.T) {
		// The same otherwise-valid approval, with no released ceiling in the access policy.
		unceiled := base
		unceiled.Policy.ReviewedOutputs = nil
		access, err := sources(full).Apply(t.Context(), rig.grant, route, unceiled)
		if !errors.Is(err, fi.ErrApprovalAbsent) || access.Reviewed != nil || access.Policy.Reviewed != nil ||
			access.Policy.ReviewedPermission != nil {
			t.Fatalf("binding accepted without a released ceiling: %v", err)
		}
	})

	t.Run("changed-released-ceiling-refused", func(t *testing.T) {
		// The same otherwise-valid approval, against a released rule that differs from it in one fact each.
		changes := map[string]func([]ft.ReviewedOutput){
			"narrower-bytes": func(c []ft.ReviewedOutput) { c[1].MaxBytes = 64 },
			"moved-private":  func(c []ft.ReviewedOutput) { c[0].Private = "members/other-report" },
			"required-flag":  func(c []ft.ReviewedOutput) { c[1].Required = false },
		}
		for name, mutate := range changes {
			ceiling := releasedCeiling()
			mutate(ceiling)
			changed := base
			changed.Policy.ReviewedOutputs = ceiling
			access, err := sources(full).Apply(t.Context(), rig.grant, route, changed)
			if err == nil || !strings.Contains(err.Error(), "beyond released ceiling") ||
				access.Reviewed != nil || access.Policy.Reviewed != nil || access.Policy.ReviewedPermission != nil {
				t.Fatalf("%s: binding accepted beyond the changed ceiling: %v", name, err)
			}
		}
	})

	t.Run("selection-of-other-command-refused", func(t *testing.T) {
		other := cmd
		other.Argv = []string{"other"}
		otherTransfer, err := (fi.TransferOccurrence{Protocol: fi.TransferProtocol, Command: other,
			Facts: rig.occ.Facts}).Canonical()
		if err != nil {
			t.Fatal(err)
		}
		selection := fi.ReviewedSelection{Command: cmd, Binding: rig.binding, Transfer: otherTransfer}
		if _, err := selection.Projection(); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("selection under another command projected: %v", err)
		}
	})
}

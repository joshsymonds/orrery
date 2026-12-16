//go:build linux

package fleetinstall_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// reviewedScopeFixture builds one approved reviewed projection over the real
// transfer fixture. The journal and the derivation return bytes the destination
// computes itself; the incoming projection never supplies them.
func reviewedScopeFixture(
	t *testing.T,
) (fi.ReviewedScope, fi.ReviewedScopeVerifier, fi.TransferVerifier, []byte, []byte) {
	t.Helper()
	o, tv, _, _ := transferFixture(t)
	grant, _, err := tv.Scope.Journal(t.Context(), ft.Key{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := o.Command
	commandData, err := cmd.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	transferData, err := o.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	scope := fi.ReviewedScope{
		Protocol:   fi.ReviewedScopeProtocol,
		Command:    cmd,
		Reviewed:   strings.Repeat("1", 40),
		Candidate:  cmd.Pins.CodeRevision.Commit,
		Source:     strings.Repeat("2", 64),
		Recipe:     strings.Repeat("a", 64),
		Request:    cmd.RequestSHA256,
		Reporter:   strings.Repeat("c", 64),
		Selection:  strings.Repeat("e", 64),
		Mapping:    strings.Repeat("b", 64),
		Transfer:   strings.Repeat("3", 64),
		Occurrence: sha256Hex(transferData),
		Outputs:    slices.Clone(cmd.Scope.Outputs.Paths),
		Closure:    strings.Repeat("4", 64),
		Proof:      3,
		Deployment: "deploy-7",
	}
	data, err := scope.Canonical()
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	verifier := fi.ReviewedScopeVerifier{
		Scope: fi.ScopeVerifier{
			Installed: func(context.Context) (fi.DeploymentCommitment, error) { return cmd.Installation, nil },
			Journal: func(context.Context, ft.Key) (ft.Grant, []byte, error) {
				return grant, commandData, nil
			},
		},
		Derived: func(context.Context, ft.Key) ([]byte, error) { return data, nil },
	}
	return scope, verifier, tv, data, transferData
}

func TestFleetR9_ReviewedScopePorts(t *testing.T) {
	t.Run("canonical-projection", func(t *testing.T) { reviewedCanonical(t) })
	t.Run("mutation-resistance", func(t *testing.T) { reviewedMutations(t) })
	t.Run("no-private-material", func(t *testing.T) { reviewedPrivacy(t) })
	t.Run("absent-authority", func(t *testing.T) { reviewedAbsent(t) })
}

func reviewedCanonical(t *testing.T) {
	t.Helper()
	scope, verifier, tv, data, transferData := reviewedScopeFixture(t)
	decoded, err := fi.DecodeReviewedScope(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	again, err := decoded.Canonical()
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("projection is not canonical: %v", err)
	}
	if _, err := fi.DecodeReviewedScope(append([]byte(" "), data...)); err == nil {
		t.Fatal("accepted a non-canonical encoding")
	}
	indented, err := json.MarshalIndent(scope, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fi.DecodeReviewedScope(indented); !errors.Is(err, fi.ErrApprovalStale) {
		t.Fatalf("accepted an alternate encoding: %v", err)
	}
	verified, err := verifier.Verify(t.Context(), data)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	projection, err := verified.Projection()
	if err != nil {
		t.Fatal(err)
	}
	projected, err := projection.Canonical()
	if err != nil || !bytes.Equal(projected, data) {
		t.Fatal("verified projection changed")
	}
	transfer, err := tv.Verify(t.Context(), transferData)
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	permission, err := verified.Permission(transfer)
	if err != nil {
		t.Fatalf("permission: %v", err)
	}
	want := ft.ReviewedPermission{
		Transfer:   scope.Transfer,
		Proof:      scope.Proof,
		Deployment: scope.Deployment,
		Tool: ft.ReviewedTool{
			Entry:         scope.Command.Pins.ToolEntry,
			LockSHA256:    scope.Command.Pins.LockSha256,
			ClosureSHA256: scope.Closure,
		},
		Candidate: scope.Candidate,
		Request:   scope.Command.Fence.GetRequestId(),
		Attempt:   scope.Command.Fence.GetAttemptId(),
		Reporter:  scope.Reporter,
		Selection: scope.Selection,
		Outputs:   scope.Mapping,
	}
	if permission != want {
		t.Fatalf("permission %+v, want %+v", permission, want)
	}
	if _, err := verified.Permission(fi.VerifiedTransfer{}); !errors.Is(err, fi.ErrApprovalAbsent) {
		t.Fatalf("permission without a verified transfer: %v", err)
	}
	other, err := verifier.Verify(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	mismatched := fi.VerifiedTransfer{}
	if _, err := other.Permission(mismatched); err == nil {
		t.Fatal("permission accepted a transfer that is not the one approved")
	}
}

func reviewedMutations(t *testing.T) {
	t.Helper()
	scope, verifier, _, data, _ := reviewedScopeFixture(t)
	refused := map[string]func(*fi.ReviewedScope){
		"protocol":         func(r *fi.ReviewedScope) { r.Protocol = fi.ScopeProtocol },
		"short-reviewed":   func(r *fi.ReviewedScope) { r.Reviewed = "abc" },
		"candidate-drift":  func(r *fi.ReviewedScope) { r.Candidate = strings.Repeat("9", 40) },
		"request-drift":    func(r *fi.ReviewedScope) { r.Request = strings.Repeat("8", 64) },
		"zero-proof":       func(r *fi.ReviewedScope) { r.Proof = 0 },
		"no-deployment":    func(r *fi.ReviewedScope) { r.Deployment = "" },
		"no-outputs":       func(r *fi.ReviewedScope) { r.Outputs = nil },
		"output-drift":     func(r *fi.ReviewedScope) { r.Outputs = []string{"report"} },
		"duplicate-output": func(r *fi.ReviewedScope) { r.Outputs = []string{"report", "report"} },
		"bad-closure":      func(r *fi.ReviewedScope) { r.Closure = "closure" },
		"bad-occurrence":   func(r *fi.ReviewedScope) { r.Occurrence = "" },
		"bad-recipe":       func(r *fi.ReviewedScope) { r.Recipe = "abc" },
		"bad-reporter":     func(r *fi.ReviewedScope) { r.Reporter = "" },
		"bad-selection":    func(r *fi.ReviewedScope) { r.Selection = "selection" },
		"bad-mapping":      func(r *fi.ReviewedScope) { r.Mapping = "" },
	}
	for name, change := range refused {
		changed := scope
		change(&changed)
		if _, err := changed.Canonical(); err == nil {
			t.Fatalf("%s: canonical accepted", name)
		}
	}
	// Each of these is structurally valid, so only independent derivation can refuse it.
	stale := map[string]func(*fi.ReviewedScope){
		"source":     func(r *fi.ReviewedScope) { r.Source = strings.Repeat("5", 64) },
		"transfer":   func(r *fi.ReviewedScope) { r.Transfer = strings.Repeat("6", 64) },
		"deployment": func(r *fi.ReviewedScope) { r.Deployment = "deploy-8" },
		"proof":      func(r *fi.ReviewedScope) { r.Proof = 4 },
		"reviewed":   func(r *fi.ReviewedScope) { r.Reviewed = strings.Repeat("7", 40) },
		"recipe":     func(r *fi.ReviewedScope) { r.Recipe = strings.Repeat("1", 64) },
		"reporter":   func(r *fi.ReviewedScope) { r.Reporter = strings.Repeat("1", 64) },
		"selection":  func(r *fi.ReviewedScope) { r.Selection = strings.Repeat("1", 64) },
		"mapping":    func(r *fi.ReviewedScope) { r.Mapping = strings.Repeat("1", 64) },
	}
	for name, change := range stale {
		changed := scope
		change(&changed)
		canonical, err := changed.Canonical()
		if err != nil {
			t.Fatalf("%s: structurally invalid: %v", name, err)
		}
		if _, err := verifier.Verify(t.Context(), canonical); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("%s: independent derivation accepted a changed projection: %v", name, err)
		}
	}
	tampered := bytes.Replace(data, []byte("deploy-7"), []byte("deploy-9"), 1)
	if _, err := verifier.Verify(t.Context(), tampered); err == nil {
		t.Fatal("accepted changed bytes")
	}
	// A command the journal does not hold is structurally valid but never verified.
	drifted := scope
	drifted.Command.Argv = []string{"check", "changed"}
	canonical, err := drifted.Canonical()
	if err != nil {
		t.Fatalf("drifted command is structurally invalid: %v", err)
	}
	if _, err := verifier.Verify(t.Context(), canonical); !errors.Is(err, fi.ErrApprovalStale) {
		t.Fatalf("accepted a command the journal does not hold: %v", err)
	}
}

func reviewedPrivacy(t *testing.T) {
	t.Helper()
	_, _, _, data, _ := reviewedScopeFixture(t)
	for _, private := range []string{"private-", "/private", "secret", "Redactions", "Limits", "Catalog", "Checkout", "/nix/store", "/home"} {
		if bytes.Contains(data, []byte(private)) {
			t.Fatalf("projection discloses %s", private)
		}
	}
}

func reviewedAbsent(t *testing.T) {
	t.Helper()
	_, verifier, _, data, _ := reviewedScopeFixture(t)
	if _, err := (fi.ReviewedScopeVerifier{}).Verify(t.Context(), data); !errors.Is(err, fi.ErrApprovalAbsent) {
		t.Fatalf("zero verifier: %v", err)
	}
	noDerivation := verifier
	noDerivation.Derived = nil
	if _, err := noDerivation.Verify(t.Context(), data); !errors.Is(err, fi.ErrApprovalAbsent) {
		t.Fatalf("absent derivation: %v", err)
	}
	noJournal := verifier
	noJournal.Scope.Journal = nil
	if _, err := noJournal.Verify(t.Context(), data); !errors.Is(err, fi.ErrApprovalAbsent) {
		t.Fatalf("absent journal: %v", err)
	}
	wrong := verifier
	wrong.Derived = func(context.Context, ft.Key) ([]byte, error) { return []byte("{}"), nil }
	if _, err := wrong.Verify(t.Context(), data); !errors.Is(err, fi.ErrApprovalStale) {
		t.Fatalf("divergent derivation: %v", err)
	}
	if _, err := fi.DecodeReviewedScope(nil); err == nil {
		t.Fatal("decoded an absent projection")
	}
	var zero fi.VerifiedReviewedScope
	if _, err := zero.Projection(); !errors.Is(err, fi.ErrApprovalAbsent) {
		t.Fatalf("zero projection: %v", err)
	}
	if _, err := zero.Permission(fi.VerifiedTransfer{}); !errors.Is(err, fi.ErrApprovalAbsent) {
		t.Fatalf("zero permission: %v", err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

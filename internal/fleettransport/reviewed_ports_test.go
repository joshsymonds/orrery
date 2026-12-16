package fleettransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR9_ReviewedTransferPorts(t *testing.T) {
	t.Run("valid-binding", reviewedValidBinding)
	t.Run("independent-digests", reviewedIndependentDigests)
	t.Run("invalid-or-incomplete", reviewedInvalidBindings)
	t.Run("authorization", reviewedAuthorization)
	t.Run("permit-absent", reviewedPermitAbsent)
	t.Run("ordinary-compatibility", reviewedOrdinary)
	t.Run("blob-reads", reviewedBlobReads)
	t.Run("recipe-authority", reviewedRecipeAuthority)
	t.Run("output-bounds", reviewedOutputBounds)
}

func reviewedBinding() *ReviewedBinding {
	return &ReviewedBinding{
		Version: ReviewedVersion,
		Source: ReviewedSource{
			Revision: strings.Repeat("1", 40),
			Files: []ReviewedFile{
				{Path: "flake.lock", Mode: 0o644, SHA256: strings.Repeat("2", 64), SizeBytes: 9},
				{Path: "src/main.go", Mode: 0o755, SHA256: strings.Repeat("3", 64), SizeBytes: 21},
			},
		},
		Candidate:  strings.Repeat("4", 40),
		Proof:      3,
		Deployment: "deploy-7",
		Reporter:   strings.Repeat("c", 64),
		Selection:  strings.Repeat("e", 64),
		Request: ReviewedRequest{
			RequestID: "request-1",
			AttemptID: "attempt-1",
			Message:   &fleetv1.FleetRequest{RequestId: "request-1", Argv: []string{"check"}},
			Recipe:    reviewedRecipe(),
		},
		Tool: ReviewedTool{
			Entry:         "devenv",
			LockSHA256:    strings.Repeat("5", 64),
			ClosureSHA256: strings.Repeat("6", 64),
		},
		Outputs: []ReviewedOutput{
			{
				Path:     "out/report.xml",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "members/report.xml",
				MaxBytes: 1 << 20,
			},
			{
				Path:     "out/result.json",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_LOCAL,
				Private:  "result.json",
				MaxBytes: 4096,
			},
		},
	}
}

// reviewedRecipe is the reporter's private recipe: canonical JSON whose paths are destination sandbox paths.
func reviewedRecipe() []byte {
	return []byte(`{"version":1,"root":"reviewed","artifacts":"outputs","pin":{"repository":"repo"}}`)
}

func reviewedLayout() ReviewedLayout {
	return ReviewedLayout{Root: "/private/reports", Result: "result.json", Members: "members"}
}

func reviewedFence() *wire.Fence {
	return &wire.Fence{RequestId: "request-1", AttemptId: "attempt-1"}
}

func reviewedPermissionOf(t *testing.T, b *ReviewedBinding) ReviewedPermission {
	t.Helper()
	commitment, err := b.Commitment()
	if err != nil {
		t.Fatalf("commitment: %v", err)
	}
	outputs, err := ReviewedOutputsDigest(b.Outputs)
	if err != nil {
		t.Fatalf("outputs digest: %v", err)
	}
	return ReviewedPermission{
		Transfer:   commitment,
		Proof:      b.Proof,
		Deployment: b.Deployment,
		Tool:       b.Tool,
		Candidate:  b.Candidate,
		Request:    b.Request.RequestID,
		Attempt:    b.Request.AttemptID,
		Reporter:   b.Reporter,
		Selection:  b.Selection,
		Outputs:    outputs,
	}
}

func reviewedValidBinding(t *testing.T) {
	b := reviewedBinding()
	exchange, blobs, err := b.Encoded()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := checkReviewed(exchange); err != nil {
		t.Fatalf("wire check: %v", err)
	}
	if exchange.GetRequest().GetSizeBytes() == 0 || len(blobs) != 2 ||
		int64(len(blobs[exchange.GetSource().GetSha256()])) != exchange.GetSource().GetSizeBytes() ||
		int64(len(blobs[exchange.GetRequest().GetSha256()])) != exchange.GetRequest().GetSizeBytes() {
		t.Fatal("blobs do not match the exchange")
	}
	again, _, err := reviewedBinding().Encoded()
	if err != nil {
		t.Fatalf("second encode: %v", err)
	}
	first, err := proto.MarshalOptions{Deterministic: true}.Marshal(exchange)
	if err != nil {
		t.Fatal(err)
	}
	second, err := proto.MarshalOptions{Deterministic: true}.Marshal(again)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("reviewed exchange is not deterministic across equal bindings")
	}
	if err := b.CheckLayout(reviewedLayout()); err != nil {
		t.Fatalf("layout: %v", err)
	}
	if err := b.Authorize(
		Grant{Request: b.Request.Message},
		reviewedFence(),
		ptr(reviewedPermissionOf(t, b)),
	); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	manifest := reviewedManifest(exchange)
	if _, err := ManifestSHA256(manifest); err != nil {
		t.Fatalf("manifest digest: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

func reviewedIndependentDigests(t *testing.T) {
	base := reviewedBinding()
	baseCommitment, err := base.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	basePermission := reviewedPermissionOf(t, base)

	// These change the reporter's exact private recipe, the reviewed source or the approved wire outputs,
	// so the transfer commitment must move.
	moves := map[string]func(*ReviewedBinding){
		"source-revision": func(b *ReviewedBinding) { b.Source.Revision = strings.Repeat("7", 40) },
		"source-file":     func(b *ReviewedBinding) { b.Source.Files[1].SHA256 = strings.Repeat("8", 64) },
		"recipe": func(b *ReviewedBinding) {
			b.Request.Recipe = []byte(
				`{"version":1,"root":"reviewed","artifacts":"outputs","pin":{"repository":"other"}}`,
			)
		},
		"output-path":     func(b *ReviewedBinding) { b.Outputs[0].Path = "out/other.xml" },
		"output-delivery": func(b *ReviewedBinding) { b.Outputs[1].Delivery = wire.Delivery_DELIVERY_RETURN },
	}
	for name, move := range moves {
		changed := reviewedBinding()
		move(changed)
		got, err := changed.Commitment()
		if err == nil && got == baseCommitment {
			t.Fatalf("%s left the transfer commitment unchanged", name)
		}
	}

	// These are Warden authority or permission facts outside the transfer. They must not move the commitment
	// (the permission never feeds the transfer it authorizes), yet the separately derived permission must refuse them.
	authority := map[string]func(*ReviewedBinding){
		"candidate":    func(b *ReviewedBinding) { b.Candidate = strings.Repeat("9", 40) },
		"proof":        func(b *ReviewedBinding) { b.Proof = 4 },
		"deployment":   func(b *ReviewedBinding) { b.Deployment = "deploy-8" },
		"closure":      func(b *ReviewedBinding) { b.Tool.ClosureSHA256 = strings.Repeat("a", 64) },
		"entry":        func(b *ReviewedBinding) { b.Tool.Entry = "other" },
		"reporter":     func(b *ReviewedBinding) { b.Reporter = strings.Repeat("d", 64) },
		"selection":    func(b *ReviewedBinding) { b.Selection = strings.Repeat("f", 64) },
		"attempt":      func(b *ReviewedBinding) { b.Request.AttemptID = "attempt-2" },
		"output-bound": func(b *ReviewedBinding) { b.Outputs[0].MaxBytes = 2 },
		"private-map":  func(b *ReviewedBinding) { b.Outputs[0].Private = "members/other.xml" },
	}
	for name, change := range authority {
		changed := reviewedBinding()
		change(changed)
		got, err := changed.Commitment()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != baseCommitment {
			t.Fatalf("%s moved the transfer commitment", name)
		}
		if basePermission.Matches(changed) {
			t.Fatalf("%s did not invalidate the separately derived permission", name)
		}
	}
	if !basePermission.Matches(reviewedBinding()) {
		t.Fatal("unchanged binding is refused")
	}
	for name, id := range map[string]string{"missing-request": "", "substituted-request": "request-2"} {
		permission := basePermission
		permission.Request = id
		if permission.Matches(reviewedBinding()) {
			t.Fatalf("%s permission matched the approved binding", name)
		}
	}
}

// reviewedRecipeAuthority distinguishes the two requests. The reporter reads only the recipe blob; the Warden
// FleetRequest is authority compared at Authorize and never enters the blob the reporter receives.
func reviewedRecipeAuthority(t *testing.T) {
	b := reviewedBinding()
	exchange, blobs, err := b.Encoded()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	reporterInput := blobs[exchange.GetRequest().GetSha256()]
	if !bytes.Equal(reporterInput, reviewedRecipe()) {
		t.Fatal("reporter input is not the exact approved recipe")
	}
	warden, err := proto.MarshalOptions{Deterministic: true}.Marshal(b.Request.Message)
	if err != nil || bytes.Equal(reporterInput, warden) {
		t.Fatal("Warden request bytes reached the reporter input")
	}

	// Changing only the Warden authority moves no transfer; the grant comparison alone refuses it.
	base, _ := b.Commitment()
	alt := reviewedBinding()
	alt.Request.Message.Argv = []string{"check", "all"}
	if got, err := alt.Commitment(); err != nil || got != base {
		t.Fatalf("warden request moved the transfer: %v", err)
	}
	if err := b.Authorize(
		Grant{Request: alt.Request.Message},
		reviewedFence(),
		ptr(reviewedPermissionOf(t, b)),
	); !errors.Is(
		err,
		ErrReviewedSubstitution,
	) {
		t.Fatalf("substituted warden request: %v", err)
	}

	// The recipe must be canonical and name only destination sandbox paths, never host paths.
	bad := map[string][]byte{
		"non-canonical": []byte(
			`{"version": 1, "root":"reviewed","artifacts":"outputs","pin":{"repository":"repo"}}`,
		),
		"not-object":      []byte(`["reviewed"]`),
		"host-root":       []byte(`{"root":"/srv/reports","artifacts":"outputs","pin":{"repository":"repo"}}`),
		"host-artifacts":  []byte(`{"root":"reviewed","artifacts":"/var/tmp/out","pin":{"repository":"repo"}}`),
		"host-repository": []byte(`{"root":"reviewed","artifacts":"outputs","pin":{"repository":"/home/josh/repo"}}`),
		"not-json":        []byte(`{"root":`),
		"absent":          nil,
	}
	for name, recipe := range bad {
		changed := reviewedBinding()
		changed.Request.Recipe = recipe
		if _, _, err := changed.Encoded(); !errors.Is(err, ErrReviewed) {
			t.Fatalf("%s: recipe accepted: %v", name, err)
		}
	}
}

// reviewedOutputBounds requires every output to carry a positive bound, and the bound is part of the permission.
func reviewedOutputBounds(t *testing.T) {
	b := reviewedBinding()
	b.Outputs[1].MaxBytes = 0
	if _, _, err := b.Encoded(); !errors.Is(err, ErrReviewed) {
		t.Fatalf("unbounded output encoded: %v", err)
	}
	bad := reviewedBinding()
	bad.Reporter = "not-a-digest"
	if _, err := bad.Commitment(); !errors.Is(err, ErrReviewed) {
		t.Fatalf("malformed reporter committed: %v", err)
	}
	bad = reviewedBinding()
	bad.Selection = ""
	if _, err := bad.Commitment(); !errors.Is(err, ErrReviewed) {
		t.Fatalf("absent selection committed: %v", err)
	}
}

func reviewedInvalidBindings(t *testing.T) {
	invalid := map[string]func(*ReviewedBinding){
		"unknown-version":     func(b *ReviewedBinding) { b.Version = ReviewedVersion + 1 },
		"zero-version":        func(b *ReviewedBinding) { b.Version = 0 },
		"bad-candidate":       func(b *ReviewedBinding) { b.Candidate = "not-a-commit" },
		"no-proof":            func(b *ReviewedBinding) { b.Proof = 0 },
		"no-deployment":       func(b *ReviewedBinding) { b.Deployment = "" },
		"short-source":        func(b *ReviewedBinding) { b.Source.Revision = "abc" },
		"no-source-files":     func(b *ReviewedBinding) { b.Source.Files = nil },
		"unsorted-source":     func(b *ReviewedBinding) { b.Source.Files[0], b.Source.Files[1] = b.Source.Files[1], b.Source.Files[0] },
		"duplicate-source":    func(b *ReviewedBinding) { b.Source.Files[1].Path = b.Source.Files[0].Path },
		"escaping-source":     func(b *ReviewedBinding) { b.Source.Files[0].Path = "../escape" },
		"odd-mode":            func(b *ReviewedBinding) { b.Source.Files[0].Mode = 0o600 },
		"bad-source-digest":   func(b *ReviewedBinding) { b.Source.Files[0].SHA256 = "XYZ" },
		"no-request-message":  func(b *ReviewedBinding) { b.Request.Message = nil },
		"request-id-mismatch": func(b *ReviewedBinding) { b.Request.RequestID = "other" },
		"no-attempt":          func(b *ReviewedBinding) { b.Request.AttemptID = "" },
		"no-tool-entry":       func(b *ReviewedBinding) { b.Tool.Entry = "" },
		"bad-closure":         func(b *ReviewedBinding) { b.Tool.ClosureSHA256 = "closure" },
		"no-outputs":          func(b *ReviewedBinding) { b.Outputs = nil },
		"duplicate-output":    func(b *ReviewedBinding) { b.Outputs[1].Path = b.Outputs[0].Path },
		"empty-output-path":   func(b *ReviewedBinding) { b.Outputs[0].Path = "" },
		"undelivered-output":  func(b *ReviewedBinding) { b.Outputs[0].Delivery = wire.Delivery_DELIVERY_UNSPECIFIED },
		"no-private-member":   func(b *ReviewedBinding) { b.Outputs[0].Private = "" },
		"unbounded-output":    func(b *ReviewedBinding) { b.Outputs[0].MaxBytes = 0 },
		"no-recipe":           func(b *ReviewedBinding) { b.Request.Recipe = nil },
		"no-reporter":         func(b *ReviewedBinding) { b.Reporter = "" },
		"bad-selection":       func(b *ReviewedBinding) { b.Selection = "not-hex" },
		"duplicate-private":   func(b *ReviewedBinding) { b.Outputs[1].Private = b.Outputs[0].Private },
	}
	for name, fail := range invalid {
		b := reviewedBinding()
		fail(b)
		if _, _, err := b.Encoded(); !errors.Is(err, ErrReviewed) {
			t.Fatalf("%s: encoded an invalid binding: %v", name, err)
		}
		if _, err := b.Commitment(); !errors.Is(err, ErrReviewed) {
			t.Fatalf("%s: committed an invalid binding: %v", name, err)
		}
		if err := b.Authorize(
			Grant{Request: b.Request.Message},
			reviewedFence(),
			ptr(ReviewedPermission{}),
		); !errors.Is(
			err,
			ErrReviewed,
		) {
			t.Fatalf("%s: authorized an invalid binding: %v", name, err)
		}
	}

	layouts := map[string]func(*ReviewedBinding, *ReviewedLayout){
		"no-root":           func(_ *ReviewedBinding, l *ReviewedLayout) { l.Root = "" },
		"escaping-result":   func(_ *ReviewedBinding, l *ReviewedLayout) { l.Result = "../result.json" },
		"result-equals-dir": func(_ *ReviewedBinding, l *ReviewedLayout) { l.Result = l.Members },
		"nested-members":    func(_ *ReviewedBinding, l *ReviewedLayout) { l.Members = "result.json/members" },
		"outside-layout":    func(b *ReviewedBinding, _ *ReviewedLayout) { b.Outputs[0].Private = "elsewhere/report.xml" },
	}
	for name, fail := range layouts {
		b := reviewedBinding()
		layout := reviewedLayout()
		fail(b, &layout)
		if err := layout.Validate(); err != nil {
			if !errors.Is(err, ErrReviewed) {
				t.Fatalf("%s: layout error not reviewed: %v", name, err)
			}
			continue
		}
		if err := b.CheckLayout(layout); !errors.Is(err, ErrReviewed) {
			t.Fatalf("%s: accepted private layout: %v", name, err)
		}
	}
}

func reviewedAuthorization(t *testing.T) {
	b := reviewedBinding()
	permission := reviewedPermissionOf(t, b)
	grant := Grant{Request: b.Request.Message}
	if err := b.Authorize(grant, reviewedFence(), nil); !errors.Is(err, ErrReviewedPermission) {
		t.Fatalf("absent permission: %v", err)
	}
	stale := map[string]func(*ReviewedPermission){
		"proof":      func(p *ReviewedPermission) { p.Proof++ },
		"deployment": func(p *ReviewedPermission) { p.Deployment = "other" },
		"transfer":   func(p *ReviewedPermission) { p.Transfer = strings.Repeat("0", 64) },
		"closure":    func(p *ReviewedPermission) { p.Tool.ClosureSHA256 = strings.Repeat("0", 64) },
		"candidate":  func(p *ReviewedPermission) { p.Candidate = strings.Repeat("0", 40) },
		"attempt":    func(p *ReviewedPermission) { p.Attempt = "attempt-2" },
		"reporter":   func(p *ReviewedPermission) { p.Reporter = strings.Repeat("0", 64) },
		"selection":  func(p *ReviewedPermission) { p.Selection = strings.Repeat("0", 64) },
		"outputs":    func(p *ReviewedPermission) { p.Outputs = strings.Repeat("0", 64) },
	}
	for name, change := range stale {
		copied := permission
		change(&copied)
		if err := b.Authorize(grant, reviewedFence(), &copied); !errors.Is(err, ErrReviewedPermission) {
			t.Fatalf("%s: stale permission authorized: %v", name, err)
		}
	}
	substituted := proto.CloneOf(b.Request.Message)
	substituted.Argv = []string{"check", "other"}
	if err := b.Authorize(
		Grant{Request: substituted},
		reviewedFence(),
		&permission,
	); !errors.Is(
		err,
		ErrReviewedSubstitution,
	) {
		t.Fatalf("substituted request: %v", err)
	}
	if err := b.Authorize(Grant{}, reviewedFence(), &permission); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("absent request: %v", err)
	}
	other := &wire.Fence{RequestId: "request-1", AttemptId: "attempt-2"}
	if err := b.Authorize(grant, other, &permission); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("substituted attempt: %v", err)
	}
	if err := b.Authorize(grant, reviewedFence(), &permission); err != nil {
		t.Fatalf("exact authorization refused: %v", err)
	}
}

func reviewedPermitAbsent(t *testing.T) {
	b := reviewedBinding()
	grant := Grant{Request: b.Request.Message}
	got, present, err := PermitReviewed(t.Context(), nil, grant, nil)
	if present || err != nil || got != (ReviewedPermission{}) {
		t.Fatalf("ordinary work carried a permission: present=%t err=%v", present, err)
	}
	if got, present, err := PermitReviewed(t.Context(), nil, grant, b); !errors.Is(err, ErrReviewedPermission) ||
		present || got != (ReviewedPermission{}) {
		t.Fatalf("absent permitter: present=%t err=%v", present, err)
	}
	calls := 0
	counting := permitterFunc(func(context.Context, Grant, *ReviewedBinding) (ReviewedPermission, bool, error) {
		calls++
		return ReviewedPermission{}, false, nil
	})
	if got, present, err := PermitReviewed(t.Context(), counting, grant, b); !errors.Is(err, ErrReviewedPermission) ||
		present || got != (ReviewedPermission{}) {
		t.Fatalf("absent permission: present=%t err=%v", present, err)
	}
	refused := errors.New("authority refused")
	failing := permitterFunc(func(context.Context, Grant, *ReviewedBinding) (ReviewedPermission, bool, error) {
		return ReviewedPermission{}, false, refused
	})
	if got, present, err := PermitReviewed(t.Context(), failing, grant, b); !errors.Is(err, refused) ||
		present || got != (ReviewedPermission{}) {
		t.Fatalf("permitter error lost: present=%t err=%v", present, err)
	}
	incomplete := reviewedBinding()
	incomplete.Version = 0
	if got, present, err := PermitReviewed(t.Context(), counting, grant, incomplete); !errors.Is(err, ErrReviewed) ||
		present || got != (ReviewedPermission{}) || calls != 1 {
		t.Fatalf("incomplete binding reached the permitter: present=%t err=%v (%d calls)", present, err, calls)
	}
	zero := permitterFunc(func(context.Context, Grant, *ReviewedBinding) (ReviewedPermission, bool, error) {
		return ReviewedPermission{}, true, nil
	})
	if got, present, err := PermitReviewed(t.Context(), zero, grant, b); !errors.Is(err, ErrReviewedPermission) ||
		present || got != (ReviewedPermission{}) {
		t.Fatalf("zero permission was usable: present=%t err=%v", present, err)
	}
	permission := reviewedPermissionOf(t, b)
	granted := permitterFunc(func(context.Context, Grant, *ReviewedBinding) (ReviewedPermission, bool, error) {
		return permission, true, nil
	})
	got, present, err = PermitReviewed(t.Context(), granted, grant, b)
	if err != nil || !present || got != permission {
		t.Fatalf("permission not returned: present=%t err=%v", present, err)
	}
}

type permitterFunc func(context.Context, Grant, *ReviewedBinding) (ReviewedPermission, bool, error)

func (f permitterFunc) Permit(ctx context.Context, g Grant, b *ReviewedBinding) (ReviewedPermission, bool, error) {
	return f(ctx, g, b)
}

func reviewedOrdinary(t *testing.T) {
	var execution Execution
	var access Access
	var installed Installed
	if execution.Reviewed != nil || access.Reviewed != nil || installed.Reviewed != nil {
		t.Fatal("zero values carry reviewed authority")
	}
	if err := CheckReviewedInstall(installed, nil); err != nil {
		t.Fatalf("ordinary install refused: %v", err)
	}
	got, present, err := PermitReviewed(t.Context(), nil, Grant{}, nil)
	if present || err != nil || got != (ReviewedPermission{}) {
		t.Fatalf("ordinary permission: present=%t err=%v", present, err)
	}
	if err := checkReviewed(nil); err != nil {
		t.Fatalf("legacy exchange refused: %v", err)
	}
}

type memBlobs map[string][]byte

func (m memBlobs) Open(_ context.Context, digest string) (io.ReadCloser, error) {
	data, ok := m[digest]
	if !ok {
		return nil, errors.New("absent blob")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m memBlobs) Close() error { return nil }

func reviewedBlobReads(t *testing.T) {
	b := reviewedBinding()
	exchange, blobs, err := b.Encoded()
	if err != nil {
		t.Fatal(err)
	}
	store := memBlobs(blobs)
	got, err := ReadReviewedBlob(t.Context(), store, exchange.GetSource())
	if err != nil || int64(len(got)) != exchange.GetSource().GetSizeBytes() {
		t.Fatalf("verified source not read: %v", err)
	}
	if _, err := ReadReviewedBlob(t.Context(), nil, exchange.GetSource()); !errors.Is(err, ErrReviewed) {
		t.Fatalf("absent blobs: %v", err)
	}
	wrongSize := &wire.Blob{
		Sha256:    exchange.GetSource().GetSha256(),
		SizeBytes: exchange.GetSource().GetSizeBytes() + 1,
	}
	if _, err := ReadReviewedBlob(t.Context(), store, wrongSize); err == nil {
		t.Fatal("accepted a blob of the wrong size")
	}
	corrupt := memBlobs{
		exchange.GetRequest().GetSha256(): bytes.Repeat([]byte("x"), int(exchange.GetRequest().GetSizeBytes())),
	}
	if _, err := ReadReviewedBlob(t.Context(), corrupt, exchange.GetRequest()); err == nil {
		t.Fatal("accepted content that does not match its digest")
	}
	if _, err := ReadReviewedBlob(t.Context(), memBlobs{}, exchange.GetRequest()); err == nil {
		t.Fatal("read an absent blob")
	}
}

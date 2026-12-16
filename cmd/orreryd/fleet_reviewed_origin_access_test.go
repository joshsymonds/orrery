package main

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const (
	reviewedTestCommit = "1111111111111111111111111111111111111111"
	reviewedTestDigest = "2222222222222222222222222222222222222222222222222222222222222222"
	reviewedTestGen    = "deployment-generation-1"
)

// ordinaryOriginal is an original the producer wrote for ordinary work: it carries no identity member.
func ordinaryOriginal() []byte { return []byte(`{"request":"ordinary"}`) }

// reviewedOriginal is an original the producer wrote for reviewed work: it carries the identity member.
func reviewedOriginal() []byte { return []byte(`{"identity":{"request":"req-1"}}`) }

// reviewedTestGrant is the grant the dispatch presents: the request and the attempt record the broker owns.
func reviewedTestGrant() ft.Grant {
	return ft.Grant{
		Request: &fv.FleetRequest{RequestId: "req-1"},
		Attempt: &fv.FleetRecord{RecordId: "attempt-1"},
	}
}

// reviewedTestBinding is a complete approved binding, as the production reopen returns it. The test reopen returns it;
// the derivation under test only reads its commitment, outputs and identities.
func reviewedTestBinding(grant ft.Grant, attempt string) *ft.ReviewedBinding {
	return &ft.ReviewedBinding{
		Version: ft.ReviewedVersion,
		Source: ft.ReviewedSource{
			Revision: reviewedTestCommit,
			Files:    []ft.ReviewedFile{{Path: "main.go", Mode: 0o644, SHA256: reviewedTestDigest, SizeBytes: 12}},
		},
		Candidate:  reviewedTestCommit,
		Proof:      7,
		Deployment: reviewedTestGen,
		Reporter:   reviewedTestDigest,
		Selection:  reviewedTestDigest,
		Request: ft.ReviewedRequest{
			RequestID: grant.Request.GetRequestId(),
			AttemptID: attempt,
			Message:   proto.CloneOf(grant.Request),
			Recipe:    []byte(`{"artifacts":"artifacts","pin":{"repository":"repo"},"root":"root"}`),
		},
		Tool: ft.ReviewedTool{Entry: "tool", LockSHA256: reviewedTestDigest, ClosureSHA256: reviewedTestDigest},
		Outputs: []ft.ReviewedOutput{
			{
				Path:     "result.json",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "result.json",
				MaxBytes: 4096,
			},
		},
	}
}

// reviewedTestRig holds the synthetic external edges of one reviewed origin: the deployment, the approved original and its
// history, the trusted work binding, the builder and the reopen. Each call is recorded, so a test can prove what the
// origin touched before any access left.
type reviewedTestRig struct {
	original   []byte
	job        approvedOccurrence
	history    fleet.History
	trusted    fleet.Binding
	deployErr  error
	readErr    error
	reopenErr  error
	reopened   *ft.ReviewedBinding
	reopens    int
	gotData    []byte
	gotExec    ft.Execution
	gotGen     string
	gotBinding fleet.Binding
}

// reviewedTestBuilder refuses to disclose: a test that reaches Build has passed the reviewed gate too early.
type reviewedTestBuilder struct{}

func (reviewedTestBuilder) Build(context.Context, ft.Execution, ft.Access) (ft.Plan, ft.Blobs, error) {
	return ft.Plan{}, nil, errors.New("test builder must not disclose")
}

func reviewedTestRigFor(original []byte, grant ft.Grant) *reviewedTestRig {
	return &reviewedTestRig{
		original: original,
		job:      approvedOccurrence{Occurrence: Occurrence{Source: ft.SourceInputs{BaseCommit: reviewedTestCommit}}},
		history:  fleet.History{Request: grant.Request},
		trusted:  fleet.Binding{RequestID: "req-1", Argv: []string{"check"}},
	}
}

func (r *reviewedTestRig) origin() *reviewedOrigin {
	return &reviewedOrigin{
		deployment: func(context.Context) (fi.DeploymentID, error) {
			if r.deployErr != nil {
				return fi.DeploymentID{}, r.deployErr
			}
			return fi.DeploymentID{
				Commit:       reviewedTestCommit,
				PolicySHA256: reviewedTestDigest,
				Generation:   reviewedTestGen,
			}, nil
		},
		approved: func(context.Context, fi.DeploymentID, string) (originalJob, fleet.History, error) {
			if r.readErr != nil {
				return originalJob{}, fleet.History{}, r.readErr
			}
			return originalJob{Original: r.original, Job: r.job}, r.history, nil
		},
		binding: func(context.Context, string) (fleet.Binding, error) { return r.trusted, nil },
		authority: func(fi.DeploymentID, *fv.FleetRequest) (enginehost.FleetInstallation, enginehost.FleetOrigins, enginehost.ReviewedPorts) {
			return enginehost.FleetInstallation{}, nil, enginehost.ReviewedPorts{}
		},
		builder: func(_ context.Context, binding fleet.Binding) (ft.Builder, error) {
			r.gotBinding = binding
			return reviewedTestBuilder{}, nil
		},
		reopen: func(
			_ context.Context,
			_ enginehost.FleetInstallation,
			_ enginehost.FleetOrigins,
			_ enginehost.ReviewedPorts,
			data []byte,
			_ fleet.History,
			exec ft.Execution,
			_ ft.Access,
			generation string,
			_ ft.Builder,
		) (*ft.ReviewedBinding, error) {
			r.reopens++
			r.gotData, r.gotExec, r.gotGen = data, exec, generation
			if r.reopenErr != nil {
				return nil, r.reopenErr
			}
			return r.reopened, nil
		},
	}
}

// Ordinary work reaches no reviewed edge: its access is the delegate's, and nothing is reopened.
func TestReviewedOriginLeavesOrdinaryAccessUnchanged(t *testing.T) {
	grant := reviewedTestGrant()
	rig := reviewedTestRigFor(ordinaryOriginal(), grant)
	access := ft.Access{Policy: ft.Policy{Tool: ft.ToolConfig{Entry: "tool"}}}

	got, err := rig.origin().authorize(t.Context(), grant, fleet.Route{Name: "route"}, access)
	if err != nil {
		t.Fatalf("ordinary authorize: %v", err)
	}
	if got.Reviewed != nil || got.Policy.Reviewed != nil || got.Policy.ReviewedPermission != nil {
		t.Fatalf("ordinary access carries reviewed authority: %+v", got)
	}
	if got.Policy.Tool.Entry != access.Policy.Tool.Entry {
		t.Fatalf("ordinary access changed: %+v", got.Policy)
	}
	if rig.reopens != 0 || rig.gotBinding.RequestID != "" {
		t.Fatalf("ordinary work reached reviewed edges: reopens=%d binding=%+v", rig.reopens, rig.gotBinding)
	}
}

// A reviewed original under the current deployment carries the permission derived from the reopened binding. The reopen
// receives the full grant, the route, the trusted work binding, the saved source and the current deployment generation.
func TestReviewedOriginDerivesPermissionForMatchingGrant(t *testing.T) {
	grant := reviewedTestGrant()
	rig := reviewedTestRigFor(reviewedOriginal(), grant)
	rig.reopened = reviewedTestBinding(grant, "attempt-1")
	route := fleet.Route{Name: "route"}

	got, err := rig.origin().authorize(t.Context(), grant, route, ft.Access{})
	if err != nil {
		t.Fatalf("reviewed authorize: %v", err)
	}
	if got.Reviewed == nil || got.Policy.ReviewedPermission == nil || *got.Policy.ReviewedPermission != *got.Reviewed ||
		got.Policy.Reviewed != rig.reopened {
		t.Fatalf("reviewed access not carried: %+v", got)
	}
	want := wantReviewedPermission(t, rig.reopened)
	if *got.Reviewed != want {
		t.Fatalf("permission %+v, want %+v", *got.Reviewed, want)
	}
	if rig.gotGen != reviewedTestGen || string(rig.gotData) != string(reviewedOriginal()) {
		t.Fatalf("reopen got generation %q data %q", rig.gotGen, rig.gotData)
	}
	if rig.gotExec.Grant.Attempt.GetRecordId() != "attempt-1" || rig.gotExec.Route != route ||
		rig.gotExec.Source.BaseCommit != reviewedTestCommit || rig.gotExec.Binding.RequestID != "req-1" ||
		rig.gotBinding.RequestID != "req-1" {
		t.Fatalf("reopen execution not the trusted one: %+v", rig.gotExec)
	}
}

// Mismatches refuse before any access leaves: a reopen refusal, a reopened binding naming another attempt, and a deployment
// that is not current, which yields no authority at all.
func TestReviewedOriginRefusesBeforeAccessLeaves(t *testing.T) {
	grant := reviewedTestGrant()
	cases := map[string]func(*reviewedTestRig){
		"reopen refuses": func(r *reviewedTestRig) { r.reopenErr = enginehost.ErrReviewedAuthority },
		"another attempt": func(r *reviewedTestRig) {
			r.reopened = reviewedTestBinding(grant, "attempt-other")
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rig := reviewedTestRigFor(reviewedOriginal(), grant)
			rig.reopened = reviewedTestBinding(grant, "attempt-1")
			mutate(rig)
			got, err := rig.origin().authorize(t.Context(), grant, fleet.Route{Name: "route"}, ft.Access{})
			if err == nil || got.Reviewed != nil || got.Policy.Reviewed != nil || got.Policy.ReviewedPermission != nil {
				t.Fatalf("mismatch admitted: err=%v access=%+v", err, got)
			}
		})
	}

	t.Run("stale deployment carries no authority", func(t *testing.T) {
		rig := reviewedTestRigFor(reviewedOriginal(), grant)
		rig.reopened = reviewedTestBinding(grant, "attempt-1")
		rig.deployErr = fi.ErrApprovalStale
		got, err := rig.origin().authorize(t.Context(), grant, fleet.Route{Name: "route"}, ft.Access{})
		if err != nil || got.Reviewed != nil || rig.reopens != 0 {
			t.Fatalf("stale deployment reached reopen or granted authority: err=%v reopens=%d access=%+v",
				err, rig.reopens, got)
		}
	})
}

// An original that cannot be read stays ordinary: the delegate's access passes unchanged and no reviewed edge is reached.
func TestReviewedOriginReadFailureStaysOrdinary(t *testing.T) {
	grant := reviewedTestGrant()
	rig := reviewedTestRigFor(reviewedOriginal(), grant)
	rig.readErr = errors.New("saved original unreadable")
	access := ft.Access{Policy: ft.Policy{Tool: ft.ToolConfig{Entry: "tool"}}}

	got, err := rig.origin().authorize(t.Context(), grant, fleet.Route{Name: "route"}, access)
	if err != nil {
		t.Fatalf("unreadable original refused the grant: %v", err)
	}
	if got.Reviewed != nil || got.Policy.Reviewed != nil || got.Policy.ReviewedPermission != nil {
		t.Fatalf("unreadable original carries reviewed authority: %+v", got)
	}
	if got.Policy.Tool.Entry != access.Policy.Tool.Entry {
		t.Fatalf("access changed: %+v", got.Policy)
	}
	if rig.reopens != 0 {
		t.Fatalf("unreadable original reached reopen %d times", rig.reopens)
	}
}

// An inventory refusal reaches the caller with its cause intact, and the reviewed origin is never consulted.
func TestVerifiedWorkSiteKeepsInventoryRefusal(t *testing.T) {
	grant := reviewedTestGrant()
	rig := reviewedTestRigFor(reviewedOriginal(), grant)
	site := verifiedWorkSite{reviewed: rig.origin()}

	_, err := site.Current(t.Context(), grant, fleet.Route{Name: "route"})
	if !errors.Is(err, fleet.ErrRulingsUnavailable) {
		t.Fatalf("inventory refusal lost its cause: %v", err)
	}
	if rig.reopens != 0 || rig.gotBinding.RequestID != "" {
		t.Fatalf("refused inventory reached reviewed edges: reopens=%d binding=%+v", rig.reopens, rig.gotBinding)
	}
}

// wantReviewedPermission spells out each permission field from the binding it authorizes.
func wantReviewedPermission(t *testing.T, b *ft.ReviewedBinding) ft.ReviewedPermission {
	t.Helper()
	commit, err := b.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := ft.ReviewedOutputsDigest(b.Outputs)
	if err != nil {
		t.Fatal(err)
	}
	return ft.ReviewedPermission{
		Transfer: commit, Proof: b.Proof, Deployment: b.Deployment, Tool: b.Tool, Candidate: b.Candidate,
		Request: b.Request.RequestID, Attempt: b.Request.AttemptID, Reporter: b.Reporter, Selection: b.Selection,
		Outputs: outputs,
	}
}

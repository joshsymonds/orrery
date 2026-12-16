package fleettransport

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// fenceOf returns the journaled fence of the attempt the rig executes.
func fenceOf(t *testing.T, s *serviceRun) *wire.Fence {
	t.Helper()
	in, _, err := s.controller.cfg.State.Load(t.Context(), s.key)
	s.check(err)
	return in.Plan.Fence
}

// approvedFor is the controller's approval for the exact attempt the rig
// binds: every identity field comes from the bound fence and worker.
func approvedFor(s *serviceRun, fence *wire.Fence) ActivityApproval {
	return ActivityApproval{
		Identity: ActivityIdentity{
			ExerciseID:          "exercise",
			RequestID:           fence.GetRequestId(),
			GrantID:             fence.GetGrantId(),
			LeaseID:             fence.GetLeaseId(),
			HolderID:            fence.GetHolderId(),
			AttemptID:           fence.GetAttemptId(),
			MachineID:           fence.GetMachine().GetMachineId(),
			ProviderIncarnation: fence.GetMachine().GetIncarnation(),
			InstanceID:          spotPins(s).Worker.Name,
			OperationID:         "operation",
		},
		ValidUntil: s.controller.cfg.Clock.Now().Add(time.Hour),
	}
}

// signedActivityRead runs one real signed spot read through the same
// authenticated relay as the spot exchange test, and returns what the
// destination's verified evidence source produced.
func signedActivityRead(t *testing.T, s *serviceRun) (OwnerEvidence, error) {
	t.Helper()
	b := spotPins(s)
	b.Fence = fenceOf(t, s)
	b.HostKey = "ssh-ed25519 synthetic"
	signer, err := NewSpotSigner(b)
	s.check(err)
	b = signer.Binding()
	root, pipes := instrumentSpot(t)
	proof := SpotProof{func() (SpotBinding, bool) { return b, true }, make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	destination := SpotDestination{Binding: b, Live: proof, Accept: func(context.Context) (SpotSession, error) {
		return SpotSession{pipes, proof}, nil
	}}
	service, stop := context.WithCancel(t.Context())
	defer stop()
	link, err := destination.Open(service, b.ControlService)
	sourceOK(t, err)
	ssh := SpotSSH{
		Executable: root + "ssh", SpotPin: syntheticPin(t, root), Binding: b,
		Authenticate: func(_ context.Context, process *os.Process) (SpotProof, error) {
			if process == nil {
				return SpotProof{}, ErrLinkLost
			}
			return proof, nil
		},
	}
	done := make(chan error, 1)
	go func() {
		err := ssh.Serve(ctx, b.ControlService, func(ctx context.Context, stream EvidenceStream) error {
			origin, controller := net.Pipe()
			signed := make(chan error, 1)
			go func() { signed <- signer.ServeSession(ctx, s.controller, SpotSession{controller, proof}) }()
			relayErr := RelaySpotRead(ctx, stream, SpotSession{origin, proof})
			err := errors.Join(relayErr, <-signed)
			cancel()
			return err
		})
		done <- errors.Join(err, pipes.Close())
	}()
	read, err := ControllerSource(b.Controller, func(ctx context.Context) (EvidenceStream, error) {
		return link.Exchange(ctx)
	})(t.Context(), s.key)
	<-done
	return read, err
}

// TestActivityProofRidesSignedEvidence drives the real signed spot path. The
// proof is projected only when the trusted approval matches the bound spot
// intent exactly. Every other case still returns usable ordinary evidence,
// or fails the exchange when the trusted lookup itself fails.
func TestActivityProofRidesSignedEvidence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	type edit func(*ActivityApproval)
	cases := []struct {
		name      string
		absent    bool // no trusted lookup configured
		missing   bool // lookup reports no approval for the key
		lookupErr error
		edit      edit
		wantProof bool
	}{
		{name: "projected", wantProof: true},
		{name: "no lookup configured", absent: true},
		{name: "missing approval", missing: true},
		{name: "mismatched grant", edit: func(a *ActivityApproval) { a.Identity.GrantID = "other" }},
		{name: "mismatched holder", edit: func(a *ActivityApproval) { a.Identity.HolderID = "other" }},
		{
			name: "mismatched incarnation",
			edit: func(a *ActivityApproval) { a.Identity.ProviderIncarnation = "successor" },
		},
		{name: "mismatched provider instance", edit: func(a *ActivityApproval) { a.Identity.InstanceID = "other-box" }},
		{name: "incomplete identity", edit: func(a *ActivityApproval) { a.Identity.OperationID = "" }},
		{name: "expired approval", edit: func(a *ActivityApproval) { a.ValidUntil = a.ValidUntil.Add(-2 * time.Hour) }},
		{name: "cancelled approval", edit: func(a *ActivityApproval) { a.Cancelled = true }},
		{name: "lookup failure", lookupErr: errors.New("trusted lookup down")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kit.execution.Binding.Origin = &fv.FleetMachine{MachineId: "atlas", Incarnation: "boot-atlas"}
			s := spotRun(t, kit)
			s.start(t)
			s.authorizeLaunch(t)
			fence := fenceOf(t, s)
			if tc.absent {
				s.controller.cfg.Approvals = nil
			} else {
				s.controller.cfg.Approvals = func(_ context.Context, key Key) (ActivityApproval, bool, error) {
					if tc.lookupErr != nil {
						return ActivityApproval{}, false, tc.lookupErr
					}
					approval := approvedFor(s, fence)
					if tc.edit != nil {
						tc.edit(&approval)
					}
					return approval, !tc.missing && key == s.key, nil
				}
			}
			read, err := signedActivityRead(t, s)
			if tc.lookupErr != nil {
				if err == nil {
					t.Fatal("lookup failure must fail the exchange, not drop it silently")
				}
				return
			}
			if err != nil {
				t.Fatalf("ordinary signed evidence must stay usable: %v", err)
			}
			if read.Binding == "" || read.Intent.Grant.Request == nil {
				t.Fatal("ordinary evidence was not returned")
			}
			if !tc.wantProof {
				if read.Proof != nil {
					t.Fatalf("proof must be filtered for %s: %+v", tc.name, *read.Proof)
				}
				return
			}
			if read.Proof == nil || *read.Proof != (ActivityProof{ExerciseID: "exercise", OperationID: "operation"}) {
				t.Fatalf("signed evidence did not carry the approved proof: %+v", read.Proof)
			}
			got, adapterErr := ProofFromEvidence(func(context.Context, Key) (OwnerEvidence, error) {
				return read, nil
			})(t.Context(), s.key)
			if adapterErr != nil || got != (ActivityProof{ExerciseID: "exercise", OperationID: "operation"}) {
				t.Fatalf("worker adapter did not supply the verified proof: %+v %v", got, adapterErr)
			}
		})
	}
}

// TestProjectionFiltersIntentCancellation covers the cancellation of the
// journaled intent itself, which the signed path does not set up directly.
func TestProjectionFiltersIntentCancellation(t *testing.T) {
	fence := &wire.Fence{
		RequestId: "request", GrantId: "grant", LeaseId: "lease", HolderId: "holder", AttemptId: "attempt",
		Machine: &fv.FleetMachine{MachineId: "cloud-box", Incarnation: "instance-A"},
	}
	binding := SpotBinding{Fence: fence, Worker: fleet.Authority{Name: "cloud-box", Machine: fence.Machine}}
	approval := ActivityApproval{
		Identity: ActivityIdentity{
			ExerciseID: "exercise", RequestID: "request", GrantID: "grant", LeaseID: "lease", HolderID: "holder",
			AttemptID: "attempt", MachineID: "cloud-box", ProviderIncarnation: "instance-A",
			InstanceID: "cloud-box", OperationID: "operation",
		},
		ValidUntil: time.Unix(2000, 0),
	}
	now := time.Unix(1000, 0)
	c := &JournalController{
		cfg: ControllerConfig{Approvals: func(context.Context, Key) (ActivityApproval, bool, error) {
			return approval, true, nil
		}},
	}
	key := Key{RequestID: "request", AttemptID: "attempt"}
	got, granted, err := c.projectProof(t.Context(), key, binding, Intent{}, now)
	if err != nil || !granted || got.ExerciseID != "exercise" || got.OperationID != "operation" {
		t.Fatalf("live intent must project the approved proof: %+v %v %v", got, granted, err)
	}
	got, granted, err = c.projectProof(t.Context(), key, binding, Intent{CancelRequested: true}, now)
	if err != nil || granted || got != (ActivityProof{}) {
		t.Fatalf("cancelled intent must filter the proof: %+v %v %v", got, granted, err)
	}
}

// TestProofPresenceIsExplicit keeps optional absence apart from both an invalid
// projection and a trusted lookup failure: absence is (zero, false, nil), a
// complete value is (value, true, nil), and anything partial is an error.
func TestProofPresenceIsExplicit(t *testing.T) {
	complete := ActivityProof{ExerciseID: "exercise", OperationID: "operation"}
	if got, present, err := projectionOf(nil); err != nil || present || got != (activityProofReply{}) {
		t.Fatalf("absent proof must project as explicit absence: %+v %v %v", got, present, err)
	}
	if got, present, err := projectionOf(&complete); err != nil || !present ||
		got != (activityProofReply{ExerciseID: "exercise", OperationID: "operation"}) {
		t.Fatalf("complete proof must project as present: %+v %v %v", got, present, err)
	}
	if _, _, err := projectionOf(&ActivityProof{ExerciseID: "exercise"}); err == nil {
		t.Fatal("incomplete proof projected")
	}
	var absent *activityProofReply
	if got, present, err := absent.proof(); err != nil || present || got != (ActivityProof{}) {
		t.Fatalf("absent projection must decode as explicit absence: %+v %v %v", got, present, err)
	}
	present := &activityProofReply{ExerciseID: "exercise", OperationID: "operation"}
	if got, ok, err := present.proof(); err != nil || !ok || got != complete {
		t.Fatalf("present projection must decode as present: %+v %v %v", got, ok, err)
	}
	if _, _, err := (&activityProofReply{OperationID: "operation"}).proof(); err == nil {
		t.Fatal("incomplete projection decoded")
	}
}

// TestUnsignedProjectionNeverAuthorizes refuses any proof that did not arrive
// on a spot stream, which is the only stream whose reply carries a signature.
func TestUnsignedProjectionNeverAuthorizes(t *testing.T) {
	local, remote := net.Pipe()
	t.Cleanup(func() { _ = local.Close(); _ = remote.Close() })
	reply := evidenceReply{Proof: &activityProofReply{ExerciseID: "exercise", OperationID: "operation"}}
	if _, err := reply.accept(
		t.Context(),
		evidencePipe{Conn: local},
		Key{RequestID: "request", AttemptID: "attempt"},
	); err == nil {
		t.Fatal("unsigned proof projection was accepted")
	}
}

// TestProofSignatureCoversProjection checks that the projected proof is part of
// the signed transcript, so stripping or changing it breaks verification.
func TestProofSignatureCoversProjection(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := SpotBinding{Verifier: pub}
	reply := evidenceReply{Binding: "binding", Challenge: []byte("challenge"),
		Proof: &activityProofReply{ExerciseID: "exercise", OperationID: "operation"}}
	data, err := b.transcript(reply)
	if err != nil {
		t.Fatal(err)
	}
	reply.Signature = ed25519.Sign(key, data)
	if !b.verifies(reply) {
		t.Fatal("signed projection did not verify")
	}
	stripped := reply
	stripped.Proof = nil
	if b.verifies(stripped) {
		t.Fatal("stripped projection verified under the old signature")
	}
	changed := reply
	changed.Proof = &activityProofReply{ExerciseID: "other", OperationID: "operation"}
	if b.verifies(changed) {
		t.Fatal("changed projection verified under the old signature")
	}
}

// TestProofFromEvidenceRefusesWithoutVerifiedProof keeps the worker adapter
// fail-closed: only a complete proof from the evidence source is supplied.
func TestProofFromEvidenceRefusesWithoutVerifiedProof(t *testing.T) {
	complete := &ActivityProof{ExerciseID: "exercise", OperationID: "operation"}
	cases := []struct {
		name   string
		read   OwnerEvidence
		err    error
		ctxEnd bool
		want   bool
	}{
		{name: "verified proof", read: OwnerEvidence{Proof: complete}, want: true},
		{name: "ordinary evidence without proof", read: OwnerEvidence{}},
		{name: "incomplete proof", read: OwnerEvidence{Proof: &ActivityProof{ExerciseID: "exercise"}}},
		{name: "source failure", err: ErrActivityStale},
		{name: "cancelled reading", read: OwnerEvidence{Proof: complete}, ctxEnd: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent := ProofFromEvidence(func(context.Context, Key) (OwnerEvidence, error) { return tc.read, tc.err })
			ctx := t.Context()
			if tc.ctxEnd {
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			got, err := intent(ctx, Key{RequestID: "request", AttemptID: "attempt"})
			if tc.want {
				if err != nil || got != *complete {
					t.Fatalf("verified proof not supplied: %+v %v", got, err)
				}
				return
			}
			if !errors.Is(err, ErrActivityRefused) || got != (ActivityProof{}) {
				t.Fatalf("unverified reading supplied a proof: %+v %v", got, err)
			}
		})
	}
}

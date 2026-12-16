package fleettransport

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// genuineSpotRun is the spot run with a signed binding whose fence is the
// planned fence of this attempt, the way the installation binds a spot worker.
func genuineSpotRun(t *testing.T, kit paperKit) (*serviceRun, *wire.Fence) {
	t.Helper()
	s := spotRun(t, kit)
	plan, blobs, err := s.controller.cfg.Builder.Build(t.Context(), s.exec, s.access)
	s.check(err)
	s.check(blobs.Close())
	binding := spotPins(s)
	binding.Fence = plan.Fence
	binding.HostKey = "ssh-ed25519 synthetic"
	signer, err := NewSpotSigner(binding)
	s.check(err)
	bound := signer.Binding()
	s.destination.Spot = &bound
	// The installation pins the session of the binding it authorized, so the
	// owner control of this destination accepts exactly this session.
	pin := s.config.SpotPin
	session := bound.SessionID()
	s.config.SpotPin = func(ctx context.Context, host string, worker fleet.Authority) (SSHKey, error) {
		key, err := pin(ctx, host, worker)
		key.Session = session
		return key, err
	}
	return s, plan.Fence
}

// syntheticProof is the trusted installation's proof for every attempt of the rig.
func syntheticProof(_ context.Context, _ Key) (ActivityProof, error) {
	return ActivityProof{ExerciseID: "exercise", OperationID: "operation"}, nil
}

// liveTarget is the exact identity of the running attempt, as the controller names it.
// The instance is the bound host's name, which the destination measures before use.
func liveTarget(s *serviceRun, fence *wire.Fence) ActivityIdentity {
	return ActivityIdentity{
		ExerciseID: "exercise", RequestID: fence.GetRequestId(), GrantID: fence.GetGrantId(),
		LeaseID: fence.GetLeaseId(), HolderID: fence.GetHolderId(), AttemptID: fence.GetAttemptId(),
		MachineID: fence.GetMachine().GetMachineId(), ProviderIncarnation: fence.GetMachine().GetIncarnation(),
		InstanceID: s.service.host.Name, OperationID: "operation",
	}
}

// Through StartOwner, a genuine spot binding wires the destination's exclusion
// owner to its own private root, boot and session, and to the trusted clock.
func TestFleetR12_StartOwnerWiresExclusionFromGenuineSpotBinding(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s, _ := genuineSpotRun(t, kit)
	s.destination.Proof = syntheticProof
	s.start(t)
	owner := s.service.activity
	if owner == nil {
		t.Fatal("spot-bound service offered no exclusion owner")
	}
	if owner.root != s.destination.PrivateRoot || owner.root != s.service.busy.root {
		t.Fatal("exclusion owner is not bound to the shared private root")
	}
	if owner.boot != s.service.host.BootID || owner.connection == 0 {
		t.Fatalf("exclusion owner boot %q connection %d is not the authenticated session", owner.boot, owner.connection)
	}
	if _, err := s.service.activityExclusion(); err != nil {
		t.Fatalf("wired exclusion refused: %v", err)
	}
}

// With no proof intent, the started service offers no exclusion owner, and the
// running attempt completes. The probe takes no activity lock, so it cannot
// contend with the attempt's own custody requests while the attempt is paused.
func TestFleetR12_MissingProofKeepsExclusionUnavailable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s, _ := genuineSpotRun(t, kit)
	s.destination.Proof = nil
	s.start(t)
	var failure error
	s.exercise(t, "execution", func() {
		defer func() { failure = errors.Join(failure, s.finishCommand(t.Context())) }()
		if _, err := s.service.activityExclusion(); !errors.Is(err, ErrActivityRefused) {
			failure = errors.Join(failure, errors.New("exclusion available without a proof"), err)
		}
	})
	if failure != nil {
		t.Fatal(failure)
	}
}

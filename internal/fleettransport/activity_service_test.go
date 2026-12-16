package fleettransport

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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

// wiredExclusion is the exclusion the started service offers, or a failure.
func wiredExclusion(t *testing.T, s *serviceRun) *ActivityOwner {
	t.Helper()
	owner, err := s.service.activityExclusion()
	if err != nil {
		t.Fatalf("exclusion unavailable: %v", err)
	}
	return owner
}

// While the live attempt runs, the wired owner holds exactly its identity. The
// controller's target is exactly the proof's, and busy admission is refused
// under the held exclusion. After the exact release the same admission is open.
func TestFleetR12_LiveExclusionThroughStartOwnerRefusesCompetingCustody(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s, fence := genuineSpotRun(t, kit)
	s.destination.Proof = syntheticProof
	s.start(t)
	ctx := t.Context()
	digest, err := messageDigest(fence)
	s.check(err)
	id := bootstrapID(digest)
	want := liveTarget(s, fence)
	owner := wiredExclusion(t, s)
	// The callback runs while the execution is paused. It must not call
	// t.Fatal: that would skip the resume. Failures are recorded and reported
	// after the execution has finished.
	var failure error
	s.exercise(t, "execution", func() {
		defer func() { failure = errors.Join(failure, s.finishCommand(ctx)) }()
		wrong := want
		wrong.ExerciseID = "other-exercise"
		if _, err := owner.Acquire(ctx, wrong); !errors.Is(err, ErrActivityRefused) {
			failure = errors.Join(failure, errors.New("exclusion acquired for a target the proof does not name"), err)
		}
		lease, err := owner.Acquire(ctx, want)
		if err != nil {
			failure = errors.Join(failure, errors.New("exclusion for the exact target refused"), err)
			return
		}
		if err := s.service.Acquire(ctx, fence, id); !errors.Is(err, ErrActivityRefused) {
			failure = errors.Join(failure, errors.New("busy admission admitted under a held exclusion"), err)
		}
		if _, err := owner.Acquire(ctx, want); !errors.Is(err, ErrActivityRefused) {
			failure = errors.Join(failure, errors.New("exclusion reissued while held"), err)
		}
		if err := owner.Release(ctx, lease); err != nil {
			failure = errors.Join(failure, errors.New("exact release refused"), err)
			return
		}
		// The execution already holds this bootstrap marker, so the admission
		// is idempotent here: it must be open again and must not end custody.
		if err := s.service.Acquire(ctx, fence, id); err != nil {
			failure = errors.Join(failure, errors.New("busy admission refused after exact release"), err)
		}
	})
	if failure != nil {
		t.Fatal(failure)
	}
}

// identitySubstitution is the measurement boundary of the destination's live
// identity. Every measurement reads the fixture as it stands and then applies
// the current substitution, a copy, under its lock. The fixture is never
// written while a background session may be reading it.
type identitySubstitution struct {
	mu      sync.Mutex
	measure func(context.Context) (WorkerIdentity, error)
	edit    func(*WorkerIdentity)
}

func (x *identitySubstitution) sample(ctx context.Context) (WorkerIdentity, error) {
	id, err := x.measure(ctx)
	if err != nil {
		return id, err
	}
	x.mu.Lock()
	edit := x.edit
	x.mu.Unlock()
	if edit != nil {
		edit(&id)
	}
	return id, nil
}

func (x *identitySubstitution) set(edit func(*WorkerIdentity)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.edit = edit
}

// substituteMeasurement installs the boundary before the owner starts, so that
// no measurement reads the destination's Sample while it is being replaced.
func substituteMeasurement(t *testing.T, s *serviceRun) *identitySubstitution {
	t.Helper()
	auth, ok := s.destination.Authority.(*DestinationAuthority)
	if !ok || auth == nil || auth.Sample == nil {
		t.Fatal("destination has no measurement boundary")
	}
	x := &identitySubstitution{measure: auth.Sample}
	auth.Sample = x.sample
	return x
}

// Substitution of the live identity refuses the exclusion, and the restored
// identity is admitted again. Every probe runs while the attempt is paused.
func TestFleetR12_SubstitutedLiveIdentityRefusesExclusion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s, fence := genuineSpotRun(t, kit)
	s.destination.Proof = syntheticProof
	substitute := substituteMeasurement(t, s)
	s.start(t)
	ctx := t.Context()
	want := liveTarget(s, fence)
	owner := wiredExclusion(t, s)
	original := s.access.Endpoint.Observation
	var failure error
	s.exercise(t, "execution", func() {
		defer func() { failure = errors.Join(failure, s.finishCommand(ctx)) }()
		substitute.set(func(id *WorkerIdentity) { id.Observation.Host = "substitute-host" })
		if _, err := owner.Acquire(ctx, want); !errors.Is(err, ErrActivityRefused) {
			failure = errors.Join(failure, errors.New("exclusion acquired for a substituted display name"), err)
		}
		substitute.set(func(id *WorkerIdentity) {
			id.Observation.Machine = &fv.FleetMachine{
				MachineId: original.Machine.GetMachineId(), Incarnation: "substitute-incarnation",
			}
		})
		if _, err := owner.Acquire(ctx, want); !errors.Is(err, ErrActivityRefused) {
			failure = errors.Join(failure, errors.New("exclusion acquired for a substituted incarnation"), err)
		}
		substitute.set(nil)
		lease, err := owner.Acquire(ctx, want)
		if err != nil {
			failure = errors.Join(failure, errors.New("restored identity refused"), err)
			return
		}
		failure = errors.Join(failure, owner.Release(ctx, lease))
	})
	if failure != nil {
		t.Fatal(failure)
	}
}

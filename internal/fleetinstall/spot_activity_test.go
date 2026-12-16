package fleetinstall_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// TestFleetR12_SpotActivityWiring drives the real spot custody route: the
// destination is recovered by BootstrapSpot, RecoverSpot and WorkerInstallation.Recover,
// and the controller reaches its activity owner only through SSHActivity over
// the existing SSHOwner control path. A claimed route is a spot site whose claim
// matches the custody intent; an unclaimed route keeps refusing activity.
func TestFleetR12_SpotActivityWiring(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "worker")
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-buildmode=exe",
		"-o",
		helper,
		"../../cmd/orrery-fleet-worker",
	)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v %s", err, out)
	}
	data, err := os.ReadFile(helper)
	custodyOK(t, err)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, origin := range []string{"vermissian", "gnomon"} {
		t.Run(origin, func(t *testing.T) {
			t.Run("claimed", func(t *testing.T) {
				launcher := launcherFixture{privateRoot(t), privateRoot(t), custodyKey(t)}
				exerciseActivity(t, origin, helper, hash, launcher, true)
			})
			t.Run("unclaimed", func(t *testing.T) {
				launcher := launcherFixture{privateRoot(t), privateRoot(t), custodyKey(t)}
				exerciseActivity(t, origin, helper, hash, launcher, false)
			})
		})
	}
}

// claimFor derives the spot claim from the rig's own intent, pins, projection
// and candidate, so the claim is exactly what the custody journal authorizes.
func claimFor(r *custodyRig) fleetinstall.SpotClaim {
	manifest := r.intent.Plan.Manifest
	return fleetinstall.SpotClaim{
		Projection: fleetinstall.CommandProjection{
			Pins:   manifest.GetPins(),
			Argv:   manifest.GetArgv(),
			Origin: r.binding.Origin,
			Route:  r.binding.Route,
			Fence:  r.binding.Fence,
		},
		Candidate:     r.access.Candidate,
		ClosureSHA256: manifest.GetTool().GetClosureSha256(),
		TrustDomain:   r.access.Policy.Tool.TrustDomain,
	}
}

func exerciseActivity(t *testing.T, origin, helper, hash string, launcher launcherFixture, claimed bool) {
	t.Helper()
	r := newCustody(t, origin, helper, hash, launcher)
	t.Cleanup(func() { r.retire(t) })
	if claimed {
		claim := claimFor(r)
		r.claim = &claim
	}
	route, err := r.authority.Bind(t.Context(), r.binding)
	custodyOK(t, err)
	stop := r.recover(t, route)
	defer stop()

	activity := fleettransport.SSHActivity{Owner: fleettransport.SSHOwner{
		Executable: r.executable,
		Host:       r.binding.Host,
		SpotPin:    route.Pin,
		AuthenticatedPeer: func() (fleet.Authority, bool) {
			return r.binding.Worker, true
		},
	}}
	// A complete synthetic identity names no lease the destination holds and
	// carries no disposable proof, so the destination must answer with no lease.
	id := fleettransport.ActivityIdentity{
		ExerciseID:          "exercise",
		RequestID:           r.binding.Fence.GetRequestId(),
		GrantID:             r.binding.Fence.GetGrantId(),
		LeaseID:             r.binding.Fence.GetLeaseId(),
		HolderID:            r.binding.Fence.GetHolderId(),
		AttemptID:           r.binding.Fence.GetAttemptId(),
		MachineID:           r.binding.Worker.Machine.GetMachineId(),
		ProviderIncarnation: r.binding.Worker.Machine.GetIncarnation(),
		InstanceID:          r.binding.Worker.Name,
		OperationID:         "operation",
	}
	lease, held, err := activity.Recover(t.Context(), id)
	if !claimed {
		if !errors.Is(err, fleettransport.ErrActivityLost) {
			t.Fatalf("unclaimed recover = %+v held=%v, %v; want ErrActivityLost", lease, held, err)
		}
		if _, err = activity.Acquire(t.Context(), id); !errors.Is(err, fleettransport.ErrActivityLost) {
			t.Fatalf("unclaimed acquire = %v; want ErrActivityLost", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("recover with no lease: %v", err)
	}
	if held || lease != (fleettransport.ActivityLease{}) {
		t.Fatalf("recover reported lease %+v held=%v; want none", lease, held)
	}
	if lease, err = activity.Acquire(t.Context(), id); !errors.Is(err, fleettransport.ErrActivityRefused) {
		t.Fatalf("acquire without disposable proof = %+v, %v; want ErrActivityRefused", lease, err)
	}
}

package fleettransport

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type serviceRun struct {
	*paperRun
	pins    fleet.ExecutionPins
	peer    fleet.Authority
	service *OwnerService
	offline bool
}

type evidencePipe struct {
	net.Conn
	peer fleet.Authority
}

func (p evidencePipe) Peer() (fleet.Authority, bool) { return p.peer, true }

func (s *serviceRun) evidence() EvidenceSource {
	controller := s.peer.Snapshot()
	controller.Worker = false
	controller.Controller = true
	controller.Name = "control"
	controller.Machine.MachineId = "control"
	source := s.controller
	return ControllerSource(controller, func(ctx context.Context) (EvidenceStream, error) {
		if s.offline {
			return nil, ErrLinkLost
		}
		local, remote := net.Pipe()
		peer := s.peer.Snapshot()
		go func() {
			if err := source.ServeOwnerRead(
				ctx,
				evidencePipe{remote, peer},
			); err != nil &&
				!errors.Is(err, errWorkerAuthority) {
				s.t.Errorf("authority channel: %v", err)
			}
		}()
		return evidencePipe{local, controller}, nil
	})
}

func installedRun(t *testing.T, kit paperKit, ssh bool) *serviceRun {
	t.Helper()
	p := kit.start(t)
	ep := &p.access.Endpoint
	ep.Worker.BootID, ep.Worker.Mapping = "boot", "private"
	ep.Observation.BootID, ep.Observation.Mapping = "boot", "private"
	inv := &p.access.Candidate.Inventory
	inv.Hosts[0] = ep.Worker
	inv.Facts.Origin = ep.Observation
	inv.Facts.Machines[0] = ep.Observation
	p.config.LocalSession = nil
	if ssh {
		home := t.TempDir() + "/"
		t.Setenv("SSH_AUTH_SOCK", "/synthetic/agent")
		syntheticSSH(t, home)
		p.config.SSHExecutable = home + "ssh"
		ep.Local, ep.SSHHost = false, "synthetic.invalid"
		p.destination.PrivateRoot = filepath.Join(home, ".local/state/orrery/fleet-owner")
		p.check(os.MkdirAll(p.destination.PrivateRoot, 0o700))
	}
	s := &serviceRun{
		paperRun: p,
		peer:     ep.Worker,
		pins: fleet.ExecutionPins{
			Helper:       p.pin,
			Runner:       p.tool.Runner,
			Capabilities: p.exec.Binding.Capabilities,
			Policy:       p.exec.Binding.Policy,
		},
	}
	p.destination.Authority = &DestinationAuthority{Clock: p.destination.Clock, Site: ownerSite{p}, Sample: p.Identify,
		Evidence: s.evidence()}
	return s
}

func (s *serviceRun) start(t *testing.T) {
	t.Helper()
	var err error
	s.service, err = StartOwner(t.Context(), s.destination, s.access.Endpoint.Worker, s.pins)
	s.check(err)
	owner, ok := s.service.owner.(*destinationOwner)
	if !ok {
		t.Fatal("missing owner")
	}
	s.worker = owner.worker
	s.config.BootstrapBusy = s.service
	if s.access.Endpoint.Local {
		s.config.Owner = s.service
	} else {
		remote := SSHOwner{
			Executable: s.config.SSHExecutable, SpotPin: s.config.SpotPin,
			Host:              s.access.Endpoint.SSHHost,
			AuthenticatedPeer: func() (fleet.Authority, bool) { return s.peer, true },
		}
		status, err := remote.Owner(t.Context())
		s.check(err)
		s.check(s.pins.Check(status, s.Now(), ProtocolVersion))
		s.config.BootstrapBusy = remote
	}
	s.controller, err = NewExecutor(s.config)
	s.check(err)
}

func (s *serviceRun) markerPaths(t *testing.T) []string {
	t.Helper()
	o := s.loadOwner()
	digest, err := messageDigest(o.Plan.Fence)
	s.check(err)
	bootstrap, err := (&gateBusy{root: s.destination.PrivateRoot}).path(o.Plan.Fence, bootstrapID(digest))
	s.check(err)
	paths := []string{bootstrap, s.marker(o)}
	if paths[0] == paths[1] {
		t.Fatal("shared marker")
	}
	for _, path := range paths {
		file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
		s.check(err)
		err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		s.check(file.Close())
		if !errors.Is(err, unix.EWOULDBLOCK) {
			t.Fatal("missing destination custody")
		}
	}
	return paths
}

func (s *serviceRun) authorizeLaunch(t *testing.T) *wire.Frame {
	t.Helper()
	ctx := t.Context()
	plan, blobs, err := s.controller.cfg.Builder.Build(ctx, s.exec, s.access)
	s.check(err)
	s.check(blobs.Close())
	in := Intent{
		Plan:    plan,
		Grant:   s.exec.Grant,
		Binding: s.exec.Binding,
		Route:   s.exec.Route,
		Report:  Report{Fence: plan.Fence, Residue: true},
	}
	_, err = s.controller.cfg.State.Save(ctx, s.key, 0, in)
	s.check(err)
	launch := supervisionLaunch()
	launch.Fence = plan.Fence
	launch.Version = ProtocolVersion
	_, err = s.service.auth.Authorize(ctx, launch)
	s.check(err)
	return launch
}

func TestFleetR9_OwnerService(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	for _, name := range []string{"local", "ssh"} {
		t.Run(name, func(t *testing.T) {
			s := installedRun(t, kit, name == "ssh")
			s.start(t)
			var paths []string
			s.exercise(t, "worker-collect", func() {
				paths = s.markerPaths(t)
				if name == "ssh" {
					auditSSH(t, filepath.Dir(s.config.SSHExecutable)+"/", s.access.Endpoint.SSHHost)
				}
			})
			for _, path := range paths {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("destination marker not released")
				}
			}
		})
	}
	t.Run("busy-custody", func(t *testing.T) {
		s := installedRun(t, kit, false)
		s.start(t)
		ctx := t.Context()
		fence := s.authorizeLaunch(t).Fence
		endpoint := s.access.Endpoint
		bootstrap := SessionBootstrap{Busy: s.service}
		binding := OwnerConnection{endpoint, fence, s.exec.Grant}
		if file, err := s.service.ConnectOwner(ctx, binding); file != nil || err == nil {
			t.Fatal("connected without destination protection")
		}
		s.check(bootstrap.Ensure(ctx, fence, endpoint))
		if !s.service.busy.bootstrapHeld(fence) {
			t.Fatal("unprotected transfer")
		}
		if bootstrap.Cleanup(ctx, fence, endpoint) == nil {
			t.Fatal("released without receipt")
		}
		report, err := s.controller.Cancel(ctx, s.key)
		s.check(err)
		if report.Cleanup == nil || s.service.busy.bootstrapHeld(fence) {
			t.Fatal("cancellation left bootstrap custody")
		}
	})
	t.Run("recovered", func(t *testing.T) {
		s := installedRun(t, kit, false)
		path := filepath.Join(s.destination.PrivateRoot, "ownership-incomplete")
		s.check(os.WriteFile(path, []byte("truncated"), 0o600))
		if service, err := StartOwner(
			t.Context(),
			s.destination,
			s.peer,
			s.pins,
		); service != nil ||
			!errors.Is(err, errResidue) {
			t.Fatal("published before recovery")
		}
		s.check(os.Remove(path))
		ctx := t.Context()
		plan, blobs, err := s.controller.cfg.Builder.Build(ctx, s.exec, s.access)
		s.check(err)
		s.check(blobs.Close())
		previous := s.worker.destination.attempt(s.key)
		s.check(previous.closeUnprepared(ctx, ownerInspect(plan.Fence)))
		s.start(t)
		recovered := s.worker.destination.attempt(s.key)
		if recovered.revision == 0 || !proto.Equal(previous.owner.Cleanup, recovered.owner.Cleanup) {
			t.Fatal("service published without recovering durable receipt")
		}
		status, err := s.service.Owner(t.Context())
		if err != nil || !status.Recovered {
			t.Fatal("missing recovered owner")
		}
	})
	for _, name := range []string{"stale-grant", "foreign-owner", "missing-authority"} {
		t.Run(name, func(t *testing.T) {
			s := installedRun(t, kit, false)
			s.start(t)
			launch := s.authorizeLaunch(t)
			switch name {
			case "stale-grant":
				next := proto.CloneOf(s.exec.Grant.Attempt)
				next.SupersedesRecordId = next.RecordId
				next.RecordId = "replacement"
				s.appendRecords(next)
			case "foreign-owner":
				s.peer.Mapping = "replaced"
			case "missing-authority":
				s.offline = true
			}
			if _, err := s.service.auth.Authorize(t.Context(), launch); err == nil || len(s.manager.groups) != 0 {
				t.Fatal("unverified launch")
			}
		})
	}
	t.Run("reconnect", func(t *testing.T) {
		s := installedRun(t, kit, true)
		s.start(t)
		ctx, drop := context.WithCancel(t.Context())
		defer drop()
		done, resume := s.runUntil(ctx, t, "execution")
		paths := s.markerPaths(t)
		drop()
		close(resume)
		if result := <-done; result.err == nil || !result.report.Residue {
			t.Fatal("lost live custody")
		}
		observer := &reattachedObserver{paperRun: s.paperRun}
		report, err := s.controller.Reconcile(t.Context(), s.key, observer)
		s.check(err)
		if !observer.attached || report.Cleanup == nil || len(s.manager.groups) != 1 {
			t.Fatal("lost or replayed scope")
		}
		for _, path := range paths {
			if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unreleased custody")
			}
		}
	})
}

func TestFleetR9_FixedRecovery(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	t.Run("restart-with-durable-custody", func(t *testing.T) {
		s := installedRun(t, kit, false)
		s.collectedHandoff(t)
		before := s.loadOwner()
		auth, ok := s.destination.Authority.(*DestinationAuthority)
		if !ok {
			t.Fatal("missing private authority")
		}
		// The stream yielded a valid grant, but the authenticated connection
		// disappeared while the recovery read was in flight.
		generation := 0
		auth.Continuity = func() func() bool {
			start := generation
			return func() bool { return start == generation }
		}
		read := s.evidence()
		auth.Evidence = func(ctx context.Context, key Key) (OwnerEvidence, error) {
			evidence, err := read(ctx, key)
			if err == nil && generation == 0 {
				generation++
			}
			return evidence, err
		}
		if owner, err := StartOwner(
			t.Context(),
			s.destination,
			s.peer,
			s.pins,
		); owner != nil ||
			!errors.Is(err, errResidue) {
			t.Fatal("recovered without authenticated evidence", err)
		}
		if after := s.loadOwner(); after.BusyID != before.BusyID || !proto.Equal(after.Status, before.Status) ||
			after.Cleanup != nil {
			t.Fatal("failed recovery changed custody")
		}
		if generation != 1 {
			t.Fatal("recovery missed link rotation")
		}
		marker, err := openMarker(s.marker(before))
		s.check(err)
		lockErr := unix.Flock(int(marker.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		s.check(marker.Close())
		if !errors.Is(lockErr, unix.EWOULDBLOCK) {
			t.Fatal("lost busy protection", lockErr)
		}
		s.start(t)
		attempt := s.worker.destination.attempt(s.key)
		if attempt.revision == 0 || !proto.Equal(attempt.owner.Receipt, before.Receipt) || len(s.manager.groups) != 1 {
			t.Fatal("lost or repeated durable work")
		}
		report, err := s.controller.Reconcile(t.Context(), s.key, s.paperRun)
		s.check(err)
		if report.Cleanup == nil || !report.Cleanup.BusyReleased || len(s.manager.groups) != 1 {
			t.Fatal("lost disposition")
		}
		t.Log("checked restart after link rotation during grant read, same receipt and one launch through cleanup")
	})
	t.Run("superseded-during-read", func(t *testing.T) {
		s := installedRun(t, kit, false)
		s.start(t)
		launch := s.authorizeLaunch(t)
		s.service.auth.Continuity = func() func() bool { return func() bool { return true } }
		read := s.service.auth.Evidence
		stale, err := read(t.Context(), s.key)
		s.check(err)
		next := proto.CloneOf(s.exec.Grant.Attempt)
		next.SupersedesRecordId = next.RecordId
		next.RecordId = "new-attempt"
		s.appendRecords(next)
		reads := 0
		s.service.auth.Evidence = func(ctx context.Context, key Key) (OwnerEvidence, error) {
			reads++
			if reads == 1 {
				return stale, nil
			}
			return read(ctx, key)
		}
		if _, err := s.service.auth.Authorize(t.Context(), launch); err == nil || reads != 2 {
			t.Fatal("accepted stale grant", reads)
		}
	})
}

// A held exclusion is durable in the owner's private root. The real owner
// refuses competing custody for that root until its exact lease is released.
func TestFleetR12_ActivityExclusionRefusesCompetingWork(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s := installedRun(t, kit, false)
	s.start(t)
	ctx := t.Context()
	fence := s.authorizeLaunch(t).Fence
	digest, err := messageDigest(fence)
	s.check(err)
	id := bootstrapID(digest)
	root := s.destination.PrivateRoot
	owner, err := NewActivityOwner(root, s.service.host.BootID, 1,
		&fixedInventory{view: soleView(activityWant)}, func() time.Time { return activityNow })
	s.check(err)
	lease, err := owner.Acquire(ctx, activityWant)
	s.check(err)

	if err := s.service.Acquire(ctx, fence, id); err == nil || s.service.busy.bootstrapHeld(fence) {
		t.Fatalf("competing custody admitted under a held exclusion: %v", err)
	}
	s.check(owner.Release(ctx, lease))
	s.check(s.service.Acquire(ctx, fence, id))
	s.check(s.service.busy.Release(ctx, fence, id))
}

// Custody decided while an exclusion is being decided on the same root would
// start a bootstrap under a lease that is about to be published. It is refused.
func TestFleetR12_CustodyCannotStartWhileExclusionIsDecided(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s := installedRun(t, kit, false)
	s.start(t)
	ctx := t.Context()
	fence := s.authorizeLaunch(t).Fence
	digest, err := messageDigest(fence)
	s.check(err)
	id := bootstrapID(digest)
	root := s.destination.PrivateRoot
	var custody error
	inv := &hookInventory{view: soleView(activityWant), hook: func() {
		custody = s.service.Acquire(ctx, fence, id)
	}}
	owner, err := NewActivityOwner(root, s.service.host.BootID, 1, inv, func() time.Time { return activityNow })
	s.check(err)
	lease, err := owner.Acquire(ctx, activityWant)
	s.check(err)
	if custody == nil || s.service.busy.bootstrapHeld(fence) {
		s.check(s.service.busy.Release(ctx, fence, id))
		t.Fatalf("custody admitted while an exclusion was being decided: %v", custody)
	}
	s.check(owner.Release(ctx, lease))
	s.check(s.service.Acquire(ctx, fence, id))
	s.check(s.service.busy.Release(ctx, fence, id))
}

// The destination's exclusion owner is nil and closed by default. Only an owner
// bound to this service's own private root is ever offered to the SSH branch.
func TestFleetR12_ActivityExclusionIsClosedByDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s := installedRun(t, kit, false)
	s.start(t)
	if s.service.activity != nil {
		t.Fatal("an exclusion owner was wired by default")
	}
	if _, err := s.service.activityExclusion(); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("closed service offered an exclusion: %v", err)
	}
	foreign, err := NewActivityOwner(t.TempDir(), s.service.host.BootID, 1,
		&fixedInventory{view: soleView(activityWant)}, func() time.Time { return activityNow })
	s.check(err)
	s.service.activity = foreign
	if _, err := s.service.activityExclusion(); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("exclusion owner for a foreign root was offered: %v", err)
	}
	own, err := NewActivityOwner(s.destination.PrivateRoot, s.service.host.BootID, 1,
		&fixedInventory{view: soleView(activityWant)}, func() time.Time { return activityNow })
	s.check(err)
	s.service.activity = own
	if got, err := s.service.activityExclusion(); err != nil || got != own {
		t.Fatalf("own exclusion owner not offered: %v", err)
	}
}

// An absent private root is created by the existing secure initialization before
// custody takes the activity lock. It is never admitted without that lock.
func TestFleetR12_MissingRootIsInitializedBeforeCustodyLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	s := installedRun(t, kit, false)
	s.start(t)
	ctx := t.Context()
	fence := s.authorizeLaunch(t).Fence
	digest, err := messageDigest(fence)
	s.check(err)
	id := bootstrapID(digest)
	absent := filepath.Join(t.TempDir(), "absent")
	original := s.service.busy.root
	s.service.busy.root = absent
	defer func() { s.service.busy.root = original }()
	_ = s.service.Acquire(ctx, fence, id)
	info, err := os.Stat(absent)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("absent root was not initialized before custody: %v", err)
	}
}

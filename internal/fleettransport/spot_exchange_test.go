package fleettransport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type spotBoundary struct {
	request, reply       *os.File
	once                 sync.Once
	err                  error
	bytes                int
	reading, interrupted chan struct{}
}

func (p *spotBoundary) Read(data []byte) (int, error) {
	if p.bytes == 0 {
		close(p.reading)
	}
	n, err := p.reply.Read(data)
	if err != nil {
		close(p.interrupted)
	}
	p.bytes += n
	return n, err
}

func (p *spotBoundary) Write(data []byte) (int, error) { return p.request.Write(data) }

func (p *spotBoundary) Close() error {
	p.once.Do(func() { p.err = errors.Join(p.request.Close(), p.reply.Close()) })
	return p.err
}

// The fake remote command joins its stdio to the test service via private
// FIFOs. Only the synthetic SSH executable sees the local agent socket.
func instrumentSpot(t *testing.T) (string, *spotBoundary) {
	t.Helper()
	root := t.TempDir() + "/"
	syntheticSSH(t, root)
	python, err := exec.LookPath("python3")
	sourceOK(t, err)
	fifo := func(name string) *os.File {
		sourceOK(t, unix.Mkfifo(root+name, 0o600))
		file, err := os.OpenFile(root+name, os.O_RDWR|unix.O_NONBLOCK, 0)
		sourceOK(t, err)
		return file
	}
	pipes := &spotBoundary{
		request:     fifo("request"),
		reply:       fifo("reply"),
		reading:     make(chan struct{}),
		interrupted: make(chan struct{}),
	}
	t.Cleanup(func() { sourceOK(t, pipes.Close()) })
	script := fmt.Sprintf(`#!%s -I
import os,sys
assert "SSH_AUTH_SOCK" not in os.environ
with open(%q,"rb") as request, open(%q,"wb",buffering=0) as reply:
    sys.stdout.buffer.write(request.readline())
    sys.stdout.buffer.flush()
    reply.write(sys.stdin.buffer.readline())
    sys.stdout.buffer.write(request.read(1))
    sys.stdout.buffer.flush()
`, python, root+"request", root+"reply")
	runtimeWrite(t, root+".local/libexec/orrery-fleet-owner-read", script, 0o700)
	return root, pipes
}

type spotCounts struct{ reads, denied, reconnects int }

func (c *spotCounts) check(t *testing.T, want spotCounts) {
	t.Helper()
	if *c != want {
		t.Fatalf("counts %+v want %+v", *c, want)
	}
	t.Logf("successful reads=%d denied disclosures=%d fresh reconnects=%d", c.reads, c.denied, c.reconnects)
}

func spotPins(s *serviceRun) SpotBinding {
	controller := s.peer.Snapshot()
	controller.Name = "journal"
	controller.Machine = &fv.FleetMachine{MachineId: "journal", Incarnation: "service-boot"}
	controller.Worker, controller.Controller, controller.OriginPC = false, true, false
	return SpotBinding{
		Controller: controller, Worker: s.peer,
		ControlService: ServiceIdentity{
			Principal: "control-login", Process: "journal-process", Revision: "release",
		},
		DestinationService: ServiceIdentity{
			Principal: "owner-login", Process: "owner-process", Revision: "release",
		},
		Origin: s.exec.Grant.Request.Origin, Route: s.exec.Route, Host: s.access.Endpoint.SSHHost,
	}
}

func (c *spotCounts) attempt(t *testing.T, s *serviceRun, mode string) {
	t.Helper()
	b := spotPins(s)
	in, _, loadErr := s.controller.cfg.State.Load(t.Context(), s.key)
	s.check(loadErr)
	b.Fence = in.Plan.Fence
	b.HostKey = "ssh-ed25519 synthetic"
	if mode == "wrong-origin" {
		b.Origin = &fv.FleetMachine{MachineId: "foreign", Incarnation: "other"}
	}
	if mode == "wrong-alias" {
		b.Host = "other.invalid"
	}
	signer, signErr := NewSpotSigner(b)
	s.check(signErr)
	b = signer.Binding()
	root, pipes := instrumentSpot(t)
	revoked := make(chan struct{})
	proof := SpotProof{func() (SpotBinding, bool) { return b, true }, revoked}
	remote := proof
	switch mode {
	case "missing-proof":
		remote = SpotProof{}
	case "wrong-incarnation", "wrong-process":
		wrong := b.snapshot()
		if mode == "wrong-process" {
			wrong.ControlService.Process = "other"
		} else {
			wrong.Worker.Machine.Incarnation = "successor"
		}
		remote.Current = func() (SpotBinding, bool) { return wrong, true }
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	destination := SpotDestination{Binding: b, Live: proof, Accept: func(context.Context) (SpotSession, error) {
		return SpotSession{pipes, proof}, nil
	}}
	service, stop := context.WithCancel(t.Context())
	defer stop()
	link, err := destination.Open(service, b.ControlService)
	sourceOK(t, err)
	if peer, ok := link.Peer(); !ok || !sameOwner(b.Controller, peer) {
		t.Fatal("controller binding")
	}
	ssh := SpotSSH{
		Executable: root + "ssh", SpotPin: syntheticPin(t, root),
		Binding: b,
		Authenticate: func(_ context.Context, process *os.Process) (SpotProof, error) {
			if process == nil {
				return SpotProof{}, ErrLinkLost
			}
			return remote, nil
		},
	}
	done := make(chan error, 1)
	go func() {
		err := ssh.Serve(ctx, b.ControlService, func(ctx context.Context, stream EvidenceStream) error {
			switch mode {
			case "revoked-peer":
				<-pipes.reading
				close(revoked)
				<-pipes.interrupted
			case "control-loss":
				return errors.Join(ErrLinkLost, stream.Close())
			case "cancellation":
				<-pipes.reading
				stop()
				<-pipes.interrupted
				cancel()
			}
			origin, controller := net.Pipe()
			signed := make(chan error, 1)
			go func() { signed <- signer.ServeSession(ctx, s.controller, SpotSession{controller, remote}) }()
			relayErr := RelaySpotRead(ctx, stream, SpotSession{origin, remote})
			err := errors.Join(relayErr, <-signed)
			cancel()
			return err
		})
		done <- errors.Join(err, pipes.Close())
	}()
	var used EvidenceStream
	read, err := ControllerSource(b.Controller, func(ctx context.Context) (EvidenceStream, error) {
		stream, openErr := link.Exchange(ctx)
		used = stream
		return stream, openErr
	})(t.Context(), s.key)
	serveErr := <-done
	if mode == "revoked-peer" || mode == "cancellation" {
		if _, live := link.Peer(); live {
			t.Fatal("retired peer remained live")
		}
	}
	if err != nil {
		if serveErr == nil || pipes.bytes != 0 || read.Binding != "" || read.History.Request != nil {
			t.Fatal("disclosure on failed exchange")
		}
		c.denied++
		return
	}
	if !errors.Is(serveErr, context.Canceled) || read.Binding == "" || !sameGrant(read.Intent.Grant, s.exec.Grant) ||
		read.History.ValidateLinks() != nil {
		t.Fatalf("invalid fenced read: %v", serveErr)
	}
	args := strings.Split(string(routeFile(t, root+"args")), "\x00")
	if len(args) < 3 || !slices.Equal(args[len(args)-3:], []string{"--", b.Host, remoteOwnerRead}) ||
		!slices.Contains(args, "-oStrictHostKeyChecking=yes") || !slices.Contains(args, "-oClearAllForwardings=yes") {
		t.Fatal("unsafe journal SSH command")
	}
	if mode == "single-read" {
		if _, err = used.Write([]byte("another request")); err == nil {
			t.Fatal("reused retired session")
		}
	}
	if mode == "reconnect" && c.denied == c.reconnects+1 {
		c.reconnects++
	}
	c.reads++
}

func TestFleetR9_SpotExchange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	for _, name := range []string{"authenticated", "missing-proof", "wrong-incarnation", "revoked-peer", "single-read",
		"control-loss", "work-loss", "reconnect", "cancellation", "superseded", "wrong-origin", "wrong-process", "wrong-alias"} {
		t.Run(name, func(t *testing.T) {
			var counts spotCounts
			for _, origin := range []string{"atlas", "boreal"} {
				kit.execution.Binding.Origin = &fv.FleetMachine{MachineId: origin, Incarnation: "boot-" + origin}
				s := spotRun(t, kit)
				s.start(t)
				t.Logf("origin=%s", origin)
				if name == "work-loss" || name == "control-loss" {
					exerciseSpotLoss(t, s, &counts, name)
					continue
				}
				s.authorizeLaunch(t)
				if name == "superseded" {
					next := proto.CloneOf(s.exec.Grant.Attempt)
					next.SupersedesRecordId = next.RecordId
					next.RecordId = "replacement"
					s.appendRecords(next)
				}
				if name == "reconnect" {
					counts.attempt(t, s, "revoked-peer")
				}
				counts.attempt(t, s, name)
			}
			switch name {
			case "authenticated", "single-read", "work-loss":
				counts.check(t, spotCounts{reads: 2})
			case "reconnect":
				counts.check(t, spotCounts{reads: 2, denied: 2, reconnects: 2})
			default:
				counts.check(t, spotCounts{denied: 2})
			}
		})
	}
}

func exerciseSpotLoss(t *testing.T, s *serviceRun, c *spotCounts, name string) {
	t.Helper()
	ctx, drop := context.WithCancel(t.Context())
	defer drop()
	done, resume := s.runUntil(ctx, t, "execution")
	if name == "control-loss" {
		c.attempt(t, s, name)
	}
	drop()
	close(resume)
	if result := <-done; result.err == nil || !result.report.Residue {
		t.Fatal("lost live work")
	}
	s.markerPaths(t)
	if name == "work-loss" {
		c.attempt(t, s, name)
	}
	observer := &reattachedObserver{paperRun: s.paperRun}
	report, err := s.controller.Reconcile(t.Context(), s.key, observer)
	s.check(err)
	if report.Cleanup == nil || !observer.attached || len(s.manager.groups) != 1 {
		t.Fatal("lost custody or replayed work")
	}
}

// Move the portable grant off the origin before recording it in a fresh journal.
func spotRun(t *testing.T, kit paperKit) *serviceRun {
	t.Helper()
	s := installedRun(t, kit, true)
	s.config.SpotPin = syntheticPin(t, t.TempDir()+"/")
	worker := &fv.FleetMachine{MachineId: "cloud-box", Incarnation: "instance-A"}
	grant := s.exec.Grant
	grant.Lease.GetLease().Machine = worker
	grant.Attempt.GetAttempt().Machine = worker
	s.path = t.TempDir() + "/spot-journal"
	storetest.Seed(t, s.path)
	s.restart()
	s.config.Journal = s.Store
	s.check(s.SaveFleetRequest(t.Context(), grant.Request))
	s.appendRecords(grant.Board, grant.Ruling, grant.Lease, grant.Attempt)
	ep := &s.access.Endpoint
	ep.Worker.OriginPC = false
	ep.Worker.Name = "cloud-box"
	ep.Worker.Machine = worker
	ep.Worker.LaunchedClass = s.exec.Route.Class
	ep.Observation.Host = ep.Worker.Name
	ep.Observation.Machine = worker
	ep.Reach.Destination = worker
	s.peer = ep.Worker
	candidate := &s.access.Candidate
	candidate.Destination = worker
	inv := &candidate.Inventory
	inv.Hosts = append(inv.Hosts, ep.Worker)
	class := &inv.Classes[0]
	class.Hosts = nil
	class.Launcher = inv.Hosts[0].Name
	class.Most = new(1)
	class.SpotOnly = true
	class.BudgetUSD = new(1.0)
	inv.Facts.Providers = []fleet.Provider{{
		Class: class.Name, Launcher: class.Launcher, Freshness: inv.Facts.Origin.Freshness, BudgetRemaining: new(1.0),
		Instances: []fleet.Instance{{ID: ep.Worker.Name, Machine: worker, Spot: true}},
	}}
	auth, ok := s.destination.Authority.(*DestinationAuthority)
	if !ok {
		t.Fatal("missing authority")
	}
	auth.Evidence = func(ctx context.Context, key Key) (OwnerEvidence, error) { return s.evidence()(ctx, key) }
	inv.Routes[0] = ep.Reach
	inv.Facts.Machines = append(inv.Facts.Machines, ep.Observation)
	return s
}

func syntheticPin(t *testing.T, root string) SSHResolver {
	t.Helper()
	key := SSHKey{File: root + "known_hosts", Key: "ssh-ed25519 synthetic"}
	sourceOK(t, os.WriteFile(key.File, []byte("orrery-spot "+key.Key+"\n"), 0600))
	return func(context.Context, string, fleet.Authority) (SSHKey, error) { return key, nil }
}

// TestServeEquipmentSSHRefusesNonProbes checks the origin restriction before
// any process starts. The fake ssh executable leaves a marker if it runs, and
// the pin file is valid, so only the equipment check can stop the request.
func TestServeEquipmentSSHRefusesNonProbes(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := filepath.Join(dir, "ssh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\nprintf S\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEquipmentOnlyTest"
	file := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(file, []byte("orrery-spot "+key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pin := SSHKey{File: file, Key: key, Session: "session"}
	for _, command := range []string{
		remoteOwnerRead,
		remoteSpotBootstrap,
		remoteSpotBootstrap + " export",
		remoteBootstrap,
		remoteInstall,
		remoteInstall + " ready",
		remoteControl,
		"ls /",
	} {
		req := SSHRequest{Host: "worker@host", Key: key, Session: pin.Session, Command: command}
		err := ServeEquipmentSSH(t.Context(), script, pin, req, nil, refusedStream{t})
		if !errors.Is(err, errRoute) {
			t.Fatalf("equipment command %q: err = %v, want refusal", command, err)
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Fatalf("equipment command %q started a process", command)
		}
	}
}

// refusedStream fails the test if any byte crosses a refused exchange.
type refusedStream struct{ t *testing.T }

func (s refusedStream) Read([]byte) (int, error) {
	s.t.Error("refused exchange read the stream")
	return 0, errRoute
}

func (s refusedStream) Write([]byte) (int, error) {
	s.t.Error("refused exchange wrote the stream")
	return 0, errRoute
}

func (refusedStream) Close() error { return nil }

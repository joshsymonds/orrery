package fleettransport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type ownerSite struct{ run *paperRun }

func (s ownerSite) Current(context.Context, Grant, fleet.Route) (Access, error) {
	a := s.run.access
	a.Policy = s.run.policy
	return a, nil
}

// Stand in for the private journal mirror and kernel isolation service only.
// Neither the authenticated local observations nor the intent lookup goes
// through the helper. Use a fresh destination, never the R7 session adapter.
func startOwner(t *testing.T, p *paperRun, remote bool) *destinationOwner {
	t.Helper()
	home := t.TempDir() + "/"
	p.destination.PrivateRoot = filepath.Join(home, ".local/state/orrery/fleet-owner")
	p.check(os.MkdirAll(p.destination.PrivateRoot, 0o700))
	runtimeWrite(t, filepath.Join(p.destination.PrivateRoot, "unrelated"), "untouched", 0o600)
	p.config.LocalSession = nil
	if remote {
		t.Setenv("SSH_AUTH_SOCK", "/synthetic/agent")
		syntheticSSH(t, home)
		p.config.SSHExecutable = home + "ssh"
		p.access.Endpoint.Local = false
		p.access.Endpoint.SSHHost = "synthetic.invalid"
		installed := filepath.Join(home, ".local/libexec/orrery-fleet-helper")
		runtimeWrite(t, installed, string(routeFile(t, p.helper)), 0o700)
	}
	p.destination.Authority = &DestinationAuthority{
		Clock:   p.destination.Clock,
		Site:    ownerSite{p},
		Journal: p.Store,
		Sample:  p.Identify,
		Lookup: func(ctx context.Context, k Key) (Intent, error) {
			in, _, err := (intentFiles{p.config.PrivateRoot}).Load(ctx, k)
			return in, err
		},
	}
	owner, err := NewOwnerFactory()(t.Context(), p.destination)
	p.check(err)
	o, ok := owner.(*destinationOwner)
	if !ok {
		t.Fatal("unexpected owner")
	}
	p.worker = o.worker
	p.config.Owner = owner
	p.controller, err = NewExecutor(p.config)
	p.check(err)
	return o
}

func TestFleetR9_WorkerHandoff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	for _, route := range []string{"local", "SSH"} {
		t.Run(route, func(t *testing.T) {
			p := kit.start(t)
			ctx := t.Context()
			owner := startOwner(t, p, route == "SSH")
			plan, blobs, err := p.controller.cfg.Builder.Build(ctx, p.exec, p.access)
			p.check(err)
			p.check(blobs.Close())
			grant := p.exec.Grant
			binding := OwnerConnection{p.access.Endpoint, plan.Fence, grant}
			if fd, err := owner.ConnectOwner(ctx, binding); err == nil || fd != nil {
				t.Fatal("missing independent intent authorized")
			}
			_, err = p.controller.cfg.State.Save(
				ctx,
				p.key,
				0,
				Intent{
					Plan:    plan,
					Grant:   grant,
					Binding: p.exec.Binding,
					Route:   p.exec.Route,
					Report:  Report{Fence: plan.Fence, Residue: true},
				},
			)
			p.check(err)
			cfg := p.config
			cfg.Owner = nil
			if route == "SSH" {
				socket := filepath.Join(p.destination.PrivateRoot, "owner/session")
				p.check(os.Rename(socket, socket+".absent"))
			}
			missing, err := NewExecutor(cfg)
			p.check(err)
			if l, err := missing.cfg.Links.Connect(ctx, grant, p.exec.Route, plan); err == nil || l != nil {
				t.Fatal("missing handoff accepted")
			}
			if route == "SSH" {
				socket := filepath.Join(p.destination.PrivateRoot, "owner/session")
				p.check(os.Rename(socket+".absent", socket))
			}
			forged := grant
			forged.Request = proto.CloneOf(grant.Request)
			forged.Request.Argv = []string{"replacement"}
			if l, err := p.controller.cfg.Links.Connect(ctx, forged, p.exec.Route, plan); err == nil || l != nil {
				t.Fatal("different grant body accepted")
			}
			link, err := p.controller.cfg.Links.Connect(ctx, grant, p.exec.Route, plan)
			p.check(err)
			p.check(link.Send(ctx, ownerInspect(plan.Fence)))
			reply, err := link.Receive(ctx)
			p.check(err)
			if reply.GetStatus().GetPhase() != wire.Phase_PHASE_NOT_STARTED {
				t.Fatal("wrong owner")
			}
			// A valid session and current grant alone do not confer stop authority.
			cancel := &wire.Frame{
				Version:   ProtocolVersion,
				Fence:     plan.Fence,
				Operation: &wire.Frame_Cancel{Cancel: &wire.Cancel{}},
			}
			p.check(link.Send(ctx, cancel))
			if frame, loss := link.Receive(ctx); frame != nil || !errors.Is(loss, ErrLinkLost) {
				t.Fatal("unrequested cancellation accepted")
			}
			if _, _, err = (ownershipFiles{p.destination.PrivateRoot}).Load(
				ctx,
				p.key,
			); !errors.Is(
				err,
				os.ErrNotExist,
			) {
				t.Fatal("unauthorized cancellation created a tombstone")
			}
			p.check(link.Close())
			next := proto.CloneOf(grant.Attempt)
			next.SupersedesRecordId = next.RecordId
			next.RecordId = "replacement"
			p.appendRecords(next)
			if stale, err := p.controller.cfg.Links.Connect(
				ctx,
				grant,
				p.exec.Route,
				plan,
			); err == nil ||
				stale != nil {
				t.Fatal("superseded destination grant accepted")
			}
			p.check(p.controller.cfg.Links.Cleanup(ctx, grant, p.exec.Route, plan.Fence))
			t.Log(
				"verified sealed installed helper + connected fd 4; missing owner, mismatched grant, superseded attempt and unsolicited Cancel refused; exact owner Inspect succeeded",
			)
		})
	}
}

func disconnectOwner(t *testing.T, p *paperRun) Ownership {
	t.Helper()
	ctx, drop := context.WithCancel(t.Context())
	defer drop()
	done, resume := p.runUntil(ctx, t, "execution")
	p.auditHeld(t, "execution")
	drop()
	close(resume)
	if result := <-done; result.err == nil || !result.report.Residue {
		t.Fatal("link loss settled a live attempt")
	}
	live := p.loadOwner()
	if live.Status.CancelRequested || live.Status.Phase != wire.Phase_PHASE_RUNNING {
		t.Fatal("disconnect cancelled accepted work")
	}
	return live
}

// Finish only once progress from the original live scope is visible over
// the replacement SSH session. A receipt-only reconnect cannot pass.
type reattachedObserver struct {
	*paperRun
	attached bool
}

func (o *reattachedObserver) Pulse(ctx context.Context, fence *wire.Fence, reading *fv.FleetReadings) error {
	if err := o.paperRun.Pulse(ctx, fence, reading); err != nil {
		return err
	}
	if !o.attached {
		o.attached = true
		return o.finishCommand(ctx)
	}
	return nil
}

func TestFleetR9_DestinationOwner(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := makePaper(t).start(t)
	startOwner(t, p, true)
	ctx := t.Context()
	if duplicate, err := NewOwnerFactory()(ctx, p.destination); duplicate != nil || !errors.Is(err, errResidue) {
		t.Fatal("second destination owner published")
	}
	live := disconnectOwner(t, p)
	observer := &reattachedObserver{paperRun: p}
	controller, err := NewExecutor(p.config)
	p.check(err)
	report, err := controller.Reconcile(ctx, p.key, observer)
	p.check(err)
	after := p.loadOwner()
	if !observer.attached || !sameScope(live.Scope, after.Scope) || report.Cleanup == nil ||
		!after.Cleanup.BusyReleased ||
		after.Status.CancelRequested {
		t.Fatal("reattach changed scope or lost custody")
	}
	p.manager.mu.Lock()
	starts := len(p.manager.groups)
	p.manager.mu.Unlock()
	if starts != 1 {
		t.Fatalf("launch count %d", starts)
	}
	if _, err := os.Stat(filepath.Dir(live.Root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("attempt survived cleanup")
	}
	commit, err := controller.ReadResult(ctx, p.key)
	p.check(err)
	if !proto.Equal(commit.Receipt, after.Receipt) || commit.Receipt.Result.GetExitStatus() != 75 ||
		commit.Receipt.Stdout.Sha256 != fixtureHash("started:[redacted]\nbase="+p.base+"\n") {
		t.Fatal("committed result did not preserve redacted streams and exit status")
	}

	t.Log(
		"disconnected during live execution; recovered same protected destination, second owner refused, reattached with one start, redacted sealed result and busy cleanup",
	)
}

func TestFleetR9_OriginSource(t *testing.T) {
	rig := newControllerRig(t)
	cfg := ExecutorConfig{Hooks: rig.cfg.Hooks, Journal: rig, Authority: rig,
		BootstrapBusy: heldBootstrap{}, Owner: gateOwner{},
		HelperExecutable: "/worker", PrivateRoot: t.TempDir()}
	sourceOK(t, os.Chmod(cfg.PrivateRoot, 0o700))
	source := func(_ context.Context, b fleet.Binding) (Builder, error) {
		if b.Checkout.Host != "origin" {
			return nil, errSource
		}
		return rig, nil
	}
	controller, err := NewManagedExecutor(cfg, rig, source)
	if err != nil {
		t.Fatal(err)
	}
	if controller.cfg.Binder != rig {
		t.Fatal("lost installation binder")
	}
	in := rig.exec
	in.Binding.Checkout.Host = "origin"
	_, blobs, err := controller.cfg.Builder.Build(t.Context(), in, rig.access)
	if err != nil {
		t.Fatal(err)
	}
	sourceOK(t, blobs.Close())
	in.Source.BaseCommit = "substituted"
	if _, blobs, err := controller.cfg.Builder.Build(t.Context(), in, rig.access); err == nil || blobs != nil {
		t.Fatal("accepted comparison outside the binding")
	}
	in.Source.BaseCommit = rig.exec.Source.BaseCommit
	in.Binding.Checkout.Host = "unknown"
	if _, blobs, err := controller.cfg.Builder.Build(t.Context(), in, rig.access); err == nil || blobs != nil {
		t.Fatal("reused builder for unknown origin")
	}
}

package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

type recoveryProbe struct {
	nodeInstallation
	pins    fleet.ExecutionPins
	wait    chan chan time.Time
	sample  func()
	samples int
}

func (p *recoveryProbe) After(time.Duration) <-chan time.Time {
	tick := make(chan time.Time)
	p.wait <- tick
	return tick
}

func (p *recoveryProbe) Installed(context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
	return p.Binding, p.pins, nil
}

func (p *recoveryProbe) Sample(context.Context) (fleettransport.WorkerIdentity, error) {
	p.samples++
	if p.sample != nil {
		p.sample()
	}
	host := p.Binding
	return fleettransport.WorkerIdentity{
		Helper: p.pins.Helper,
		Runner: p.pins.Runner,
		Observation: fleet.Observation{
			Host:      host.Name,
			Machine:   host.Machine,
			BootID:    host.BootID,
			Mapping:   host.Mapping,
			Freshness: p.Status.Peer.Freshness,
		},
	}, nil
}

type recoveryLink struct {
	controllerLink
	exchanges int
}

func (l *recoveryLink) Exchange(context.Context) (fleettransport.EvidenceStream, error) {
	l.exchanges++
	return nil, fleettransport.ErrLinkLost
}

func checkOwnerLock(t *testing.T, root string) {
	t.Helper()
	dir, err := os.Open(filepath.Join(root, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	lock := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err = dir.Close(); err != nil || !errors.Is(lock, unix.EWOULDBLOCK) {
		t.Fatal("owner lock missing", lock, err)
	}
}

func TestFleetR9_FixedRecovery(t *testing.T) {
	home := inventorytest.New(t)
	p := &recoveryProbe{nodeInstallation: nodeInstallation{Channel: home.Worker}, pins: home.Installed.Pins,
		wait: make(chan chan time.Time, 1)}
	link := &recoveryLink{controllerLink: controllerLink{host: home.Origin.Binding.Snapshot(), offline: true}}
	link.host.Controller = true
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	id := fleetinstall.ServiceIdentity{Principal: "controller", Protocol: fleetinstall.FixedJournal, Revision: "one"}
	var opens int
	var connected <-chan struct{}
	f := &fixedServices{local: fleetinstall.LocalServices{Root: root, Clock: p, Site: p, Measure: p, Probe: p}, id: id,
		open: func(ctx context.Context, want fleetinstall.ServiceIdentity) (fleetinstall.ControllerLink, error) {
			opens++
			if link.offline || want != id {
				return nil, fleettransport.ErrLinkLost
			}
			connected = ctx.Done()
			return link, nil
		}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	t.Run("incompatible-journal", func(t *testing.T) {
		bad := *f
		bad.id.Protocol = fleetinstall.FixedOwner
		if _, e := bad.fixedInstallation(); e == nil || opens != 0 {
			t.Fatal("wrong protocol accepted")
		}
	})
	cfg := nodeConfig{fixed: f}
	read := cfg.nodeOwner(ctx, p.Binding.Name, slog.Default())
	if read == nil {
		t.Fatal("offline executor discarded")
	}
	tick := <-p.wait
	beat := func(t *testing.T, want bool) {
		t.Helper()
		_, _, status, err := read(t.Context())
		if (err == nil) != want || status.Recovered != want || link.exchanges != 0 {
			t.Fatalf(
				"want recovered=%t, got %t, error %v, heartbeat exchanges=%d",
				want,
				status.Recovered,
				err,
				link.exchanges,
			)
		}
	}
	t.Run("initial-offline", func(t *testing.T) {
		beat(t, false)
		if opens != 1 || p.samples != 0 {
			t.Fatal("unexpected startup work")
		}
		if _, err := os.Stat(filepath.Join(root, "owner")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("offline recovery", err)
		}
	})
	link.offline = false
	t.Run("rotation-while-offline", func(t *testing.T) {
		version := p.pins.Policy.Version
		p.pins.Policy.Version = "rotated"
		tick <- p.Now()
		tick = <-p.wait
		beat(t, false)
		if opens != 2 || p.samples != 0 {
			t.Fatal("adopted changed installation during recovery")
		}
		p.pins.Policy.Version = version
	})
	if t.Failed() {
		return
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	// NewWorker measures under the lock, then StartOwner measures again after recovery.
	var recoveries, activeOwners int
	p.sample = func() {
		if p.samples == 1 {
			close(entered)
			<-resume
		} else {
			recoveries++
		}
	}
	tick <- p.Now()
	<-entered
	t.Run("recovery-before-advertisement", func(t *testing.T) {
		checkOwnerLock(t, root)
		beat(t, false)
	})
	t.Run("concurrent-recovery", func(t *testing.T) {
		local := f.local
		local.Controller = link
		worker, err := local.Worker()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = worker.Recover(ctx); err == nil {
			activeOwners++
		}
	})
	close(resume)
	tick = <-p.wait
	p.sample = nil

	if recoveries != 1 || opens != 2 {
		t.Fatal("restoration", recoveries, opens)
	}
	if _, _, status, err := read(ctx); err == nil && status.Recovered {
		activeOwners++
	}
	if activeOwners != 1 {
		t.Fatal("exclusive owner count", activeOwners)
	}
	t.Run("withdrawal", func(t *testing.T) {
		p.sample = func() { link.offline = true }
		beat(t, false)
		p.sample = nil
		checkOwnerLock(t, root)
	})
	t.Run("changed-controller", func(t *testing.T) {
		link.offline = false
		original := link.host.Mapping
		link.host.Mapping = "other"
		tick <- p.Now()
		tick = <-p.wait
		beat(t, false)
		link.host.Mapping = original
	})
	t.Run("reconnect", func(t *testing.T) {
		samples := p.samples
		tick <- p.Now()
		tick = <-p.wait
		if opens != 4 || samples != p.samples {
			t.Fatal("recovered twice or failed to reconnect")
		}
		beat(t, true)
		checkOwnerLock(t, root)
	})
	t.Run("changed-installation", func(t *testing.T) {
		version := p.pins.Helper.Version
		p.sample = func() { p.pins.Helper.Version = "changed" }
		beat(t, false)
		p.sample = nil
		p.pins.Helper.Version = version
		beat(t, true)
		boot := p.Binding.BootID
		p.Binding.BootID = "another-boot"
		beat(t, false)
		p.Binding.BootID = boot
	})
	t.Run("cancellation", func(t *testing.T) {
		cancel()
		<-connected
		beat(t, false)
	})
	t.Logf("checked recoveries=%d active-owners=%d heartbeat exchanges=%d open attempts=%d",
		recoveries, activeOwners, link.exchanges, opens)
}

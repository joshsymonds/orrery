package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

func TestSpotInstallationOwnership(t *testing.T) {
	for _, name := range []string{"vermissian", "gnomon"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			b := newSpotBoundary(t)
			_, initial := b.startReader()
			view := applyBinding(b.spotTest, initial, fleet.CapacityLaunch)
			target := view.Snapshot.Target
			install := providerInstallation(b.spotTest)
			install.Hosts = hostexec.Map{classesWiringHost: b}
			writeRoutingFile(t, filepath.Join(b.config, "orrery", "hosts.toml"), classesWiringHosts+`
[[hosts]]
name="vermissian"
address="localhost:7451"
[[hosts]]
name="gnomon"
address="localhost:7452"
`)
			file, err := hosts.Load(install.Getenv)
			if err != nil {
				t.Fatal(err)
			}
			class := b.inputs.source.Class
			class.Address = "orrery@{name}"
			class.Reach = []string{"vermissian", "gnomon"}
			writeRoutingFile(t, filepath.Join(b.config, "orrery", "classes.toml"), `[[classes]]
name="gates"
address="orrery@{name}"
reach=["vermissian","gnomon"]
launcher="ultraviolet"
launch=["adapter","launch","gates"]
retire=["adapter","retire"]
list=["adapter","list","gates"]
limit=900
most=1
`)
			state := ControllerState{FleetInstallation: install, Machines: file}
			worker := fleet.Authority{Name: target.Name, Machine: target.Machine, Mapping: "mapping", BootID: "boot", Worker: true, LaunchedClass: class.Name}
			origin := fleet.Authority{Name: name, Machine: &fv.FleetMachine{MachineId: name, Incarnation: "origin"}, BootID: "origin", Mapping: "private", OriginPC: true}
			controller := fleet.Authority{Name: install.Controller, Controller: true, Mapping: "controller", BootID: "control", Machine: &fv.FleetMachine{MachineId: "control", Incarnation: "control"}}
			fence := &wire.Fence{RequestId: "request", BoardId: "board", BoardGeneration: proto.Uint64(1), RulingId: "ruling", GrantId: "grant", LeaseId: "lease", HolderId: "holder", AttemptId: "attempt", Machine: target.Machine, ManifestSha256: strings.Repeat("a", 64)}
			signer, err := ft.NewSpotSigner(ft.SpotBinding{Fence: fence, Host: "orrery@route", HostKey: "ssh-ed25519 original", Origin: origin.Machine, Worker: worker, Controller: controller, Route: fleet.Route{Name: "route", Class: class.Name}, ControlService: ft.ServiceIdentity{Principal: "control", Process: "journal", Revision: "release"}, DestinationService: ft.ServiceIdentity{Principal: "guest", Process: "owner", Revision: "release"}})
			if err != nil {
				t.Fatal(err)
			}
			pin := fleetinstall.LaunchPin{Operation: target.LaunchID, Name: target.Name, Instance: target.ProviderID, Region: target.Region, Key: signer.Binding().HostKey}
			services := SpotServices{Provider: fleetinstall.Provider{Slot: spotKey, Class: class, MaxAge: time.Minute, BudgetUSD: 5, Inventory: b.spotProvider},
				SSHExecutable: "/private/ssh",
				Launcher:      func(context.Context, fleet.CapacityIdentity, string) (fleetinstall.LaunchPin, error) { return pin, nil },
				Deployment: func(context.Context, fleet.Authority) (ft.SpotBinding, fleet.Authority, error) {
					return signer.Binding(), origin, nil
				},
				Export: func(context.Context, ft.SpotBinding, ft.Execution, func(io.ReadWriter) error) error {
					t.Fatal("unexpected export")
					return fleet.ErrCapacityUnavailable
				},
			}
			open := func() SpotInstallation {
				s, openErr := NewSpotInstallation(ctx, state, services)
				if openErr != nil {
					t.Fatal(openErr)
				}
				return s
			}
			route, err := open().Current(ctx, worker)
			if err != nil {
				t.Fatal(err)
			}
			first, err := route.Pin(ctx, signer.Binding().Host, worker)
			if err != nil || first.Session != signer.Binding().SessionID() {
				t.Fatal("missing current pin", err)
			}
			recovered, err := open().Current(ctx, worker)
			if err != nil {
				t.Fatal(err)
			}
			again, err := recovered.Pin(ctx, signer.Binding().Host, worker)
			if err != nil || first != again {
				t.Fatal("changed recovered pin", err)
			}
			refuse := func(reason string) {
				if _, e := open().Current(ctx, worker); e == nil {
					t.Fatal(reason)
				}
				t.Logf("refused %s before SSH", reason)
			}
			pin.Key = ""
			refuse("missing pin")
			pin.Key = "ssh-ed25519 replacement"
			refuse("changed pin")
			pin.Key = first.Key
			b.report.Boxes[0].Token = "stale"
			refuse("stale ownership")
			b.report.Boxes[0].Token = "two"
			b.report.Boxes = append(b.report.Boxes, spotBox{"us-west-2", "manual", "i-other", "external", "running", "spot", "1"})
			refuse("foreign overlap")
			if _, e := recovered.Pin(ctx, signer.Binding().Host, worker); e == nil {
				t.Fatal("live route survived overlap")
			}
		})
	}
}

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

func TestFleetR9_SpotInstallation(t *testing.T) {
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
			guest := newSpotGuest(t, state, signer.Binding(), origin)
			worker = guest.record.Binding.Worker
			complete := guest.record.Binding
			complete.Fence = fence
			signer, err = ft.NewSpotSigner(complete)
			if err != nil {
				t.Fatal(err)
			}
			pin := fleetinstall.LaunchPin{Operation: target.LaunchID, Name: target.Name, Instance: target.ProviderID, Region: target.Region, Key: signer.Binding().HostKey}
			services := SpotServices{Provider: fleetinstall.Provider{Slot: spotKey, Class: class, MaxAge: time.Minute, BudgetUSD: 5, Inventory: b.spotProvider},
				SSHExecutable: guest.ssh,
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
			load := func(context.Context) (fleetinstall.SpotRecord, error) { return guest.record, nil }
			cold, err := open().Ready(ctx, load)
			if err != nil {
				t.Fatal("cold readiness", err, guest.diagnostics())
			}
			status, err := cold.Endpoint.Channel.Owner(ctx)
			if err != nil || !status.Recovered || status.Authority.Mapping != worker.Mapping || cold.Authenticate != nil {
				t.Fatal("readiness", err)
			}
			guest.checkHandlers(t)
			t.Logf("cold readiness recovered machine=%s boot=%s mapping=%s", worker.Machine, worker.BootID, worker.Mapping)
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
				before := guest.contacts(t)
				if _, e := open().Ready(ctx, load); e == nil || guest.contacts(t) != before {
					t.Fatal("invalid cold route contacted guest", reason)
				}
				if _, e := open().Current(ctx, worker); e == nil {
					t.Fatal(reason)
				}
				t.Logf("refused %s before disclosure SSH contacts=0", reason)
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

type spotGuest struct {
	home, root, ssh string
	record          fleetinstall.SpotRecord
	state           ControllerState
	probe           func(context.Context, hostexec.CommandCall) ([]byte, error)
}

func (g *spotGuest) diagnostics() string {
	data, err := os.ReadFile(filepath.Join(g.home, "errors"))
	if err != nil {
		return err.Error()
	}
	return string(data)
}

func (g *spotGuest) contacts(t *testing.T) int {
	data, err := os.ReadFile(filepath.Join(g.home, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return len(data)
}

func (g *spotGuest) checkHandlers(t *testing.T) {
	dir := filepath.Join(g.home, ".local/libexec")
	a, err := os.Stat(filepath.Join(dir, "orrery-fleet-owner-bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(filepath.Join(dir, "orrery-fleet-owner-read"))
	if err != nil || !os.SameFile(a, b) || a.Mode().Perm() != 0500 {
		t.Fatal("private handlers changed", err)
	}
	t.Log("verified handler identities orrery-fleet-owner-bootstrap and orrery-fleet-owner-read share private executable")
}

func newSpotGuest(t *testing.T, state ControllerState, b ft.SpotBinding, origin fleet.Authority) *spotGuest {
	t.Helper()
	ctx := t.Context()
	home, err := os.MkdirTemp("/tmp", "spot-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := filepath.WalkDir(home, func(p string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return os.Chmod(p, 0700)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	g := &spotGuest{home: home, root: filepath.Join(home, ".local/state/orrery/fleet-owner"), ssh: filepath.Join(home, "ssh"), state: state}
	reader, commit := installedArtifacts(t)
	release, err := reader.Release(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := reader.Verify(ctx, commit)
	if err != nil {
		t.Fatal(err)
	}
	comp := &fv.FleetComponent{Version: "1", Sha256: policyHash("policy")}
	rt.Pins.Policy, rt.Pins.Capabilities = comp, comp
	d := fleetinstall.Deployment{Eligible: true, MaxAge: time.Minute, Pins: rt.Pins, Expected: fleetinstall.ServicePeer{ServiceIdentity: b.DestinationService, Name: b.Worker.Name, SSHHost: b.Host, Address: b.Worker.Name, Class: b.Route.Class, Incarnation: b.Worker.Machine.Incarnation, Worker: true}}
	now := state.Clock.Now()
	report := func(sample string) ([]byte, error) {
		return json.Marshal(map[string]any{"sample": sample, "observed": now.UnixNano(), "machine": "worker", "boot": "boot", "arch": "x86_64", "affinity": 2, "levels": [][]string{{"50000 100000", "8192"}}, "files": map[string]string{"/proc/stat": "cpu0 0\ncpu1 1\n", "/proc/meminfo": "MemTotal: 16 kB\n"}})
	}
	g.probe = func(_ context.Context, c hostexec.CommandCall) ([]byte, error) { return report(c.Argv[len(c.Argv)-1]) }
	root := filepath.Join(home, "origin")
	if err = os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	r := fleetinstall.ServiceReader{Root: root, Now: state.Clock.Now, Controller: state.Controller, Deployment: func(string) (fleetinstall.Deployment, error) { return d, nil }, Authenticate: func() (fleetinstall.ServicePeer, bool) { return d.Expected, true }, ServiceRead: g.probe, Observe: g.probe}
	ep, _, err := r.Endpoint(ctx, b.Worker.Name)
	if err != nil {
		t.Fatal(err)
	}
	b.Worker = ep.Host
	b.Fence = nil
	b.Verifier = nil
	g.record = fleetinstall.SpotRecord{Binding: b, Release: release, Deployment: d, Origin: origin, RequestSHA256: policyHash("request")}
	g.installBoundary(t)
	return g
}

func (g *spotGuest) installBoundary(t *testing.T) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf(`#!%s
import socket, sys, os
s=socket.socket(socket.AF_UNIX)
s.connect("%s/mock")
mode="read" if sys.argv[0].endswith("-read") else (sys.argv[1] if len(sys.argv)>1 else "bootstrap")
s.sendall((mode+"\n").encode())
if mode=="bootstrap":
    s.sendall(sys.stdin.buffer.readline())
while True:
    data=s.recv(65536)
    if not data: break
    os.write(1,data)
`, python, g.home)
	dir := filepath.Join(g.record.Release.Output, "libexec/orrery")
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"bootstrap", "read"} {
		if err = os.WriteFile(filepath.Join(dir, "orrery-fleet-owner-"+mode), []byte(owner), 0555); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	ssh := fmt.Sprintf(`#!%s
import sys,os
home="%s"
with open(home+"/calls","a") as calls: calls.write("x")
assert "-oStrictHostKeyChecking=yes" in sys.argv and "-oUpdateHostKeys=no" in sys.argv and "-oForwardAgent=no" in sys.argv
assert sys.argv[-2]=="orrery@route"
key=next(s.split("=",1)[1] for s in sys.argv if s.startswith("-oUserKnownHostsFile="))
assert open(key).read()=="orrery-spot ssh-ed25519 original\n"
cmd=sys.argv[-1]
for sample in ("installation","inventory","devices","counters"):
    if cmd.endswith(" "+chr(39)+sample+chr(39)):
        print(open(home+"/"+sample).read())
        sys.exit(0)
os.dup2(os.open(home+"/errors",os.O_WRONLY|os.O_CREAT|os.O_APPEND,0o600),2)
os.execve("/bin/sh",["sh","-c",cmd],{"HOME":home,"PATH":"%s"})
`, python, g.home, os.Getenv("PATH"))
	for _, sample := range []string{"installation", "inventory", "devices", "counters"} {
		data, e := g.probe(t.Context(), hostexec.CommandCall{Argv: []string{sample}})
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(g.home, sample), data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if err = os.WriteFile(g.ssh, []byte(ssh), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(g.home, "mock"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
		wg.Wait()
	})
	wg.Go(func() {
		for {
			conn, e := listener.Accept()
			if errors.Is(e, net.ErrClosed) {
				return
			}
			if e != nil {
				t.Error(e)
				return
			}
			wg.Go(func() {
				defer conn.Close()
				in := bufio.NewReader(conn)
				mode, e := in.ReadString('\n')
				if e != nil {
					t.Error(e)
					return
				}
				if e = fleetinstall.OwnerCommand(ctx, g.root, strings.TrimSpace(mode), g.state.Clock, g.probe, in, conn); e != nil && ctx.Err() == nil {
					t.Error(mode, e)
				}
			})
		}
	})
}

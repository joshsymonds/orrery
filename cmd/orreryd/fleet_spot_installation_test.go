package main

import (
	"archive/tar"
	"bufio"
	"bytes"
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
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

func TestFleetR9_SpotInstallation(t *testing.T) {
	t.Parallel()
	t.Run("fixed-independent", func(t *testing.T) {
		t.Parallel()
		h := productionFixture(t)
		h.connections.Protected = &SpotServices{}
		h.approve(t, "original")
		h.check(t, h.open(t), "original", true)
		t.Log("missing protected spot installation visibly closed, fixed service eligible")
	})
	for _, name := range []string{"vermissian", "gnomon"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			b := newSpotBoundary(t)
			_, initial := b.startReader()
			view := applyBinding(b.spotTest, initial, fleet.CapacityLaunch)
			target := view.Snapshot.Target
			install := providerInstallation(b.spotTest)
			install.Hosts = hostexec.Map{classesWiringHost: &lockedSpotBoundary{spotBoundary: b}}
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
			worker := fleet.Authority{
				Name:          target.Name,
				Machine:       target.Machine,
				Mapping:       "mapping",
				BootID:        "boot",
				Worker:        true,
				LaunchedClass: class.Name,
			}
			origin := fleet.Authority{
				Name:     name,
				Machine:  &fv.FleetMachine{MachineId: name, Incarnation: "origin"},
				BootID:   "origin",
				Mapping:  "private",
				OriginPC: true,
			}
			controller := fleet.Authority{
				Name:       install.Controller,
				Controller: true,
				Mapping:    "controller",
				BootID:     "control",
				Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "control"},
			}
			fence := &wire.Fence{
				RequestId:       "request",
				BoardId:         "board",
				BoardGeneration: proto.Uint64(1),
				RulingId:        "ruling",
				GrantId:         "grant",
				LeaseId:         "lease",
				HolderId:        "holder",
				AttemptId:       "attempt",
				Machine:         target.Machine,
				ManifestSha256:  strings.Repeat("a", 64),
			}
			signer, err := ft.NewSpotSigner(
				ft.SpotBinding{
					Fence:      fence,
					Host:       "orrery@route",
					HostKey:    "ssh-ed25519 original",
					Origin:     origin.Machine,
					Worker:     worker,
					Controller: controller,
					Route:      fleet.Route{Name: "route", Class: class.Name},
					ControlService: ft.ServiceIdentity{
						Principal: "control",
						Process:   "journal",
						Revision:  "release",
					},
					DestinationService: ft.ServiceIdentity{Principal: "guest", Process: "owner", Revision: "release"},
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			guest := newSpotGuest(t, state, signer.Binding(), origin)
			worker = guest.record.Binding.Worker
			pin := fleetinstall.LaunchPin{
				Operation: target.LaunchID,
				Name:      target.Name,
				Instance:  target.ProviderID,
				Region:    target.Region,
				Key:       signer.Binding().HostKey,
			}
			guest.record.Launch = pin
			grant := guest.grant(t, fence)
			signer = grant.signer
			active := false
			services := SpotServices{
				Provider: fleetinstall.Provider{
					Slot:      spotKey,
					Class:     class,
					MaxAge:    time.Minute,
					BudgetUSD: 5,
					Inventory: b.spotProvider,
				},
				SSHExecutable: guest.ssh,
				Launcher:      func(context.Context, fleet.CapacityIdentity, string) (fleetinstall.LaunchPin, error) { return pin, nil },
				Deployment: func(context.Context, fleet.Authority) (ft.SpotBinding, fleet.Authority, error) {
					return signer.Binding(), origin, nil
				},
				Approval: func(context.Context, ft.SpotBinding) (fleetinstall.SpotRecord, fleetinstall.SpotApproval, error) {
					if !active {
						return fleetinstall.SpotRecord{}, fleetinstall.SpotApproval{}, fleet.ErrStaleRuling
					}
					return guest.record, grant.approval, nil
				},
				Journal: grant.journal,
				Authenticate: func(ctx context.Context, p *os.Process) (ft.SpotProof, error) {
					if p == nil || p.Pid <= 0 {
						return ft.SpotProof{}, fleet.ErrStaleRuling
					}
					return grant.proof(ctx), nil
				},
			}
			open := func() SpotInstallation {
				s, openErr := NewSpotInstallation(ctx, state, services)
				if openErr != nil {
					t.Fatal(openErr)
				}
				return s
			}
			load := func(call context.Context) (fleetinstall.SpotRecord, error) { return guest.record, call.Err() }
			cold, err := open().Ready(ctx, load)
			if err != nil {
				t.Fatal("cold readiness", err, guest.diagnostics())
			}
			status, err := cold.Endpoint.Channel.Owner(ctx)
			if err != nil || !status.Recovered || status.Authority.Mapping != worker.Mapping ||
				cold.Authenticate != nil {
				t.Fatal("readiness", err)
			}
			guest.checkHandlers(t)
			t.Logf(
				"cold readiness recovered machine=%s boot=%s mapping=%s",
				worker.Machine,
				worker.BootID,
				worker.Mapping,
			)
			before := guest.contacts(t)
			if open().Bootstrap(ctx, worker) == nil || guest.contacts(t) != before {
				t.Fatal("premature bootstrap")
			}
			active = true
			original := grant.approval.Local.Limits
			grant.approval.Local.Limits.ProjectCache = true
			if open().Bootstrap(ctx, worker) == nil || guest.contacts(t) != before {
				t.Fatal("wider approval contacted guest")
			}
			grant.approval.Local.Limits = original
			saved := grant.intent.Plan.Fence
			grant.intent.Plan.Fence = proto.CloneOf(saved)
			grant.intent.Plan.Fence.AttemptId = "replaced"
			if open().Bootstrap(ctx, worker) == nil || guest.contacts(t) != before {
				t.Fatal("stale attempt reached SSH")
			}
			grant.intent.Plan.Fence = saved
			t.Log("substituted attempt refused before disclosure SSH contacts=0")
			t.Log("premature bootstrap and wider approval refused before disclosure SSH contacts=0")
			grant.exercise(t, guest, open)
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
				if _, e := open().Current(ctx, worker); e == nil || guest.contacts(t) != before {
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
			b.report.Boxes = append(
				b.report.Boxes,
				spotBox{"us-west-2", "manual", "i-other", "external", "running", "spot", "1"},
			)
			refuse("foreign overlap")
			if _, e := recovered.Pin(ctx, signer.Binding().Host, worker); e == nil {
				t.Fatal("live route survived overlap")
			}
		})
	}
}

type spotGuest struct {
	recovered       chan ft.DestinationAuthority
	home, root, ssh string
	record          fleetinstall.SpotRecord
	state           ControllerState
	policy          fleetinstall.PolicyDeployment
	job             fleetinstall.Job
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
	t.Helper()
	data, err := os.ReadFile(filepath.Join(g.home, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return len(data)
}

func (g *spotGuest) checkHandlers(t *testing.T) {
	t.Helper()
	dir := filepath.Join(g.home, ".local/libexec")
	a, err := os.Stat(filepath.Join(dir, "orrery-fleet-owner-bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(filepath.Join(dir, "orrery-fleet-owner-read"))
	if err != nil || !os.SameFile(a, b) || a.Mode().Perm() != 0500 {
		t.Fatal("private handlers changed", err)
	}
	t.Log(
		"verified handler identities orrery-fleet-owner-bootstrap and orrery-fleet-owner-read share private executable",
	)
}

func newSpotGuest(t *testing.T, state ControllerState, b ft.SpotBinding, origin fleet.Authority) *spotGuest {
	t.Helper()
	ctx := t.Context()
	home := t.TempDir()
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
	g := &spotGuest{
		recovered: make(chan ft.DestinationAuthority, 1),
		home:      home,
		root:      filepath.Join(home, ".local/state/orrery/fleet-owner"),
		ssh:       filepath.Join(home, "ssh"),
		state:     state,
	}
	reader, commit := installedArtifacts(t)
	release, err := reader.Release(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := reader.Verify(ctx, commit)
	if err != nil {
		t.Fatal(err)
	}
	g.project(t, origin)
	rt.Pins.Policy, rt.Pins.Capabilities, err = g.policy.Pins()
	if err != nil {
		t.Fatal(err)
	}
	d := fleetinstall.Deployment{
		Tools: []fleetinventory.ToolPin{
			{
				Name:   "nix",
				SHA256: policyHash("nix"),
				Chain: fleet.Toolchain{
					Lock:       "env.lock",
					Entry:      "devenv",
					Cache:      fleet.CacheAttempt,
					LockSHA256: policyHash("locked"),
				},
			},
		},
		Eligible: true,
		MaxAge:   time.Minute,
		Pins:     rt.Pins,
		Expected: fleetinstall.ServicePeer{
			ServiceIdentity: b.DestinationService,
			Name:            b.Worker.Name,
			SSHHost:         b.Host,
			Address:         b.Worker.Name,
			Class:           b.Route.Class,
			Incarnation:     b.Worker.Machine.Incarnation,
			Worker:          true,
		},
	}
	now := state.Clock.Now()
	report := func(sample string) ([]byte, error) {
		return json.Marshal(
			map[string]any{
				"sample":   sample,
				"observed": now.UnixNano(),
				"machine":  "worker",
				"boot":     "boot",
				"arch":     "x86_64",
				"tools":    map[string]string{"nix": policyHash("nix")},
				"affinity": 2,
				"levels":   [][]string{{"200000 100000", "8192"}},
				"files":    map[string]string{"/proc/stat": "cpu0 0\ncpu1 1\n", "/proc/meminfo": "MemTotal: 16 kB\n"},
			},
		)
	}
	g.probe = func(_ context.Context, c hostexec.CommandCall) ([]byte, error) { return report(c.Argv[len(c.Argv)-1]) }
	root := filepath.Join(home, "origin")
	if err = os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	r := fleetinstall.ServiceReader{
		Root:         root,
		Now:          state.Clock.Now,
		Controller:   state.Controller,
		Deployment:   func(string) (fleetinstall.Deployment, error) { return d, nil },
		Authenticate: func() (fleetinstall.ServicePeer, bool) { return d.Expected, true },
		ServiceRead:  g.probe,
		Observe:      g.probe,
	}
	ep, _, err := r.Endpoint(ctx, b.Worker.Name)
	if err != nil {
		t.Fatal(err)
	}
	b.Worker = ep.Host
	b.Fence = nil
	b.Verifier = nil
	g.record = fleetinstall.SpotRecord{
		Binding:       b,
		Release:       release,
		Deployment:    d,
		Origin:        origin,
		RequestSHA256: policyHash("request"),
	}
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
import socket, sys, os, threading
s=socket.socket(socket.AF_UNIX)
os.chdir("%s")
s.connect("mock")
mode="read" if sys.argv[0].endswith("-read") else (sys.argv[1] if len(sys.argv)>1 else "bootstrap")
s.sendall((mode+"\n").encode())
if mode=="bootstrap":
    s.sendall(sys.stdin.buffer.readline())
if mode in ("read","export"):
    def forward():
        while True:
            data=os.read(0,65536)
            if not data: break
            s.sendall(data)
    threading.Thread(target=forward,daemon=True).start()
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
	for _, sample := range []string{"installation", "inventory", "devices", "counters"} {
		data, e := g.probe(t.Context(), hostexec.CommandCall{Argv: []string{sample}})
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(g.home, sample), data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if err = os.WriteFile(g.ssh, []byte(probeFixture(g.home, os.Getenv("PATH"))), 0700); err != nil {
		t.Fatal(err)
	}
	dirFD, err := os.Open(g.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := dirFD.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	listener, err := net.Listen("unix", fmt.Sprintf("/proc/self/fd/%d/mock", dirFD.Fd()))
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
				owner := fleetinstall.SpotOwner{Recovered: func(auth ft.DestinationAuthority) {
					select {
					case g.recovered <- auth:
					case <-ctx.Done():
					}
				}}
				if e = owner.Command(
					ctx,
					g.root,
					strings.TrimSpace(mode),
					g.state.Clock,
					g.probe,
					in,
					conn,
				); e != nil &&
					ctx.Err() == nil {
					t.Error(mode, e)
				}
			})
		}
	})
}

// probeFixtureScript is the guest's SSH executable. It checks the same options,
// host, pinned key file and contact count as the interpreter fixture it replaces,
// serves the four literal probes without starting an interpreter, and runs any
// other command with the same clean environment and private stderr capture.
const probeFixtureScript = `#!/bin/sh
PATH='__PATH__'
home='__HOME__'
framing=''
printf x >> "$home/calls" || exit 1
has() {
	want=$1
	shift
	for a in "$@"; do
		if [ "$a" = "$want" ]; then
			return 0
		fi
	done
	return 1
}
has -oStrictHostKeyChecking=yes "$@" && has -oUpdateHostKeys=no "$@" && has -oForwardAgent=no "$@" || exit 1
key=
prev=
last=
for a in "$@"; do
	case "$a" in
	-oUserKnownHostsFile=*) [ -n "$key" ] || key=${a#-oUserKnownHostsFile=} ;;
	esac
	prev=$last
	last=$a
done
[ "$prev" = orrery@route ] && [ -n "$key" ] || exit 1
printf 'orrery-spot ssh-ed25519 original\n' | cmp -s - "$key" || exit 1
sample=
case "$last" in
*" 'installation'") sample=installation ;;
*" 'inventory'") sample=inventory ;;
*" 'devices'") sample=devices ;;
*" 'counters'") sample=counters ;;
esac
if [ -n "$sample" ]; then
	printf '%s' "$framing"
	cat "$home/$sample"
	printf '\n'
	exit 0
fi
umask 077
exec 2>>"$home/errors"
exec env -i HOME="$home" PATH="$PATH" /bin/sh -c "$last"
`

// probeFixture returns the guest SSH executable for one home and PATH.
func probeFixture(home, path string) string {
	return strings.NewReplacer("__PATH__", path, "__HOME__", home).Replace(probeFixtureScript)
}

// relayFramed makes a probe fixture write the relay stream byte before each reply.
func relayFramed(script string) string {
	return strings.Replace(script, "framing=''", "framing='S'", 1)
}

// legacyProbeScript is the former interpreter-based guest SSH executable. It is
// kept only as the baseline that TestFleetR9_SpotProbeFixture measures against.
func legacyProbeScript(python, home, path string) string {
	return fmt.Sprintf(`#!%s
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
`, python, home, path)
}

const probeKeyLine = "orrery-spot ssh-ed25519 original\n"

// probeHome holds the four sample replies, the pinned key file and the contact
// record of one guest SSH executable.
func probeHome(t *testing.T, samples map[string][]byte) string {
	t.Helper()
	home := t.TempDir()
	for name, data := range samples {
		if err := os.WriteFile(filepath.Join(home, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "known_hosts"), []byte(probeKeyLine), 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

// probeReply runs one fixed probe exactly as SSHOwner.SpotProbe does: the same
// options and ProbeCommand text, with the process ending before its output is read.
func probeReply(ctx context.Context, exe, key, sample string) ([]byte, error) {
	call, ok := fleetinventory.FixedProbe(sample)
	if !ok {
		return nil, errors.New("unknown probe " + sample)
	}
	args := []string{
		"-F", "none", "-oHostKeyAlias=orrery-spot", "-oUserKnownHostsFile=" + key,
		"-oGlobalKnownHostsFile=none", "-oKnownHostsCommand=none", "-oCheckHostIP=no", "-oProxyCommand=none",
		"-T", "-a", "-x", "-S", "none", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no",
		"-oVerifyHostKeyDNS=no", "-oClearAllForwardings=yes", "-oForwardAgent=no", "-oForwardX11=no",
		"-oGSSAPIDelegateCredentials=no", "-oPermitLocalCommand=no", "-oControlMaster=no", "-oTunnel=no",
		"--", "orrery@route", ft.ProbeCommand(call),
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = []string{}
	return cmd.Output()
}

// interpreterCounter returns an executable that appends one byte to starts each time
// it starts a Python interpreter, then runs the interpreter it was given.
func interpreterCounter(t *testing.T, dir, starts string) string {
	t.Helper()
	path := filepath.Join(dir, "counter")
	script := "#!/bin/sh\ncase \"$1\" in *python*) printf x >> '" + starts + "' ;; esac\nexec \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

// countedFixture makes a fixture's shebang start through counter, so the kernel's
// start of the fixture's interpreter is the one counter records.
func countedFixture(t *testing.T, script, counter string) string {
	t.Helper()
	line, rest, ok := strings.Cut(script, "\n")
	if !ok || !strings.HasPrefix(line, "#!") {
		t.Fatal("fixture has no shebang")
	}
	return "#!" + counter + " " + strings.TrimPrefix(line, "#!") + "\n" + rest
}

// countLines counts the one-byte records an SSH executable appends to a file.
func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(data)
}

func TestFleetR9_SpotProbeFixture(t *testing.T) {
	ctx := t.Context()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"installation", "inventory", "devices", "counters"}
	samples := make(map[string][]byte, len(names))
	for _, name := range names {
		samples[name] = []byte(`{"sample":"` + name + `","observed":1}`)
	}
	path := os.Getenv("PATH")

	// Each fixture's shebang runs through a counter, so every start of a Python
	// interpreter by that fixture is recorded in its own starts file.
	legacyHome := probeHome(t, samples)
	legacyStarts := filepath.Join(legacyHome, "starts")
	legacy := filepath.Join(legacyHome, "ssh")
	legacyCounter := interpreterCounter(t, legacyHome, legacyStarts)
	legacyBody := countedFixture(t, legacyProbeScript(python, legacyHome, path), legacyCounter)
	if err = os.WriteFile(legacy, []byte(legacyBody), 0700); err != nil {
		t.Fatal(err)
	}
	fixtureHome := probeHome(t, samples)
	fixtureStarts := filepath.Join(fixtureHome, "starts")
	counter := interpreterCounter(t, fixtureHome, fixtureStarts)
	fixture := filepath.Join(fixtureHome, "ssh")
	if err = os.WriteFile(
		fixture,
		[]byte(countedFixture(t, probeFixture(fixtureHome, path), counter)),
		0700,
	); err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(fixtureHome, "relay")
	if err = os.WriteFile(
		relay,
		[]byte(countedFixture(t, relayFramed(probeFixture(fixtureHome, path)), counter)),
		0700,
	); err != nil {
		t.Fatal(err)
	}
	fixtureKey := filepath.Join(fixtureHome, "known_hosts")
	legacyKey := filepath.Join(legacyHome, "known_hosts")

	const rounds = 3
	for range rounds {
		for _, name := range names {
			want := append(bytes.Clone(samples[name]), '\n')
			old, probeErr := probeReply(ctx, legacy, legacyKey, name)
			if probeErr != nil || !bytes.Equal(old, want) {
				t.Fatal("legacy probe reply", name, probeErr)
			}
			got, probeErr := probeReply(ctx, fixture, fixtureKey, name)
			if probeErr != nil || !bytes.Equal(got, want) {
				t.Fatal("fixture probe reply", name, probeErr)
			}
		}
	}
	for _, name := range names {
		want := append([]byte("S"), append(bytes.Clone(samples[name]), '\n')...)
		got, probeErr := probeReply(ctx, relay, fixtureKey, name)
		if probeErr != nil || !bytes.Equal(got, want) {
			t.Fatal("relay probe reply", name, probeErr)
		}
	}

	refusedHome := probeHome(t, samples)
	refusedKey := filepath.Join(refusedHome, "known_hosts")
	refused := filepath.Join(refusedHome, "ssh")
	if err = os.WriteFile(
		refused,
		[]byte(countedFixture(t, probeFixture(refusedHome, path), counter)),
		0700,
	); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(refusedKey, []byte("orrery-spot ssh-ed25519 replacement\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		out, probeErr := probeReply(ctx, refused, refusedKey, name)
		if probeErr == nil || len(out) != 0 {
			t.Fatal("replacement key served probe", name)
		}
	}

	former := countLines(t, legacyStarts)
	interpreters := countLines(t, fixtureStarts)
	if former != rounds*len(names) || interpreters != 0 {
		t.Fatal("interpreter launches former", former, "fixture", interpreters)
	}
	t.Logf(
		"probe-only calls=%d former interpreter launches=%d fixture interpreter launches=%d fixture SSH contacts=%d",
		rounds*len(names),
		former,
		interpreters,
		countLines(t, filepath.Join(fixtureHome, "calls")),
	)
}

func (g *spotGuest) project(t *testing.T, o fleet.Authority) {
	t.Helper()
	f := policyFixture{repo: t.TempDir(), host: hostexec.NewLocal()}
	f.git(t, "init", "-q", "-b", "main")
	f.commit(t, "env.lock", "locked")
	decl := strings.ReplaceAll(installedDeclaration, `class="fixed",name="existing"`, `class="gates",name="route"`)
	code := f.commit(t, fleet.DeclarationPath, decl)
	argv := []string{"run-test"}
	l := fleetinstall.Limits{
		Tools:   []string{"bin", "bin/env"},
		Outputs: fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny},
	}
	p := fleetinstall.Project{
		Origin:            o,
		Repository:        f.repo,
		CommonDir:         filepath.Join(f.repo, ".git"),
		Source:            fv.FleetSource_FLEET_SOURCE_PROJECT,
		DeclarationSHA256: policyHash(decl),
		Rules:             []fleetinstall.Rule{{Argv: argv, Profile: "test", Limits: l}},
	}
	other := p
	other.Repository = "/private/unrelated"
	g.policy = fleetinstall.PolicyDeployment{
		Projects: []fleetinstall.Project{other, p},
		Catalog: fleet.Catalog{
			Entries:   []string{"devenv"},
			Platforms: []string{"linux-amd64"},
			Tools:     []string{"nix"},
		},
	}
	g.job.Binding = fleet.Binding{
		RequestID: "request",
		Origin:    o.Machine,
		Argv:      argv,
		Arrived:   g.state.Clock.Now(),
		Keys: []*fv.FleetWorkKey{
			{Repository: f.repo, WorkId: "request", Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND},
		},
		Checkout: fleet.Checkout{
			Host:       o.Name,
			BootID:     o.BootID,
			Mapping:    o.Mapping,
			Directory:  f.repo,
			Comparison: code,
		},
		Selection: fleet.Selection{
			CodeCommit:      code,
			RequiredSource:  p.Source,
			Repository:      f.repo,
			CommonDir:       p.CommonDir,
			RequiredProfile: "test",
		},
	}
}

type grantedSpot struct {
	collect func(ft.DestinationAuthority)
	fleet.Journal
	ft.State[ft.Intent]
	ft.Linker
	ft.ResultStore
	fleetinstall.DurableOccurrences
	signer     *ft.SpotSigner
	intent     ft.Intent
	access     ft.Access
	controller *ft.JournalController
	approval   fleetinstall.SpotApproval
	reads      atomic.Int32
}

func (g *grantedSpot) Read(
	_ context.Context,
	d fleetinstall.DeploymentID,
	id string,
) (*fv.FleetRequest, fleetinstall.ApprovedOccurrence, error) {
	w := g.approval.Work
	if id != w.Binding.RequestID {
		return nil, fleetinstall.ApprovedOccurrence{}, fleet.ErrStaleRuling
	}
	hash, err := fleetinstall.RequestSHA256(w.Request)
	return w.Request, fleetinstall.ApprovedOccurrence{
		RequestSHA256: hash,
		PolicySHA256:  d.PolicySHA256,
		Builder:       "fixed",
		Occurrence: fleetinstall.Occurrence{
			Checkout: w.Binding.Checkout,
			Source:   ft.SourceInputs{BaseCommit: w.Binding.Checkout.Comparison},
		},
	}, err
}
func (g *grantedSpot) Load(context.Context, ft.Key) (ft.Intent, uint64, error) {
	return g.intent, 1, nil
}
func (g *grantedSpot) ReadFleetHistory(context.Context, string) (fleet.History, error) {
	a := g.intent.Grant
	return fleet.History{Request: a.Request, Records: []*fv.FleetRecord{a.Board, a.Ruling, a.Lease, a.Attempt}}, nil
}
func (g *grantedSpot) ReadFleetPins(context.Context, *fv.FleetWorkKey) (*fv.FleetPins, error) {
	return g.intent.Grant.Request.Pins, nil
}
func (g *grantedSpot) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	return g.access, nil
}
func (g *grantedSpot) proof(ctx context.Context) ft.SpotProof {
	return ft.SpotProof{
		Revoked: ctx.Done(),
		Current: func() (ft.SpotBinding, bool) { return g.signer.Binding(), ctx.Err() == nil },
	}
}
func (g *grantedSpot) journal(ctx context.Context, b ft.SpotBinding) (ft.SpotSession, error) {
	if b.SessionID() != g.signer.Binding().SessionID() {
		return ft.SpotSession{}, fleet.ErrStaleRuling
	}
	local, remote := net.Pipe()
	proof := g.proof(ctx)
	go func() {
		if err := g.signer.ServeSession(
			ctx,
			g.controller,
			ft.SpotSession{ReadWriteCloser: remote, Proof: proof},
		); err == nil {
			g.reads.Add(1)
		}
	}()
	return ft.SpotSession{ReadWriteCloser: local, Proof: proof}, nil
}
func (g *spotGuest) grant(t *testing.T, f *wire.Fence) *grantedSpot {
	t.Helper()
	return g.prepareGrant(t, f, nil)
}

func (g *spotGuest) prepareGrant(t *testing.T, f *wire.Fence, prepare func(*grantedSpot)) *grantedSpot {
	t.Helper()
	ctx := t.Context()
	r := g.record
	b := r.Binding
	o, w := r.Origin, b.Worker
	j := g.job
	pins := r.Deployment.Pins
	j.Binding.Policy, j.Binding.Capabilities, j.Binding.Runner = pins.Policy, pins.Capabilities, pins.Runner
	resolution, err := fleet.OnOrigin(hostexec.NewLocal()).Resolve(ctx, j.Binding.Selection)
	if err != nil {
		t.Fatal(err)
	}
	req, profile, err := resolution.BindApprovedProfile(j.Binding)
	if err != nil {
		t.Fatal(err)
	}
	profile.Toolchain.LockSHA256 = req.Pins.LockSha256
	l := g.policy.Projects[1].Rules[0].Limits
	j.Scope = fleetinstall.Scope{Outputs: l.Outputs, Objects: (&installedHome{closure: ""}).buildEvidence(req).Members}
	dir := t.TempDir()
	if err = fixtureEvaluation(ctx, dir, fleetinstall.Runtime{}, fleetinstall.BuildInputs{}); err != nil {
		t.Fatal(err)
	}
	tool := ft.ToolConfig{Runner: pins.Runner, Entry: "devenv", LockSHA256: req.Pins.LockSha256, TrustDomain: "private"}
	j.ClosureSHA256, err = ft.MeasureClosure(ctx, filepath.Join(dir, "export"), tool)
	if err != nil {
		t.Fatal(err)
	}
	tool.ClosureSHA256 = j.ClosureSHA256
	grant := ft.Grant{
		Request: req,
		Board: &fv.FleetRecord{
			RecordId: "board",
			Body:     &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{"request"}}},
		},
		Ruling: &fv.FleetRecord{
			RecordId: "ruling",
			Body: &fv.FleetRecord_Ruling{
				Ruling: &fv.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 1,
					Decision:        fv.FleetDecision_FLEET_DECISION_GRANT,
				},
			},
		},
		Lease: &fv.FleetRecord{
			RecordId: "lease",
			Body: &fv.FleetRecord_Lease{
				Lease: &fv.FleetLease{Machine: w.Machine, RulingId: "ruling", GrantId: "grant", HolderId: "holder"},
			},
		},
		Attempt: &fv.FleetRecord{
			RecordId: "attempt",
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{Machine: w.Machine, LeaseId: "lease", GrantId: "grant", HolderId: "holder"},
			},
		},
	}
	for _, record := range []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		record.RequestId = "request"
	}
	manifest := &wire.Manifest{
		Pins:                req.Pins,
		Origin:              b.Origin,
		Argv:                req.Argv,
		Tree:                ".",
		InstalledTreeSha256: policyHash("tree"),
		Tool:                &wire.Tool{ClosureSha256: j.ClosureSHA256, Cache: wire.Cache_CACHE_ATTEMPT},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(0),
			Files:    wire.Delivery_DELIVERY_DENY,
			Dumps:    wire.Delivery_DELIVERY_DENY,
		},
	}
	f.ManifestSha256, err = ft.ManifestSHA256(manifest)
	if err != nil {
		t.Fatal(err)
	}
	b.Fence = f
	reach := fleet.Reach{Route: b.Route, Origin: o.Machine, Destination: w.Machine}
	now := g.state.Clock.Now()
	fresh := fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Minute)}
	most := 1
	inv := fleet.Inventory{
		Hosts:     []fleet.Authority{o, w, {Name: "launcher"}},
		Policy:    pins.Policy,
		Known:     g.policy.Catalog,
		OutputCap: l.Outputs,
		Routes:    []fleet.Reach{reach},
		Classes: []fleet.Class{
			{
				Name:      b.Route.Class,
				Launcher:  "launcher",
				Reach:     []string{o.Name},
				Most:      &most,
				SpotOnly:  true,
				BudgetUSD: proto.Float64(5),
			},
		},
		Facts: fleet.Facts{
			AsOf: now,
			Origin: fleet.Observation{
				Host:      o.Name,
				Machine:   o.Machine,
				BootID:    o.BootID,
				Mapping:   o.Mapping,
				Freshness: fresh,
			},
			Providers: []fleet.Provider{
				{
					Launcher:        "launcher",
					Class:           b.Route.Class,
					Freshness:       fresh,
					BudgetRemaining: proto.Float64(5),
					Instances: []fleet.Instance{
						{ID: w.Name, Machine: w.Machine, Spot: true, ActualUSD: proto.Float64(0)},
					},
				},
			},
		},
	}
	candidate := fleet.Candidate{
		RequestID:   "request",
		Route:       b.Route,
		Destination: w.Machine,
		Origin:      o.Machine,
		Profile:     profile,
		Inventory:   inv,
	}
	rig := &grantedSpot{
		intent: ft.Intent{Grant: grant, Route: b.Route, Plan: ft.Plan{Fence: f, Manifest: manifest}},
		access: ft.Access{
			Policy:    ft.Policy{Tool: tool},
			Candidate: candidate,
			Endpoint: ft.Endpoint{
				Worker:  w,
				Reach:   reach,
				SSHHost: b.Host,
				Helper:  pins.Helper,
				Observation: fleet.Observation{
					Host:      w.Name,
					Machine:   w.Machine,
					BootID:    w.BootID,
					Mapping:   w.Mapping,
					Freshness: fresh,
				},
			},
		},
	}
	d := fleetinstall.DeploymentID{
		Generation:       "one",
		PolicySHA256:     policyHash("private"),
		Commit:           r.Release.Commit,
		DescriptorSHA256: r.Release.DescriptorSHA256,
	}
	ports := fleetinstall.ApprovalPorts{
		Intent:  func(context.Context, ft.Key) (ft.Intent, error) { return rig.intent, nil },
		Jobs:    rig,
		Binding: fleetinstall.FixedBinding{Owner: b.DestinationService, Journal: b.ControlService},
		Startup: fleetinstall.StartupSources{
			Release:    func(context.Context) (fleetinstall.RuntimeRelease, error) { return r.Release, nil },
			Deployment: func(context.Context) (fleetinstall.DeploymentID, error) { return d, nil },
		},
		Scope: func(context.Context, *fv.FleetRequest, fleetinstall.Occurrence) (fleetinstall.Scope, error) {
			return j.Scope, nil
		},
	}
	rig.approval = fleetinstall.SpotApproval{
		Policy:    g.policy,
		Ports:     ports,
		Work:      fleetinstall.Work{Job: j, Request: req, Resolution: resolution},
		Candidate: candidate,
		Local:     fleetinstall.LocalPolicy{Limits: l, Tool: tool},
	}
	r.Binding = b
	r.RequestSHA256, err = fleetinstall.RequestSHA256(req)
	if err != nil {
		t.Fatal(err)
	}
	g.record.RequestSHA256 = r.RequestSHA256
	if prepare != nil {
		prepare(rig)
		r.Binding.Fence = rig.intent.Plan.Fence
	}
	rig.signer, err = fleetinstall.NewSpotJournal(ctx, r, rig.approval)
	if err != nil {
		t.Fatal(err)
	}
	rig.controller = ft.NewController(
		ft.ControllerConfig{
			Hooks:     ft.Hooks{Clock: g.state.Clock},
			Journal:   rig,
			State:     rig,
			Links:     rig,
			Returns:   rig,
			Authority: rig,
			Binder:    fleet.LocalBinder{},
			Checker:   fleet.Constraints{},
		},
	)
	return rig
}

func (g *grantedSpot) exercise(t *testing.T, guest *spotGuest, open func() SpotInstallation) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := g.signer.Binding()
	if err := open().Bootstrap(ctx, b.Worker); err != nil {
		t.Fatal("bootstrap", err, guest.diagnostics())
	}
	data, err := os.ReadFile(filepath.Join(guest.root, "installation"))
	if err != nil || strings.Contains(string(data), "unrelated") {
		t.Fatal("project disclosure", err)
	}
	s := open()
	route, err := s.Current(ctx, b.Worker)
	if err != nil {
		t.Fatal(err)
	}
	owner := ft.SSHOwner{
		Host:              b.Host,
		Executable:        guest.ssh,
		SpotPin:           route.Pin,
		AuthenticatedPeer: func() (fleet.Authority, bool) { return b.Worker, true },
	}
	status, err := owner.Owner(ctx)
	if err != nil || !status.Recovered {
		t.Fatal("owner", err, guest.diagnostics())
	}
	sessions := spotSessions{lifetime: func() context.Context { return ctx }}
	if err = sessions.connect(ctx, s, b, route); err != nil {
		t.Fatal("restart", err)
	}
	defer func() {
		cancel()
		if stopped := <-sessions.stopped; stopped == nil {
			t.Fatal("subscription survived cancellation")
		}
	}()
	t.Log("service restart recovered the same bootstrapped owner")
	t.Cleanup(func() {
		files, err := filepath.Glob(filepath.Join(guest.root, "busy-*"))
		if err != nil {
			t.Error(err)
		}
		for _, path := range files {
			marker, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
			if err != nil {
				t.Error(err)
				continue
			}
			_, err = marker.WriteString("stop\n")
			if err = errors.Join(err, unix.Flock(int(marker.Fd()), unix.LOCK_EX), marker.Close()); err != nil {
				t.Error(err)
			}
		}
	})
	busy := ft.SessionBootstrap{Busy: owner}
	if err = busy.Ensure(ctx, b.Fence, g.access.Endpoint); err != nil {
		t.Fatal("reserve", err, g.reads.Load(), guest.diagnostics())
	}
	t.Log("bootstrap recovered, signed reservation", g.reads.Load())
	execution := ft.Execution{Binding: g.approval.Work.Binding, Grant: g.intent.Grant, Route: b.Route}
	err = s.Exchange(ctx, execution, g.access.Endpoint, func(stream io.ReadWriter) error {
		var reply struct {
			Need           bool
			Digest, Source string
		}
		dec := json.NewDecoder(stream)
		if err := dec.Decode(&reply); err != nil || !reply.Need {
			return fmt.Errorf("missing archive request %w", err)
		}
		tw := tar.NewWriter(stream)
		if err := tw.WriteHeader(&tar.Header{Name: "bin", Mode: 0700, Typeflag: tar.TypeDir}); err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: "bin/env", Mode: 0555, Typeflag: tar.TypeReg, Size: 8}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, "approved"); err != nil {
			return err
		}
		if err := tw.Close(); err != nil {
			return err
		}
		if err := dec.Decode(
			&reply,
		); err != nil || reply.Need || reply.Digest != g.approval.Work.ClosureSHA256 ||
			!strings.HasPrefix(reply.Source, guest.root+"/exports/") {
			return fmt.Errorf("export receipt %v %w", reply, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err, g.reads.Load(), guest.diagnostics())
	}
	if g.collect != nil {
		g.collect(<-guest.recovered)
	}
	if err = busy.Cleanup(ctx, b.Fence, g.access.Endpoint); err == nil || g.reads.Load() < 4 {
		t.Fatal(err, g.reads.Load())
	}
	t.Logf(
		"checked execution %s multi-project export acknowledged, premature cleanup refused, strict SSH reconnect signed reads=%d",
		b.Fence.AttemptId,
		g.reads.Load(),
	)
}

type lockedSpotBoundary struct {
	*spotBoundary
	mu sync.Mutex
}

func (b *lockedSpotBoundary) Command(ctx context.Context, c hostexec.CommandCall) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spotBoundary.Command(ctx, c)
}

package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Independent process: compare exact packets, including the fence and payload,
// to the test's expectations. No test control data rides the link or its env.
const routeProbe = `package main
import ("bytes"; "os"; "io"; "strings")
const root = %q
func read(name string) []byte {
 b, err := os.ReadFile(root+name); if err != nil { os.Exit(1) }; return b
}
func packet(size int) []byte {
 b := make([]byte,size); if _,err:=io.ReadFull(os.Stdin,b);err!=nil {os.Exit(2)};return b
}
func send(b []byte) {if _,err:=os.Stdout.Write(b);err!=nil {os.Exit(3)}}
func main() {
 if strings.Join(os.Args," ")!="orrery-fleet-helper fleet-stdio" || len(os.Environ())!=0 || len(read("busy"))==0 {os.Exit(4)}
 hello:=read("hello"); got:=packet(len(hello)); start:=len(hello)-32
 if !bytes.Equal(hello[:start],got[:start]) {os.Exit(5)}
 if err:=os.WriteFile(root+"seen",got[start:],0600);err!=nil {os.Exit(6)}
 send(bytes.Replace(read("ready"),hello[start:],got[start:],1))
 want:=read("request"); if !bytes.Equal(want,packet(len(want))) {os.Exit(7)}
 send(read("reply")); os.Stderr.WriteString("sensitive diagnostic"); os.Exit(75)
}`

type routeFacts struct {
	clock.Clock
	now       time.Time
	access    Access
	root      string
	owner     string
	calls     int
	acquires  int
	replaceAt int
}

func (r *routeFacts) Now() time.Time { return r.now }

func (r *routeFacts) Current(context.Context, Grant, fleet.Route) (Access, error) {
	r.calls++
	if r.calls == r.replaceAt {
		changed := r.access
		changed.Endpoint.Worker.Controller = true
		return changed, nil
	}
	return r.access, nil
}

func (r *routeFacts) Acquire(_ context.Context, _ *wire.Fence, id string) error {
	r.acquires++
	if r.owner != "" && r.owner != id {
		return errRoute
	}
	r.owner = id
	return os.WriteFile(r.root+"busy", []byte(id), 0o600)
}

func (r *routeFacts) Release(_ context.Context, _ *wire.Fence, id string) error {
	if r.owner != id {
		return errRoute
	}
	r.owner = ""
	return os.Remove(r.root + "busy")
}

func routeFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func routePacket(t *testing.T, path string, frame *wire.Frame) {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteFrame(&buf, frame); err != nil {
		t.Fatal(err)
	}
	exectest.WriteFile(t, path, buf.Bytes(), 0o600)
}

func TestFleetR7_Routes(t *testing.T) {
	root := t.TempDir() + "/"
	exectest.WriteFile(t, root+"probe.go", fmt.Appendf(nil, routeProbe, root), 0o600)
	build := exec.CommandContext(t.Context(), "go", "build", "-o", root+"helper", root+"probe.go")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("probe build: %v: %s", err, out)
	}
	// Pin a runnable probe with an inert trailer so the SSH test can change
	// its digest without changing either its size or handshake behavior.
	probe := routeFile(t, root+"helper")
	exectest.WriteFile(t, root+"helper", append(probe, 'A'), 0o700)
	t.Setenv("SSH_AUTH_SOCK", "/synthetic/agent")
	t.Setenv("PRIVATE_TOKEN", "must-not-travel")
	for _, name := range []string{"local", "SSH"} {
		t.Run(name, func(t *testing.T) { exerciseRoute(t, root, name == "local") })
	}
}

func exerciseRoute(t *testing.T, root string, local bool) {
	t.Helper()
	ctx := t.Context()
	f := protocolFence()
	route := fleet.Route{Class: "private", Name: "selected"}
	helper := &fleetv1.FleetComponent{
		Version: "executor",
		Sha256:  fmt.Sprintf("%x", sha256.Sum256(routeFile(t, root+"helper"))),
	}
	runner := &fleetv1.FleetComponent{Version: "runner", Sha256: strings.Repeat("b", 64)}
	origin := &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot"}
	if local {
		origin = f.Machine
	}
	pins := &fleetv1.FleetPins{Runner: runner}
	plan := Plan{
		Fence:    f,
		Manifest: &wire.Manifest{Origin: origin, Pins: pins, Argv: []string{"literal; $(not-shell)"}},
	}
	var err error
	f.ManifestSha256, err = ManifestSHA256(plan.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	g := Grant{
		Request: &fleetv1.FleetRequest{RequestId: f.RequestId, Origin: origin, Pins: pins},
		Board: &fleetv1.FleetRecord{
			RecordId: f.BoardId,
			Body:     &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{Generation: f.GetBoardGeneration()}},
		},
		Lease:  &fleetv1.FleetRecord{RecordId: f.LeaseId},
		Ruling: &fleetv1.FleetRecord{RecordId: f.RulingId},
		Attempt: &fleetv1.FleetRecord{
			RecordId: f.AttemptId,
			Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{
				Machine: f.Machine, GrantId: f.GrantId, LeaseId: f.LeaseId, HolderId: f.HolderId}},
		},
	}
	facts := &routeFacts{now: time.Unix(100, 0), root: root}
	fresh := fleet.Freshness{ObservedAt: facts.now, ValidUntil: facts.now.Add(time.Hour), Authenticated: true}
	e := Endpoint{
		Local:       local,
		Helper:      helper,
		Worker:      fleet.Authority{Name: "worker", Worker: true, OriginPC: local, Machine: f.Machine},
		Reach:       fleet.Reach{Route: route, Origin: origin, Destination: f.Machine},
		Observation: fleet.Observation{Host: "worker", Machine: f.Machine, Freshness: fresh},
	}
	if !local {
		e.SSHHost = "synthetic.invalid"
		syntheticSSH(t, root)
	}
	originHost := e.Worker
	hosts := []fleet.Authority{e.Worker}
	if !local {
		originHost = fleet.Authority{Name: "origin", Machine: origin, OriginPC: true}
		hosts = append(hosts, originHost)
	}
	facts.access = Access{Endpoint: e, Policy: Policy{Tool: ToolConfig{Runner: runner}}, Candidate: fleet.Candidate{
		Origin:      origin,
		Destination: f.Machine,
		Route:       route,
		Profile:     fleet.Profile{Locality: fleet.LocalityPortable, Routes: []fleet.Route{route}},
		Inventory: fleet.Inventory{
			Hosts:  hosts,
			Routes: []fleet.Reach{e.Reach},
			Facts: fleet.Facts{
				Origin:   fleet.Observation{Host: originHost.Name, Machine: origin, Freshness: fresh},
				Machines: []fleet.Observation{e.Observation},
			},
		},
	}}
	cfg := LinkConfig{
		Hooks:            Hooks{Clock: facts},
		Authority:        facts,
		Bootstrap:        SessionBootstrap{Busy: facts},
		HelperExecutable: root + "helper",
		SSHExecutable:    root + "ssh",
	}
	links := NewLinker(cfg)
	// The independent packet probe simulates the helper, not its owner. Give
	// both launchers a private connected endpoint, outside the framed stream.
	ownerRoot := filepath.Join(root, ".local/state/orrery/fleet-owner/owner")
	if err := os.MkdirAll(ownerRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := outputRoot(ownerRoot, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	listener, err := privateListener(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	links.Owner = localSession(func(context.Context, Endpoint) (*os.File, error) {
		addr, ok := listener.Addr().(*net.UnixAddr)
		if !ok {
			return nil, errRoute
		}
		conn, err := net.DialUnix("unix", nil, addr)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		return conn.File()
	})
	challenge := bytes.Repeat([]byte{0xee}, 32)
	ready := &wire.Ready{Challenge: challenge, Machine: f.Machine, Helper: helper, Runner: runner}
	putReady := func(value *wire.Ready) {
		routePacket(t, root+"ready", &wire.Frame{Version: 1, Operation: &wire.Frame_Ready{Ready: value}})
	}
	putReady(ready)
	routePacket(
		t,
		root+"hello",
		&wire.Frame{Version: 1, Operation: &wire.Frame_Hello{Hello: &wire.Hello{Challenge: challenge}}},
	)
	request := &wire.Frame{Version: 1, Fence: f, Operation: &wire.Frame_Prepare{Prepare: plan.Manifest}}
	routePacket(t, root+"request", request)
	routePacket(
		t,
		root+"reply",
		&wire.Frame{
			Version: 1,
			Fence:   f,
			Operation: &wire.Frame_Receipt{
				Receipt: &wire.Receipt{Result: &fleetv1.FleetResult{ExitStatus: proto.Int32(75)}},
			},
		},
	)
	dial := func() Link {
		t.Helper()
		link, dialErr := links.Connect(ctx, g, route, plan)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		return link
	}
	deny := func() {
		t.Helper()
		link, dialErr := links.Connect(ctx, g, route, plan)
		if link != nil || dialErr == nil || strings.Contains(dialErr.Error(), "sensitive") {
			t.Fatal("unsafe dial")
		}
	}
	if local {
		badCfg := cfg
		badCfg.HelperExecutable = root + "/untrusted"
		changed := routeFile(t, root+"helper")
		exectest.WriteFile(t, badCfg.HelperExecutable, append(changed, 1), 0o700)
		badLinks := NewLinker(badCfg)
		badLinks.Owner = links.Owner
		if link, badErr := badLinks.Connect(ctx, g, route, plan); badErr == nil || link != nil {
			t.Fatal("unverified local helper")
		}
		t.Log("local executable digest mismatch refused before exec")
	}
	callsBefore := facts.calls
	link := dial()
	first := routeFile(t, root+"seen")
	if err = link.Send(ctx, request); err != nil {
		t.Fatal(err)
	}
	reply, err := link.Receive(ctx)
	if err != nil || reply.GetReceipt().GetResult().GetExitStatus() != 75 {
		t.Fatal("missing command status")
	}
	if frame, loss := link.Receive(
		ctx,
	); frame != nil || !errors.Is(loss, ErrLinkLost) || strings.Contains(loss.Error(), "sensitive") ||
		facts.owner == "" || facts.calls != callsBefore+2 {
		t.Fatal("unexpected drop result")
	}
	if err = link.Close(); err != nil {
		t.Fatal(err)
	}
	t.Log(
		"helper argv, clean environment, busy before handshake and exact framed bytes verified; command exit 75 then link loss, not cleanup",
	)
	if !local {
		auditSSH(t, root, e.SSHHost)
		installed := root + ".local/libexec/orrery-fleet-helper"
		if err = os.MkdirAll(filepath.Dir(installed), 0o700); err != nil {
			t.Fatal(err)
		}
		exectest.WriteFile(t, installed, []byte("wrong"), 0o700)
		deny()
		other := routeFile(t, root+"helper")
		other[len(other)-1] = 'B'
		exectest.WriteFile(t, installed, other, 0o700)
		deny()
		if !bytes.Equal(first, routeFile(t, root+"seen")) {
			t.Fatal("unverified installed helper reached handshake")
		}
		t.Log("short installation and same-length runnable helper with mismatched SHA-256 refused before handshake")
		exectest.WriteFile(t, installed, routeFile(t, root+"helper"), 0o700)
		t.Log(
			"cold helper transferred; mismatched installation refused; SSH forwarding disabled and credentials confined",
		)
	}
	link = dial()
	if bytes.Equal(first, routeFile(t, root+"seen")) {
		t.Fatal("reused challenge")
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { _, readErr := link.Receive(cancelCtx); result <- readErr }()
	cancel()
	if !errors.Is(<-result, context.Canceled) || link.Close() != nil {
		t.Fatal("cancel did not reap")
	}
	for _, change := range []func(*wire.Ready){
		func(v *wire.Ready) { v.Machine.Incarnation = "replacement" }, func(v *wire.Ready) { v.Helper.Version = "different" },
		func(v *wire.Ready) { v.Runner.Sha256 = strings.Repeat("c", 64) }, func(v *wire.Ready) { v.Challenge = []byte("replay") },
	} {
		bad := proto.CloneOf(ready)
		change(bad)
		putReady(bad)
		deny()
	}
	putReady(ready)
	facts.replaceAt = facts.calls + 2
	deny()
	if facts.calls != facts.replaceAt {
		t.Fatal("did not recheck authority after handshake")
	}
	before := facts.acquires
	facts.access.Candidate.Inventory.Routes = nil
	deny()
	facts.access.Candidate.Inventory.Routes = []fleet.Reach{e.Reach}
	for _, change := range []func(*Endpoint){func(v *Endpoint) { v.Worker.Controller = true }, func(v *Endpoint) { v.Observation.Freshness.Authenticated = false },
		func(v *Endpoint) { v.Observation.Freshness.ValidUntil = facts.now }, func(v *Endpoint) { v.Reach.Route.Name = "other" },
		func(v *Endpoint) { v.Observation.Machine = origin; v.Observation.Host = "replacement" }, func(v *Endpoint) { v.SSHHost = "-oProxyCommand=bad" },
	} {
		bad := e
		change(&bad)
		facts.access.Endpoint = bad
		deny()
	}
	if err = links.Cleanup(ctx, g, route, f); err == nil || facts.owner == "" {
		t.Fatal("invalid cleanup route")
	}
	facts.access.Endpoint = e
	if !local {
		g.Request.OriginOnly = true
		plan.Manifest.OriginOnly = true
		f.ManifestSha256, err = ManifestSHA256(plan.Manifest)
		if err != nil {
			t.Fatal(err)
		}
		deny()
		t.Log("origin-only relocation refused")
		g.Request.OriginOnly = false
		plan.Manifest.OriginOnly = false
		f.ManifestSha256, err = ManifestSHA256(plan.Manifest)
		if err != nil {
			t.Fatal(err)
		}
	}
	if before != facts.acquires {
		t.Fatal("attempted bootstrap on forbidden route")
	}
	if err = NewLinker(cfg).Cleanup(ctx, g, route, f); err != nil || facts.owner != "" {
		t.Fatal("owned recovery failed")
	}
	t.Log(
		"fresh challenge on reconnect; changed identity, executor, runner, controller and invalid reach refused; cancellation and owned cleanup verified",
	)
}

func syntheticSSH(t *testing.T, root string) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!%s -I
import os,sys
root=%q
if os.environ.get("SSH_AUTH_SOCK")!="/synthetic/agent" or "PRIVATE_TOKEN" in os.environ: sys.exit(2)
with open(root+"args","wb") as f: f.write(b"\0".join(os.fsencode(a) for a in sys.argv[1:]))
os.execve("/bin/sh",["sh","-c",sys.argv[-1]],{"HOME":root,"PATH":os.path.dirname(sys.executable)})
`, python, root)
	exectest.WriteFile(t, root+"ssh", []byte(script), 0o700)
}

func auditSSH(t *testing.T, root, host string) {
	t.Helper()
	args := strings.Split(string(routeFile(t, root+"args")), "\x00")
	if len(args) < 3 || !slices.Equal(args[len(args)-3:], []string{"--", host, remoteBootstrap}) {
		t.Fatal("not the exact private endpoint")
	}
	for _, required := range []string{"-a", "-x", "-T", "-oClearAllForwardings=yes", "-oForwardAgent=no", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oBatchMode=yes"} {
		if !slices.Contains(args, required) {
			t.Fatal("missing ssh protection")
		}
	}
}

package fleetinstall_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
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

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type custodyRig struct {
	*serviceRig
	fleet.Journal
	fleettransport.State[fleettransport.Intent]
	fleettransport.Linker
	fleettransport.ResultStore
	signer                                *fleettransport.SpotSigner
	controller                            *fleettransport.JournalController
	intent                                fleettransport.Intent
	access                                fleettransport.Access
	history                               fleet.History
	cut                                   bool
	reads                                 atomic.Int32
	alter                                 func([]byte) []byte
	authority                             fleetinstall.SpotAuthority
	bindingMu                             sync.Mutex
	binding                               fleettransport.SpotBinding
	snapshot                              fleet.CapacitySnapshot
	observation                           fleet.CapacityObservation
	state, root, home, executable, helper string
	revoked                               chan struct{}
	// claim, when set, makes the destination a claimed spot site built from
	// this rig's own intent instead of the plain rig Site.
	claim *fleetinstall.SpotClaim
}

func (r *custodyRig) Now() time.Time                            { return r.reader.Now() }
func (*custodyRig) After(time.Duration) <-chan time.Time        { return nil }
func (*custodyRig) AfterFunc(time.Duration, func()) func() bool { return func() bool { return true } }
func (r *custodyRig) Current(context.Context, fleettransport.Grant, fleet.Route) (fleettransport.Access, error) {
	return r.access, nil
}

func custodyOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func custodyKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	custodyOK(t, err)
	key, err := ssh.NewPublicKey(pub)
	custodyOK(t, err)
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func (r *custodyRig) record(t *testing.T, id, instance, name string) {
	t.Helper()
	dir := filepath.Join(r.state, "operations", id)
	custodyOK(t, os.MkdirAll(dir, 0700))
	data := fmt.Sprintf(
		`{"operation":%q,"action":"launch","events":[{"phase":"launched","region":"west","name":%q,"instance":%q,"token":"private"},{"phase":"ready","region":"west","name":%q,"instance":%q}]}`,
		id,
		name,
		instance,
		name,
		instance,
	)
	custodyOK(t, os.WriteFile(filepath.Join(dir, "record"), []byte(data), 0600))
}

func (r *custodyRig) hosts(t *testing.T, entries string) {
	t.Helper()
	custodyOK(t, os.WriteFile(filepath.Join(r.state, "known_hosts"), []byte(entries), 0600))
}

type launcherFixture struct{ state, root, key string }

func newCustody(t *testing.T, origin, helper, hash string, launcher launcherFixture) *custodyRig {
	t.Helper()
	r := &custodyRig{
		serviceRig: newServiceRig(t),
		state:      launcher.state,
		root:       launcher.root,
		home:       privateRoot(t),
		revoked:    make(chan struct{}),
	}
	r.helper = helper
	r.deployment.Pins.Helper.Sha256 = hash
	r.peer.Protocol, r.peer.Process = "", "protected"
	r.peer.Local, r.peer.Node, r.peer.SSHHost, r.peer.Class = false, false, "joshsymonds@worker", "spot"
	r.deployment.Expected = r.peer
	ep, _, err := r.reader.Endpoint(t.Context(), serviceName)
	custodyOK(t, err)
	w := ep.Host
	controller := fleet.Authority{
		Name:       "control",
		Mapping:    "controller",
		Controller: true,
		BootID:     "boot",
		Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "control"},
	}
	key := launcher.key
	r.record(t, "launch", "i-one", w.Name)
	r.hosts(t, "other "+custodyKey(t)+"\nworker "+key+"\n")
	fence := &wire.Fence{
		Machine:         w.Machine,
		BoardGeneration: proto.Uint64(1),
		RequestId:       "request",
		BoardId:         "board",
		RulingId:        "ruling",
		GrantId:         "grant",
		LeaseId:         "lease",
		HolderId:        "holder",
		AttemptId:       "attempt",
		ManifestSha256:  strings.Repeat("a", 64),
	}
	r.binding = fleettransport.SpotBinding{
		Worker:     w,
		Controller: controller,
		ControlService: fleetinstall.ServiceIdentity{
			Principal: "controller",
			Process:   "journal",
			Revision:  "installed",
		},
		DestinationService: r.peer.ServiceIdentity,
		Host:               r.peer.SSHHost,
		HostKey:            key,
		Fence:              fence,
		Origin:             &fv.FleetMachine{MachineId: origin, Incarnation: "origin"},
		Route:              fleet.Route{Name: "authorized", Class: "spot"},
	}
	r.journal(t)
	target := fleet.CapacityIdentity{
		Generation: 1,
		LaunchID:   "launch",
		ProviderID: "i-one",
		Name:       w.Name,
		Machine:    w.Machine,
	}
	r.snapshot = fleet.CapacitySnapshot{
		Slot:     "gate",
		Revision: 1,
		Class:    "spot",
		Launcher: "vermissian",
		Target:   target,
	}
	r.observation = fleet.CapacityObservation{
		Target:            target,
		Slot:              "gate",
		Presence:          fleet.CapacityPresent,
		OwnershipVerified: true,
		CoveredOperation:  target.LaunchID,
		ThroughRevision:   r.snapshot.Revision,
		Permission:        fleet.CapacityAuthorized,
		SerializedGuard:   true,
		Provider: fleet.Provider{
			Class:     "spot",
			Launcher:  "vermissian",
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: r.Now(), ValidUntil: r.Now().Add(time.Minute)},
			Instances: []fleet.Instance{{ID: target.Name, Machine: w.Machine, Spot: true}},
		},
	}
	r.authority = fleetinstall.SpotAuthority{
		Root:    privateRoot(t),
		Now:     r.Now,
		Current: func(context.Context) (fleet.CapacitySnapshot, string, error) { return r.snapshot, "west", nil },
		ObserveCapacity: func(context.Context, fleet.CapacitySnapshot) (fleet.CapacityObservation, error) {
			return r.observation, nil
		},
		Launcher: func(_ context.Context, target fleet.CapacityIdentity, region string) (fleetinstall.LaunchPin, error) {
			return fleetinstall.LauncherPin(r.state, r.root, target, region)
		},
		Deployment: func(context.Context) (fleettransport.SpotBinding, error) { return r.binding.Snapshot(), nil },
	}
	r.executable = filepath.Join(r.home, "ssh")
	// Simulate an ambient key the client could use if config isolation were lost.
	python, err := exec.LookPath("python3")
	custodyOK(t, err)
	script := fmt.Sprintf(`#!/bin/sh
set -eu
export HOME=%q PATH=%q
case " $* " in *" -F none "*" -oGlobalKnownHostsFile=none -oKnownHostsCommand=none "*) isolated=yes;; *) isolated=no;; esac
for arg do
 case "$arg" in -oUserKnownHostsFile=*) file=${arg#*=};; esac
 command=$arg
done
read -r alias kind blob < "$file"
read -r peer < "$HOME/peer"
if test "$isolated" = no; then
 read -r name kind blob < "$HOME/.ssh/known_hosts"
 test "$name $kind $blob" = "worker $peer"
else
 test "$alias $kind $blob" = "orrery-spot $peer"
fi
case "$command" in
 *"'installation'") read -r line < "$HOME/service"; printf '%%s' "$line"; exit 0;;
 *"'inventory'") read -r line < "$HOME/live"; printf '%%s' "$line"; exit 0;;
 *orrery-fleet-owner-bootstrap*) exec python3 -I -S -c '
import socket,sys,os
s=socket.socket(socket.AF_UNIX)
os.chdir(os.environ["HOME"])
s.connect("bootstrap")
s.sendall(sys.stdin.buffer.readline())
os.write(1,s.recv(1))
';;
 *os.memfd_create*) echo helper >> "$HOME/transfers";;
esac
exec /bin/sh -c "$command"
`, r.home, filepath.Dir(python)+":/usr/bin:/bin")
	custodyOK(t, os.WriteFile(r.executable, []byte(script), 0700))
	custodyOK(t, os.WriteFile(filepath.Join(r.home, "peer"), []byte(key+"\n"), 0600))
	return r
}

func (r *custodyRig) recover(t *testing.T, route *fleetinstall.SpotRoute) context.CancelFunc {
	t.Helper()
	life, stop := context.WithCancel(t.Context())
	measured, err := r.reader.Bind(t.Context(), serviceName)
	custodyOK(t, err)
	root := filepath.Join(r.home, ".local/state/orrery/fleet-owner")
	custodyOK(t, os.MkdirAll(root, 0700))
	site := fleettransport.Authority(r)
	if r.claim != nil {
		claimed, siteErr := fleetinstall.SyntheticSpotSite(root, r.binding.Snapshot(), measured, *r.claim)
		custodyOK(t, siteErr)
		site = claimed
	}
	// A session can finish its signed reply after the owner lock is released.
	signer := r.signer
	proof := fleettransport.SpotProof{
		Current: func() (fleettransport.SpotBinding, bool) {
			r.bindingMu.Lock()
			defer r.bindingMu.Unlock()
			return r.binding.Snapshot(), true
		},
		Revoked: r.revoked,
	}
	dir, err := os.Open(r.home)
	custodyOK(t, err)
	defer dir.Close()
	listener, err := net.ListenUnix(
		"unix",
		&net.UnixAddr{Name: fmt.Sprintf("/proc/self/fd/%d/bootstrap", dir.Fd()), Net: "unix"},
	)
	custodyOK(t, err)
	done := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			done <- acceptErr
			return
		}
		_, bootstrapErr := fleetinstall.BootstrapSpot(
			life,
			fleetinstall.LocalServices{Root: root, Clock: r, Site: site, Measure: measured, Probe: measured},
			fleettransport.SpotDestination{
				Binding: r.binding,
				Live:    proof,
				Accept: func(ctx context.Context) (fleettransport.SpotSession, error) {
					local, remote := net.Pipe()
					if r.alter != nil {
						remote = alterReply{remote, r.alter}
					}
					go func() {
						if serveErr := signer.ServeSession(
							context.WithoutCancel(ctx),
							r.controller,
							fleettransport.SpotSession{ReadWriteCloser: remote, Proof: proof},
						); serveErr == nil {
							r.reads.Add(1)
						}
					}()
					return fleettransport.SpotSession{ReadWriteCloser: local, Proof: proof}, nil
				},
			},
			conn,
			conn,
		)
		done <- errors.Join(bootstrapErr, conn.Close())
	}()
	err = route.Bootstrap(
		t.Context(),
		fleettransport.SpotSSH{
			Executable: r.executable,
			Authenticate: func(_ context.Context, p *os.Process) (fleettransport.SpotProof, error) {
				if p == nil {
					return fleettransport.SpotProof{}, fleettransport.ErrLinkLost
				}
				return proof, nil
			},
		},
	)
	custodyOK(t, errors.Join(err, listener.Close(), <-done))
	return stop
}

func (r *custodyRig) handoff(t *testing.T, route *fleetinstall.SpotRoute) error {
	t.Helper()
	for name, facts := range map[string]any{"service": r.service, "live": r.live} {
		data, marshalErr := json.Marshal(facts)
		custodyOK(t, marshalErr)
		custodyOK(t, os.WriteFile(filepath.Join(r.home, name), append(data, 10), 0600))
	}
	routes, err := fleetinstall.NewRoutes(
		func(ctx context.Context, fence *wire.Fence) (fleetinstall.RouteBinding, error) {
			binding, _, resolveErr := route.Resolve(
				ctx,
				fence,
				r.reader,
				fleettransport.ExecutorConfig{SSHExecutable: r.executable},
			)
			return binding, resolveErr
		},
		r.Now,
	)
	custodyOK(t, err)
	_, err = routes.Current(t.Context(), r.binding.Fence)
	if err != nil {
		return err
	}
	bootstrap := fleettransport.SessionBootstrap{Busy: routes}
	links := fleettransport.NewLinker(
		fleettransport.LinkConfig{
			Hooks:            fleettransport.Hooks{Clock: r},
			Authority:        r,
			Bootstrap:        bootstrap,
			SSHExecutable:    r.executable,
			HelperExecutable: r.helper,
			SpotPin:          route.Pin,
		},
	)
	link, err := links.Connect(t.Context(), r.intent.Grant, r.intent.Route, r.intent.Plan)
	if err != nil {
		return err
	}
	if r.cut {
		r.observation.OwnershipVerified = false
		if sendErr := link.Send(
			t.Context(),
			&wire.Frame{
				Version:   fleettransport.ProtocolVersion,
				Fence:     r.binding.Fence,
				Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}},
			},
		); sendErr == nil {
			t.Fatal("live session survived provider revocation")
		}
	}
	return link.Close()
}

func TestFleetR9_SpotCustody(t *testing.T) {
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
	for _, mode := range []string{"authenticated",
		"provider-mismatch",
		"endpoint-substitution",
		"control-loss",
		"restart",
		"busy-through-collection",
		"late-result",
		"independent-fixed",
		"missing-pin",
		"conflicting-pin",
		"stale-launcher",
		"changed-key",
		"name-reuse",
		"key-reuse",
		"substituted-peer",
		"changed-device",
		"changed-boot",
		"changed-runtime",
		"reconnect-substitution",
		"expired-provider",
		"stale-operation",
		"stale-revision",
		"restart-device", "wrong-list",
		"guard-loss",
		"ambient-key",
		"replay",
		"tampered-reply",
		"stale-verifier",
		"changed-provider-mid-session",
	} {
		t.Run(mode, func(t *testing.T) {
			launcher := launcherFixture{privateRoot(t), privateRoot(t), custodyKey(t)}
			for _, origin := range []string{"vermissian", "gnomon"} {
				t.Run(origin, func(t *testing.T) { exerciseCustody(t, mode, origin, helper, hash, launcher) })
			}
		})
	}
}

func exerciseCustody(t *testing.T, mode, origin, helper, hash string, launcher launcherFixture) {
	t.Helper()
	r := newCustody(t, origin, helper, hash, launcher)
	t.Cleanup(func() { r.retire(t) })
	route, err := r.authority.Bind(t.Context(), r.binding)
	custodyOK(t, err)
	switch mode {
	case "replay":
		var saved []byte
		var once sync.Once
		r.alter = func(p []byte) []byte { once.Do(func() { saved = bytes.Clone(p) }); return saved }
	case "tampered-reply":
		r.alter = func(p []byte) []byte {
			return bytes.Replace(p, []byte(`"cancel":false`), []byte(`"cancel":true`), 1)
		}
	case "changed-provider-mid-session":
		r.cut = true
	}
	stop := r.recover(t, route)
	defer stop()
	handoffs, refusals := 0, 0
	try := func() {
		if err = r.handoff(t, route); err != nil {
			refusals++
			return
		}
		handoffs++
	}
	want := 0
	switch mode {
	case "authenticated":
		want = 1
	case "stale-verifier":
		other, signErr := fleettransport.NewSpotSigner(r.binding)
		custodyOK(t, signErr)
		route, err = r.authority.Bind(t.Context(), other.Binding())
		custodyOK(t, err)
	case "changed-provider-mid-session":
		want = 1
	case "provider-mismatch":
		r.observation.Target.ProviderID = "i-two"
	case "restart-device":
		r.bindingMu.Lock()
		r.binding.Worker.DeviceIDs = []string{"substituted"}
		r.bindingMu.Unlock()
		if _, bindErr := r.authority.Bind(t.Context(), r.binding); bindErr == nil {
			t.Fatal("changed device on recovery")
		}
	case "wrong-list":
		r.observation.Provider.Instances[0].ID = "other"
	case "stale-operation":
		r.observation.CoveredOperation = "previous"
	case "stale-revision":
		r.observation.ThroughRevision = 0
	case "guard-loss":
		r.observation.SerializedGuard = false
	case "endpoint-substitution":
		r.bindingMu.Lock()
		r.binding.Host = "joshsymonds@other"
		r.bindingMu.Unlock()
	case "control-loss":
		close(r.revoked)
	case "restart":
		try()
		r.checkBusy(t)
		stop()
		// Wait on the actual owner lifetime lock, with no wall clock.
		lock, openErr := os.Open(filepath.Join(r.home, ".local/state/orrery/fleet-owner/owner"))
		custodyOK(t, openErr)
		custodyOK(t, unix.Flock(int(lock.Fd()), unix.LOCK_EX))
		custodyOK(t, lock.Close())
		r.signer, err = fleettransport.NewSpotSigner(r.binding)
		custodyOK(t, err)
		r.bindingMu.Lock()
		r.binding = r.signer.Binding()
		r.bindingMu.Unlock()
		route, err = r.authority.Bind(t.Context(), r.binding)
		custodyOK(t, err)
		restarted := r.recover(t, route)
		defer restarted()
		r.checkBusy(t)
		want = 2
	case "busy-through-collection":
		try()
		r.checkBusy(t)
		bootstrap := fleettransport.SessionBootstrap{
			Busy: fleettransport.SSHOwner{
				Host:              r.binding.Host,
				Executable:        r.executable,
				SpotPin:           route.Pin,
				AuthenticatedPeer: func() (fleet.Authority, bool) { return r.binding.Worker, true },
			},
		}
		if bootstrap.Cleanup(t.Context(), r.binding.Fence, r.access.Endpoint) == nil {
			t.Fatal("unverified cleanup")
		}
		r.checkBusy(t)
		want = 2
	case "late-result":
		next := proto.CloneOf(r.intent.Grant.Attempt)
		next.SupersedesRecordId = next.RecordId
		next.RecordId = "replacement"
		r.history.Records = append(r.history.Records, next)
	case "independent-fixed":
		r.observation.OwnershipVerified = false
		fixed := newServiceRig(t)
		_, _, fixedErr := fixed.reader.Endpoint(t.Context(), serviceName)
		custodyOK(t, fixedErr)
	case "missing-pin":
		r.hosts(t, "")
	case "conflicting-pin":
		r.hosts(t, "worker "+r.binding.HostKey+"\nworker "+custodyKey(t)+"\n")
	case "stale-launcher":
		r.record(t, "launch", "i-old", serviceName)
	case "changed-key":
		key := custodyKey(t)
		r.hosts(t, "worker "+key+"\n")
		next := r.binding.Snapshot()
		next.HostKey = key
		if _, bindErr := r.authority.Bind(t.Context(), next); bindErr == nil {
			t.Fatal("repinned on recovery")
		}
	case "name-reuse", "key-reuse":
		target := r.snapshot.Target
		target.Generation, target.LaunchID, target.ProviderID = 2, "new", "i-two"
		target.Machine = &fv.FleetMachine{MachineId: "other", Incarnation: "next"}
		key := custodyKey(t)
		if mode == "key-reuse" {
			target.Name = "other"
			key = r.binding.HostKey
		}
		r.record(t, "new", "i-two", target.Name)
		r.hosts(t, target.Name+" "+key+"\n")
		if _, reuseErr := fleetinstall.LauncherPin(r.state, r.root, target, "west"); reuseErr == nil {
			t.Fatal("reused launcher binding")
		}
	case "substituted-peer", "reconnect-substitution", "ambient-key":
		if mode == "reconnect-substitution" {
			try()
			want = 1
		}
		substitute := custodyKey(t)
		if mode == "ambient-key" {
			custodyOK(t, os.Mkdir(filepath.Join(r.home, ".ssh"), 0700))
			custodyOK(
				t,
				os.WriteFile(filepath.Join(r.home, ".ssh/known_hosts"), []byte("worker "+substitute+"\n"), 0600),
			)
		}
		custodyOK(t, os.WriteFile(filepath.Join(r.home, "peer"), []byte(substitute+"\n"), 0600))
	case "changed-device":
		r.live["vulkan"] = strings.ReplaceAll(serviceGPU, serviceDevice, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	case "changed-boot":
		r.live["boot"] = "next"
	case "changed-runtime":
		r.reader.Runtime = func(context.Context) (fleet.ExecutionPins, error) { return fleet.ExecutionPins{}, nil }
	case "expired-provider":
		r.observation.Provider.Freshness.ValidUntil = r.Now()
	}
	try()
	denied := 1
	if mode == "changed-provider-mid-session" || mode == "authenticated" || mode == "restart" ||
		mode == "busy-through-collection" {
		denied = 0
	}
	if handoffs != want || refusals != denied {
		t.Fatalf("handoffs=%d refusals=%d error=%v", handoffs, refusals, err)
	}
	data, readErr := os.ReadFile(filepath.Join(r.home, "transfers"))
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	transfers := strings.Count(string(data), "helper\n")
	if transfers != want || r.reads.Load() < int32(want*2) {
		t.Fatalf("unexpected transfers=%d reads=%d", transfers, r.reads.Load())
	}
	t.Logf(
		"origin=%s launcher pin handoffs=%d refusals=%d helper transfers=%d transfers before authorization=%d signed reads=%d",
		origin,
		handoffs,
		refusals,
		transfers,
		transfers-handoffs,
		r.reads.Load(),
	)
}

func (r *custodyRig) Load(_ context.Context, k fleettransport.Key) (fleettransport.Intent, uint64, error) {
	if k.RequestID != "request" || k.AttemptID != "attempt" {
		return fleettransport.Intent{}, 0, errors.New("foreign request")
	}
	return r.intent, 1, nil
}
func (r *custodyRig) ReadFleetHistory(context.Context, string) (fleet.History, error) {
	return r.history, nil
}

func (r *custodyRig) journal(t *testing.T) {
	t.Helper()
	b := r.binding
	w := b.Worker
	p := r.deployment.Pins
	hash := p.Helper.Sha256
	pins := &fv.FleetPins{
		CodeRevision:       &fv.FleetRevision{Commit: "code"},
		DeclarationVersion: fleet.Version,
		Source:             fv.FleetSource_FLEET_SOURCE_PROJECT,
		Policy:             p.Policy,
		Runner:             p.Runner,
		Capabilities:       p.Capabilities,
		ToolEntry:          "tool",
		LockSha256:         hash,
	}
	g := fleettransport.Grant{
		Request: &fv.FleetRequest{RequestId: "request", Origin: b.Origin, Argv: []string{"check"}, Pins: pins},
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
				Lease: &fv.FleetLease{
					Machine:       w.Machine,
					RulingId:      "ruling",
					GrantId:       "grant",
					HolderId:      "holder",
					ExclusiveHost: true,
				},
			},
		},
		Attempt: &fv.FleetRecord{
			RecordId: "attempt",
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{Machine: w.Machine, LeaseId: "lease", GrantId: "grant", HolderId: "holder"},
			},
		},
	}
	r.history = fleet.History{Request: g.Request, Records: []*fv.FleetRecord{g.Board, g.Ruling, g.Lease, g.Attempt}}
	for _, rec := range r.history.Records {
		rec.RequestId = "request"
	}
	custodyOK(t, r.history.ValidateLinks())
	manifest := &wire.Manifest{
		Pins:                pins,
		Origin:              b.Origin,
		Argv:                g.Request.Argv,
		Tree:                ".",
		InstalledTreeSha256: hash,
		Tool:                &wire.Tool{ClosureSha256: hash, Cache: wire.Cache_CACHE_ATTEMPT},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(0),
			Files:    wire.Delivery_DELIVERY_DENY,
			Dumps:    wire.Delivery_DELIVERY_DENY,
		},
	}
	digest, err := fleettransport.ManifestSHA256(manifest)
	custodyOK(t, err)
	b.Fence.ManifestSha256 = digest
	r.intent = fleettransport.Intent{
		Grant: g,
		Route: b.Route,
		Plan:  fleettransport.Plan{Fence: b.Fence, Manifest: manifest},
	}
	r.signer, err = fleettransport.NewSpotSigner(b)
	custodyOK(t, err)
	r.binding = r.signer.Binding()
	reach := fleet.Reach{Origin: b.Origin, Destination: w.Machine, Route: b.Route}
	fresh := fleet.Freshness{Authenticated: true, ObservedAt: r.Now(), ValidUntil: r.Now().Add(time.Minute)}
	obs := fleet.Observation{Host: w.Name, Machine: w.Machine, BootID: w.BootID, Mapping: w.Mapping, Freshness: fresh}
	origin := fleet.Authority{Name: b.Origin.MachineId, Machine: b.Origin, OriginPC: true}
	inv := fleet.Inventory{
		Routes: []fleet.Reach{reach},
		Hosts:  []fleet.Authority{origin, w},
		Facts:  fleet.Facts{Origin: fleet.Observation{Host: origin.Name, Machine: b.Origin, Freshness: fresh}},
	}
	outputs := fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	profile := fleet.Profile{
		Tree:     ".",
		Locality: fleet.LocalityPortable,
		Routes:   []fleet.Route{b.Route},
		Outputs:  outputs,
	}
	r.access = fleettransport.Access{
		Endpoint: fleettransport.Endpoint{
			Worker:      w,
			Reach:       reach,
			Observation: obs,
			SSHHost:     b.Host,
			Helper:      p.Helper,
		},
		Candidate: fleet.Candidate{
			Origin:      b.Origin,
			Destination: w.Machine,
			Route:       b.Route,
			Inventory:   inv,
			Profile:     profile,
		},
		Policy: fleettransport.Policy{
			AllowSource: func(context.Context, fleettransport.Material) error { return errors.New("no material authorized") },
			Outputs:     outputs,
			Tool: fleettransport.ToolConfig{
				Project:       "fixture",
				TrustDomain:   "private",
				Entry:         "tool",
				Runner:        p.Runner,
				LockSHA256:    hash,
				ClosureSHA256: hash,
			},
		},
	}
	r.controller = fleettransport.NewController(
		fleettransport.ControllerConfig{
			Hooks:     fleettransport.Hooks{Clock: r},
			Journal:   r,
			Authority: r,
			Binder:    fleet.LocalBinder{},
			Checker:   fleet.Constraints{},
			State:     r,
			Links:     r,
			Returns:   r,
		},
	)
}

func (r *custodyRig) markers(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(r.home, ".local/state/orrery/fleet-owner/busy-*"))
	custodyOK(t, err)
	return paths
}

func (r *custodyRig) checkBusy(t *testing.T) {
	t.Helper()
	paths := r.markers(t)
	if len(paths) != 1 {
		t.Fatalf("busy markers %v", paths)
	}
	f, err := os.OpenFile(paths[0], os.O_RDWR|unix.O_NONBLOCK, 0)
	custodyOK(t, err)
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	custodyOK(t, f.Close())
	if !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatal("busy marker unlocked")
	}
}

func (r *custodyRig) retire(t *testing.T) {
	t.Helper()
	for _, path := range r.markers(t) {
		f, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0)
		custodyOK(t, err)
		_, err = f.WriteString("stop\n")
		custodyOK(t, errors.Join(err, f.Close()))
	}
}

type alterReply struct {
	net.Conn
	alter func([]byte) []byte
}

func (a alterReply) Write(p []byte) (int, error) {
	data := a.alter(p)
	n, err := a.Conn.Write(data)
	if n == len(data) {
		return len(p), err
	}
	return n, err
}

func TestProvisionalLaunchPin(t *testing.T) {
	state, root := privateRoot(t), privateRoot(t)
	key := custodyKey(t)
	const operation = "launch-provisional"
	dir := filepath.Join(state, "operations", operation)
	custodyOK(t, os.MkdirAll(dir, 0700))
	// The launch is ready, but no machine has been measured: the record has
	// no machine, incarnation or boot.
	record := fmt.Sprintf(
		`{"operation":%q,"action":"launch","events":[{"phase":"launched","region":"west","name":"worker-p","instance":"i-p"},{"phase":"ready","region":"west","name":"worker-p","instance":"i-p"}]}`,
		operation,
	)
	custodyOK(t, os.WriteFile(filepath.Join(dir, "record"), []byte(record), 0600))
	custodyOK(t, os.WriteFile(filepath.Join(state, "known_hosts"), []byte("worker-p "+key+"\n"), 0600))
	id := fleetinstall.PremeasureIdentity{
		Slot: "slot", Class: "spot", Launcher: "launcher", JournalRevision: 1, Generation: 1,
		LaunchOperation: operation, Region: "west", Instance: "i-p", Name: "worker-p",
	}
	target := fleet.CapacityIdentity{
		LaunchID:   operation,
		Generation: 1,
		Name:       "worker-p",
		ProviderID: "i-p",
		Region:     "west",
	}

	bound, err := fleetinstall.ProvisionalLaunchPin(state, root, id)
	custodyOK(t, err)
	if bound.Pin.Key != key || bound.Pin.Operation != operation || bound.Identity != id {
		t.Fatalf("provisional binding = %+v", bound)
	}
	stored, err := fleetinstall.LoadProvisional(root, id)
	custodyOK(t, err)
	if stored != bound {
		t.Fatalf("restart read %+v, want %+v", stored, bound)
	}
	if !bound.Agrees(bound.Pin, target) {
		t.Fatal("finalization refused the agreed identity and pin")
	}
	changed := bound.Pin
	changed.Key = custodyKey(t)
	if bound.Agrees(changed, target) {
		t.Fatal("finalization accepted a different key")
	}

	// A replacement key for the same operation is a conflicting reuse.
	custodyOK(t, os.WriteFile(filepath.Join(state, "known_hosts"), []byte("worker-p "+custodyKey(t)+"\n"), 0600))
	if _, err := fleetinstall.ProvisionalLaunchPin(state, root, id); err == nil {
		t.Fatal("reused a provisional binding with a changed key")
	}
	custodyOK(t, os.WriteFile(filepath.Join(state, "known_hosts"), []byte("worker-p "+key+"\n"), 0600))

	// Another instance over the same operation is refused on restart.
	other := id
	other.Instance = "i-other"
	if _, err := fleetinstall.LoadProvisional(root, other); err == nil {
		t.Fatal("loaded a provisional binding for another instance")
	}

	// A torn record is refused on restart rather than rebuilt.
	entries, err := os.ReadDir(root)
	custodyOK(t, err)
	if len(entries) != 1 {
		t.Fatalf("provisional records = %d, want 1", len(entries))
	}
	custodyOK(t, os.WriteFile(filepath.Join(root, entries[0].Name()), []byte(`{"Identity":`), 0600))
	if _, err := fleetinstall.LoadProvisional(root, id); err == nil {
		t.Fatal("loaded a torn provisional record")
	}
}

// TestPremeasureReadBindsOneHostAndKey checks the equipment reader's own limits,
// before the origin enforces its probe list: one login naming the identity, the
// bound key, and only the installation probe.
func TestPremeasureReadBindsOneHostAndKey(t *testing.T) {
	state, root := privateRoot(t), privateRoot(t)
	key := custodyKey(t)
	const operation = "launch-read"
	dir := filepath.Join(state, "operations", operation)
	custodyOK(t, os.MkdirAll(dir, 0700))
	record := fmt.Sprintf(
		`{"operation":%q,"action":"launch","events":[{"phase":"launched","region":"west","name":"worker-r","instance":"i-r"},{"phase":"ready","region":"west","name":"worker-r","instance":"i-r"}]}`,
		operation,
	)
	custodyOK(t, os.WriteFile(filepath.Join(dir, "record"), []byte(record), 0600))
	custodyOK(t, os.WriteFile(filepath.Join(state, "known_hosts"), []byte("worker-r "+key+"\n"), 0600))
	id := fleetinstall.PremeasureIdentity{
		Slot: "slot", Class: "spot", Launcher: "launcher", JournalRevision: 1, Generation: 1,
		LaunchOperation: operation, Region: "west", Instance: "i-r", Name: "worker-r",
	}
	bound, err := fleetinstall.ProvisionalLaunchPin(state, root, id)
	custodyOK(t, err)
	originRoot := filepath.Join(t.TempDir(), "origin-keys")

	var opened []fleettransport.SSHRequest
	open := func(_ context.Context, req fleettransport.SSHRequest) (io.ReadWriteCloser, error) {
		opened = append(opened, req)
		return nil, errors.New("exchange closed in this test")
	}
	if _, err := fleetinstall.PremeasureRead(originRoot, "ec2-user@other-spot", bound, open); err == nil {
		t.Fatal("reader accepted a login naming another host")
	}
	if _, err := fleetinstall.PremeasureRead(originRoot, "ec2-user@worker-r", bound, nil); err == nil {
		t.Fatal("reader accepted no exchange")
	}
	read, err := fleetinstall.PremeasureRead(originRoot, "ec2-user@worker-r", bound, open)
	custodyOK(t, err)

	probe, ok := fleetinventory.FixedProbe("installation")
	if !ok {
		t.Fatal("no fixed installation probe")
	}
	other, _ := fleetinventory.FixedProbe("inventory")
	if _, err := read(context.Background(), other); err == nil || len(opened) != 0 {
		t.Fatalf("reader forwarded a non-installation probe: err=%v opened=%d", err, len(opened))
	}
	if _, err := read(context.Background(), probe); err == nil {
		t.Fatal("exchange error was not reported")
	}
	want := fleettransport.SSHRequest{
		Host: "ec2-user@worker-r", Key: key, Command: fleettransport.ProbeCommand(probe),
	}
	if len(opened) != 1 || opened[0] != want {
		t.Fatalf("exchange requests = %+v, want %+v", opened, want)
	}
}

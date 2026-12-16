package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

const (
	premeasureLogin   = "ec2-user@lab-spot"
	premeasureMachine = "0123456789abcdef0123456789abcdef"
	premeasureBoot    = "6f1d2c3b-4a5e-4f60-8172-93a4b5c6d7e8"
)

var errPremeasureRefused = errors.New("fake origin refused")

// privateTempDir is a temporary directory the pin store accepts: no group or
// other permission bits. t.TempDir does not guarantee that mode everywhere.
func privateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// premeasureKey is a real authorized key, so the launcher's known_hosts line parses.
func premeasureKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// writeLaunch writes the local launcher state for one ready launch: the record
// and the known_hosts line for the identity's name.
func writeLaunch(t *testing.T, state string, id fleetinstall.PremeasureIdentity, key string) {
	t.Helper()
	dir := filepath.Join(state, "operations", id.LaunchOperation)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	record := fmt.Sprintf(
		`{"operation":%q,"action":"launch","events":[`+
			`{"phase":"launched","region":%q,"name":%q,"instance":%q},`+
			`{"phase":"ready","region":%q,"name":%q,"instance":%q}]}`,
		id.LaunchOperation,
		id.Region, id.Name, id.Instance,
		id.Region, id.Name, id.Instance,
	)
	if err := os.WriteFile(filepath.Join(dir, "record"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "known_hosts"), []byte(id.Name+" "+key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

// premeasureReply is the one line the fixed installation probe prints.
func premeasureReply(machine, boot string) string {
	return fmt.Sprintf(`{"machine":%q,"boot":%q,"observed":1,"sample":"s"}`+"\n", machine, boot)
}

// premeasureInstallCommand is the literal command the origin admits for equipment reads.
func premeasureInstallCommand(t *testing.T) string {
	t.Helper()
	call, ok := fleetinventory.FixedProbe("installation")
	if !ok {
		t.Fatal("no fixed installation probe")
	}
	return fleettransport.ProbeCommand(call)
}

// fakeOrigin is the authorized equipment-only exchange. Each opened request
// receives reply, framed as the origin frames a unary probe reply.
type fakeOrigin struct {
	reply    string
	fail     error
	requests []fleettransport.SSHRequest
}

func (o *fakeOrigin) open(_ context.Context, req fleettransport.SSHRequest) (io.ReadWriteCloser, error) {
	o.requests = append(o.requests, req)
	if o.fail != nil {
		return nil, o.fail
	}
	var framed bytes.Buffer
	w := httputil.NewChunkedWriter(&framed)
	if _, err := w.Write([]byte(o.reply)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return framedStream{Reader: &framed}, nil
}

// framedStream reads the origin's framed reply. The probe sends no input, so
// its writes are the empty terminating chunk and are discarded.
type framedStream struct{ io.Reader }

func (framedStream) Write(p []byte) (int, error) { return len(p), nil }
func (framedStream) Close() error                { return nil }

// premeasureFixture wires the production Pin and Origin seams into the cold
// fixture's journal, freshness and clock. The launcher state is a real local
// record, and only the origin exchange is fake.
type premeasureFixture struct {
	*coldFixture
	state      string
	root       string
	originRoot string
	key        string
	origin     *fakeOrigin
}

func newPremeasureFixture(t *testing.T) *premeasureFixture {
	t.Helper()
	want := coldWant()
	cf := newColdFixture(want)
	key := premeasureKey(t)
	state := t.TempDir()
	writeLaunch(t, state, want, key)
	return &premeasureFixture{
		coldFixture: cf,
		state:       state,
		root:        privateTempDir(t),
		originRoot:  privateTempDir(t),
		key:         key,
		origin:      &fakeOrigin{reply: premeasureReply(premeasureMachine, premeasureBoot)},
	}
}

// seams returns the cold fixture's journal, freshness and clock with the
// production Pin and Origin seams in place of the fixture's stubs.
func (f *premeasureFixture) seams() coldSeams {
	seams := f.coldFixture.seams()
	seams.Pin = premeasurePin(f.state, f.root)
	seams.Origin = premeasureOrigin(f.origin.open, premeasureLogin, f.originRoot)
	return seams
}

func (f *premeasureFixture) ports(t *testing.T) coldPorts {
	t.Helper()
	ports, err := newColdPorts(f.seams(), f.handoff())
	if err != nil {
		t.Fatal(err)
	}
	return ports
}

func TestFleetR9_EquipmentOnly(t *testing.T) {
	want := coldWant()

	t.Run("reads-only-the-pin-and-the-fixed-origin-probe", func(t *testing.T) {
		f := newPremeasureFixture(t)
		reading, err := f.ports(t).Measure(context.Background(), want)
		if err != nil {
			t.Fatalf("Measure: %v", err)
		}
		if reading.Disposition != coldUsable {
			t.Fatalf("disposition = %v, want coldUsable", reading.Disposition)
		}
		if got := reading.Observation.Pin.Key; got != f.key {
			t.Fatalf("observation pin key = %q, want the launcher's key", got)
		}
		if got := reading.Observation.Machine; got != premeasureMachine {
			t.Fatalf("machine = %q, want %q", got, premeasureMachine)
		}
		if got := reading.Observation.KernelBoot; got != premeasureBoot {
			t.Fatalf("kernel boot = %q", got)
		}
		if got := reading.Observation.Incarnation; got != "us-east-1/i-0abc" {
			t.Fatalf("incarnation = %q", got)
		}
		if len(f.origin.requests) != 1 {
			t.Fatalf("origin requests = %d, want exactly the fixed probe", len(f.origin.requests))
		}
		req := f.origin.requests[0]
		if req.Command != premeasureInstallCommand(t) || req.Host != premeasureLogin || req.Key != f.key ||
			req.Session != "" {
			t.Fatalf("origin request = %+v, want the fixed installation probe on the pinned key", req)
		}
	})

	t.Run("delivers-only-after-settlement", func(t *testing.T) {
		f := newPremeasureFixture(t)
		ports := f.ports(t)
		reading, err := ports.Measure(context.Background(), want)
		if err != nil {
			t.Fatalf("Measure: %v", err)
		}
		if err := ports.Deliver(context.Background(), reading); err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		if !slices.Equal(f.events, []string{"stage", "settle", "notify"}) {
			t.Fatalf("events = %v, want stage, settle, notify", f.events)
		}
	})

	t.Run("pending-slot-makes-no-remote-read", func(t *testing.T) {
		f := newPremeasureFixture(t)
		f.head.Hold = coldPending
		reading, err := f.ports(t).Measure(context.Background(), want)
		if err != nil || reading.Disposition != coldProtected {
			t.Fatalf("Measure = %+v, %v; want coldProtected and no error", reading, err)
		}
		if len(f.origin.requests) != 0 {
			t.Fatalf("origin requests = %v, want none", f.origin.requests)
		}
	})

	t.Run("launch-record-for-another-target-is-refused", func(t *testing.T) {
		f := newPremeasureFixture(t)
		other := want
		other.Name = "other-spot"
		writeLaunch(t, f.state, other, f.key)
		if _, err := f.ports(t).Measure(context.Background(), want); err == nil {
			t.Fatal("Measure succeeded with a ready record for another name")
		}
		if len(f.origin.requests) != 0 {
			t.Fatalf("origin probed after a refused pin: %v", f.origin.requests)
		}
	})

	t.Run("launcher-key-for-another-host-is-refused", func(t *testing.T) {
		f := newPremeasureFixture(t)
		other := premeasureKey(t)
		if err := os.WriteFile(
			filepath.Join(f.state, "known_hosts"),
			[]byte("other-spot "+other+"\n"),
			0600,
		); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ports(t).Measure(context.Background(), want); err == nil {
			t.Fatal("Measure succeeded without a key for the identity's name")
		}
		if len(f.origin.requests) != 0 {
			t.Fatalf("origin probed without a pin: %v", f.origin.requests)
		}
	})

	t.Run("absent-launch-record-is-refused-before-origin", func(t *testing.T) {
		f := newPremeasureFixture(t)
		if err := os.RemoveAll(filepath.Join(f.state, "operations")); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ports(t).Measure(context.Background(), want); err == nil {
			t.Fatal("Measure succeeded without a ready launch record")
		}
		if len(f.origin.requests) != 0 {
			t.Fatalf("origin probed without a pin: %v", f.origin.requests)
		}
	})

	t.Run("login-for-another-name-is-refused-before-origin", func(t *testing.T) {
		f := newPremeasureFixture(t)
		seams := f.seams()
		seams.Origin = premeasureOrigin(f.origin.open, "ec2-user@other-spot", f.originRoot)
		ports, err := newColdPorts(seams, f.handoff())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ports.Measure(context.Background(), want); err == nil {
			t.Fatal("Measure succeeded for a login naming another host")
		}
		if len(f.origin.requests) != 0 {
			t.Fatalf("origin probed through another login: %v", f.origin.requests)
		}
	})

	malformed := map[string]string{
		"not-json":              "not json\n",
		"uppercase-machine-id":  premeasureReply(strings.ToUpper(premeasureMachine), premeasureBoot),
		"short-machine-id":      premeasureReply("0123456789abcdef", premeasureBoot),
		"boot-id-not-a-uuid":    premeasureReply(premeasureMachine, "boot-1"),
		"reply-with-extra-line": premeasureReply(premeasureMachine, premeasureBoot) + "extra\n",
		"reply-without-boot":    fmt.Sprintf(`{"machine":%q}`+"\n", premeasureMachine),
	}
	for name, reply := range malformed {
		t.Run("origin-"+name+"-is-refused", func(t *testing.T) {
			f := newPremeasureFixture(t)
			f.origin.reply = reply
			reading, err := f.ports(t).Measure(context.Background(), want)
			if err == nil || reading.Disposition == coldUsable {
				t.Fatalf("Measure = %+v, %v; want refusal", reading, err)
			}
		})
	}

	t.Run("origin-failure-is-refused", func(t *testing.T) {
		f := newPremeasureFixture(t)
		f.origin.fail = errPremeasureRefused
		if _, err := f.ports(t).Measure(context.Background(), want); err == nil {
			t.Fatal("Measure succeeded when the origin refused the probe")
		}
	})

	t.Run("origin-probe-refuses-an-unbound-pin", func(t *testing.T) {
		calls := 0
		read := func(context.Context, hostexec.CommandCall) ([]byte, error) {
			calls++
			return []byte(premeasureReply(premeasureMachine, premeasureBoot)), nil
		}
		unbound := fleetinstall.LaunchPin{
			Operation: want.LaunchOperation, Region: want.Region, Instance: "i-0def", Name: want.Name,
			Key: premeasureKey(t),
		}
		if _, err := fleetinstall.ProbePremeasureOrigin(context.Background(), read, want, unbound); err == nil {
			t.Fatal("probe ran with a pin bound to another instance")
		}
		if calls != 0 {
			t.Fatalf("origin probed with an unbound pin: %d calls", calls)
		}
	})
}

// TestFleetR9_PremeasureOrigins covers the approved origins and reconnect. A
// launch state directory is the launcher's local record. Two states holding the
// same ready record must yield the same pin through the same seam. The
// service-reach launcher route needs a machine-less launcher query and is not
// wired here.
func TestFleetR9_PremeasureOrigins(t *testing.T) {
	want := coldWant()

	t.Run("two-launch-states-yield-the-same-pin", func(t *testing.T) {
		key := premeasureKey(t)
		pins := make([]fleetinstall.LaunchPin, 0, 2)
		for range 2 {
			f := newPremeasureFixture(t)
			writeLaunch(t, f.state, want, key)
			seams := f.seams()
			seams.Pin = premeasurePin(f.state, f.root)
			ports, err := newColdPorts(seams, f.handoff())
			if err != nil {
				t.Fatal(err)
			}
			reading, err := ports.Measure(context.Background(), want)
			if err != nil || reading.Disposition != coldUsable {
				t.Fatalf("Measure = %+v, %v; want usable", reading, err)
			}
			pins = append(pins, reading.Observation.Pin)
		}
		if pins[0] != pins[1] || pins[0].Key != key {
			t.Fatalf("pins = %+v, want the same pin with the launcher's key", pins)
		}
	})

	t.Run("reconnect-with-the-same-key-rereads-and-rebinds", func(t *testing.T) {
		f := newPremeasureFixture(t)
		ports := f.ports(t)
		first, err := ports.Measure(context.Background(), want)
		if err != nil || first.Disposition != coldUsable {
			t.Fatalf("first Measure = %+v, %v", first, err)
		}
		second, err := ports.Measure(context.Background(), want)
		if err != nil || second.Disposition != coldUsable || second.Observation.Pin.Key != f.key {
			t.Fatalf("reconnect Measure = %+v, %v; want the same key re-bound", second, err)
		}
		if len(f.origin.requests) != 2 {
			t.Fatalf("origin requests = %d, want one probe per measurement", len(f.origin.requests))
		}
	})

	t.Run("reconnect-refuses-a-rotated-launcher-key", func(t *testing.T) {
		f := newPremeasureFixture(t)
		ports := f.ports(t)
		if first, err := ports.Measure(context.Background(), want); err != nil || first.Disposition != coldUsable {
			t.Fatalf("first Measure = %+v, %v", first, err)
		}
		// A reconnect must not accept a rotated key: the provisional binding names the first one.
		rotated := premeasureKey(t)
		if err := os.WriteFile(
			filepath.Join(f.state, "known_hosts"),
			[]byte(want.Name+" "+rotated+"\n"),
			0600,
		); err != nil {
			t.Fatal(err)
		}
		reading, err := ports.Measure(context.Background(), want)
		if err == nil || reading.Disposition == coldUsable {
			t.Fatalf("reconnect Measure = %+v, %v; want a rotated key refused", reading, err)
		}
		if len(f.origin.requests) != 1 {
			t.Fatalf("origin requests = %d, want no probe with the rotated key", len(f.origin.requests))
		}
	})

	t.Run("journal-head-naming-another-instance-is-refused-before-remote-reads", func(t *testing.T) {
		f := newPremeasureFixture(t)
		ports := f.ports(t)
		f.head.Identity.Instance = "i-0def"
		if _, err := ports.Measure(context.Background(), want); err == nil {
			t.Fatal("Measure succeeded after the journal named another provider instance")
		}
		if len(f.origin.requests) != 0 {
			t.Fatal("remote reads happened for an identity the journal no longer names")
		}
	})
}

// premeasureLauncherHost is the launcher's authenticated host. Its only command
// is the strict premeasurement query, served from the launcher state under xdg.
type premeasureLauncherHost struct {
	hostexec.Host
	xdg   string
	calls int
}

func (l *premeasureLauncherHost) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	l.calls++
	if len(call.Argv) != 4 || !slices.Equal(call.Argv[:3], []string{"orrery", "fleet", "launcher-premeasure-pin"}) {
		return nil, errPremeasureRefused
	}
	var reply bytes.Buffer
	err := fleetinstall.ServeLauncherPremeasurePin(func(k string) string {
		if k == "XDG_STATE_HOME" {
			return l.xdg
		}
		return ""
	}, call.Argv[3], &reply)
	return reply.Bytes(), err
}

// opaqueHost stands for an authorized origin's host. Its identity is all the
// measurement needs, so it never runs a command.
type opaqueHost struct{ hostexec.Host }

// newLaunchedLauncher writes one ready launch under the launcher's ec2-fleet
// state and returns the launcher host that serves its premeasurement query.
func newLaunchedLauncher(t *testing.T, id fleetinstall.PremeasureIdentity, key string) *premeasureLauncherHost {
	t.Helper()
	xdg := privateTempDir(t)
	ec2 := filepath.Join(xdg, "ec2-fleet")
	if err := os.MkdirAll(ec2, 0700); err != nil {
		t.Fatal(err)
	}
	writeLaunch(t, ec2, id, key)
	return &premeasureLauncherHost{xdg: xdg}
}

// The guest is named by the request but never authenticates. An authorized
// origin opens the exchange, and the origin must first prove its own identity.
func TestGuestMeasureAuthenticatesTheOriginNotTheGuest(t *testing.T) {
	want := coldWant()
	key := premeasureKey(t)
	launcher := newLaunchedLauncher(t, want, key)
	stateDir, root := privateTempDir(t), privateTempDir(t)
	origin := fleet.Authority{Name: "origin-a", OriginPC: true}
	originHost := &opaqueHost{}
	fake := &fakeOrigin{reply: premeasureReply(premeasureMachine, premeasureBoot)}
	var hostsSeen []hostexec.Host
	var names []string
	var requests []fleettransport.SSHRequest
	open := func(
		ctx context.Context,
		host hostexec.Host,
		authority fleet.Authority,
		dir string,
		req fleettransport.SSHRequest,
	) (io.ReadWriteCloser, error) {
		if dir != stateDir {
			t.Fatalf("origin exchange ran in %q, want %q", dir, stateDir)
		}
		hostsSeen = append(hostsSeen, host)
		names = append(names, authority.Name)
		requests = append(requests, req)
		return fake.open(ctx, req)
	}
	trusted := true
	authenticate := func(context.Context, hostexec.Host, fleet.Authority) bool { return trusted }
	witness := &coldWitness{first: map[fleetinstall.PremeasureIdentity]coldWitnessed{}}
	measure := guestMeasure(
		launcher,
		stateDir,
		"ec2-user@{name}",
		root,
		origin,
		originHost,
		authenticate,
		open,
		witness,
	)

	got, err := measure(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	wantOrigin := coldOrigin{
		Machine:     premeasureMachine,
		KernelBoot:  premeasureBoot,
		Incarnation: want.Region + "/" + want.Instance,
	}
	if got != wantOrigin {
		t.Fatalf("measured %+v, want %+v", got, wantOrigin)
	}
	if len(requests) != 1 || hostsSeen[0] != originHost || names[0] != "origin-a" {
		t.Fatalf("exchange opened via %v for %v, want the origin's host only", names, hostsSeen)
	}
	if requests[0].Host != "ec2-user@lab-spot" || requests[0].Key != key {
		t.Fatalf("exchange request = %+v, want the guest login and the pinned key", requests[0])
	}

	// An origin that cannot prove its machine opens nothing, even with a valid pin.
	trusted = false
	if _, err := measure(t.Context(), want); err == nil || len(requests) != 1 {
		t.Fatalf("unauthenticated origin measured: err=%v exchanges=%d", err, len(requests))
	}
	trusted = true

	// A pin query for another launch is refused before any exchange opens.
	other := want
	other.LaunchOperation = "launch-other"
	if _, err := measure(t.Context(), other); err == nil || len(requests) != 1 {
		t.Fatalf("launch without a ready record measured: err=%v exchanges=%d", err, len(requests))
	}

	// An origin exchange failure holds the reading.
	fake.fail = errPremeasureRefused
	if _, err := measure(t.Context(), want); err == nil {
		t.Fatal("failed origin exchange produced a reading")
	}
	fake.fail = nil

	// A reconnect that reports another boot for the same guest contradicts the
	// first reading, and the guest stays refused for this process.
	fake.reply = premeasureReply(premeasureMachine, "11111111-2222-4333-8444-555555555555")
	if _, err := measure(t.Context(), want); err == nil {
		t.Fatal("changed boot was accepted")
	}
	fake.reply = premeasureReply(premeasureMachine, premeasureBoot)
	if _, err := measure(t.Context(), want); err == nil {
		t.Fatal("contradicted guest was measured again")
	}
}

// The production reach is built from the original state, before the connection
// narrows its hosts to the launcher. It needs a relay and an origin in reach
// whose host the original state holds.
func TestPremeasureReachNeedsRelayAndAuthorizedOrigin(t *testing.T) {
	class := hosts.Class{Name: "spot", Address: "ec2-user@{name}", Launcher: "launcher", Reach: []string{"origin-a"}}
	conn := &spotConnection{
		launcher:    &premeasureLauncherHost{},
		provider:    fleetinstall.Provider{Class: class},
		authorities: map[string]fleet.Authority{"origin-a": {Name: "origin-a", OriginPC: true}},
	}
	state := ControllerState{StateDir: privateTempDir(t), Hosts: hostexec.Map{"origin-a": &opaqueHost{}}}
	if conn.premeasure(state) != nil {
		t.Fatal("measurement reach without a relay")
	}
	state.Relay = &hostrelay.Relay{}
	reach := conn.premeasure(state)
	if reach == nil || reach.Measure == nil || reach.Workers == nil {
		t.Fatalf("measurement reach = %+v, want both seams with a relay and an origin", reach)
	}
	// The origin is resolved on use, so the seams exist and each measurement
	// refuses before any probe while the verified origin is not held.
	refused := func(name string, st ControllerState, c *spotConnection) {
		t.Helper()
		seams := c.premeasure(st)
		if seams == nil || seams.Measure == nil {
			t.Fatalf("%s: measurement seams missing, want refusal at use", name)
		}
		if _, err := seams.Measure(
			t.Context(),
			fleetinstall.PremeasureIdentity{},
		); !errors.Is(
			err,
			fleetinstall.ErrApprovalPeer,
		) {
			t.Fatalf("%s: measure = %v, want refusal before any probe", name, err)
		}
	}
	state.Hosts = hostexec.Map{}
	refused("origin host absent from the original state", state, conn)
	state.Hosts = hostexec.Map{"origin-a": &opaqueHost{}}
	conn.provider.Class.Reach = []string{"origin-b"}
	refused("origin outside the class's reach", state, conn)
}

// Only a caller that supplies both seams reaches the guest. Without them the
// reader keeps the journal's own binding, and that stays unmeasured.
func TestBindSpotReaderNeedsBothPremeasureSeams(t *testing.T) {
	class := hosts.Class{Name: "spot", Address: "ec2-user@{name}", Launcher: "launcher", Reach: []string{"origin-a"}}
	budget := 100.0
	authority := enginehost.CapacityAuthority{
		Slot:  "slot",
		Class: fleet.Class{Name: "spot", Launcher: "launcher", BudgetUSD: &budget},
	}
	guard := enginehost.CapacityGuard(func(context.Context, fleet.CapacityOperation, func() error) error { return nil })
	install := enginehost.FleetInstallation{Clock: clock.System{}, Hosts: hostexec.Map{"launcher": &opaqueHost{}}}
	build := func() capacityInputs {
		return capacityInputs{
			source:    &spotSource{Class: class, MaxAge: time.Minute},
			guard:     guard,
			authority: authority,
		}
	}
	measure := func(context.Context, fleetinstall.PremeasureIdentity) (coldOrigin, error) {
		return coldOrigin{}, errPremeasureRefused
	}
	workers := func(fleet.Authority) fleet.InventoryReader { return nil }

	inputs := build()
	bindSpotReader(&inputs, install, class, nil)
	reader, ok := inputs.facts.(*spotAuthority)
	if !ok || reader.measure != nil || reader.workers != nil {
		t.Fatalf("prepare-time reader = %+v, want no measurement", reader)
	}
	inputs = build()
	bindSpotReader(&inputs, install, class, &spotPremeasure{Measure: measure})
	if reader, ok = inputs.facts.(*spotAuthority); !ok || reader.measure != nil || reader.workers != nil {
		t.Fatal("reader measured with only the measurement seam")
	}
	inputs = build()
	bindSpotReader(&inputs, install, class, &spotPremeasure{Workers: workers})
	if reader, ok = inputs.facts.(*spotAuthority); !ok || reader.measure != nil || reader.workers != nil {
		t.Fatal("reader measured with only the inventory seam")
	}
	inputs = build()
	bindSpotReader(&inputs, install, class, &spotPremeasure{Measure: measure, Workers: workers})
	if reader, ok = inputs.facts.(*spotAuthority); !ok || reader.measure == nil || reader.workers == nil {
		t.Fatal("reader without both seams")
	}
}

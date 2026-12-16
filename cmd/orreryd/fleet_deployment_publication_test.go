package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"tailscale.com/client/tailscale/apitype"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

type publicationWho struct{ viewWho }

func (w *publicationWho) WhoIs(ctx context.Context, a string) (*apitype.WhoIsResponse, error) {
	resp, err := w.viewWho.WhoIs(ctx, a)
	if err == nil && resp.Node.StableID == "worker" {
		resp.Node.Name = "127.0.0.2"
	}
	return resp, err
}

type publicationHost struct {
	*productionOrigin
	home *inventorytest.Home
}

func (h publicationHost) Command(_ context.Context, c hostexec.CommandCall) ([]byte, error) {
	if c.Argv[len(c.Argv)-1] == "inventory" {
		return fmt.Appendf(
			nil,
			`{"machine":"lab","boot":"boot-lab","sample":"observed","observed":%d,"tools":{"nix":%q}}`,
			h.home.Now().UnixNano(),
			policyHash("nix"),
		), nil
	}
	if c.Argv[len(c.Argv)-1] != "installation" {
		return nil, fi.ErrApprovalAbsent
	}
	return fmt.Appendf(
		nil,
		`{"machine":"lab","boot":"boot-lab","sample":"service","observed":%d}`,
		h.home.Now().UnixNano(),
	), nil
}
func publicationProjects(t *testing.T, h *inventorytest.Home) (string, string, string, string) {
	t.Helper()
	create := func() (string, string, string) {
		f := policyFixture{repo: t.TempDir(), host: hostexec.NewLocal()}
		f.git(t, "init", "-q", "-b", "main")
		code := f.commit(t, "env.lock", "locked")
		released := f.commit(t, fleet.DeclarationPath, installedDeclaration)
		f.git(t, "update-ref", fleet.InstalledRef, released)
		return f.repo, code, released
	}
	repo, code, installed := create()
	later, _, newCode := create()
	file := filepath.Join(h.State, "orrery.db")
	policyDelivery(
		t,
		h.Store,
		file,
		store.FleetRelease{Contract: "unit", Change: "unit/print", Repository: repo, Commit: installed},
	)
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	exec := func(query string, args ...any) {
		if _, e := db.ExecContext(t.Context(), query, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("UPDATE epics SET host='desk',stored_base=? WHERE id='unit/print'", code)
	exec(
		`UPDATE delivery_plans SET body=json_insert(body,'$.changes[#]',json('{"id":"unit/later","authorizedVersion":1,"authorizedPlan":1,"specification":"{}"}')) WHERE contract='unit'`,
	)
	exec("INSERT INTO delivery_changes VALUES ('unit/later','unit',1,1,2,0,1,1)")
	exec(
		`INSERT INTO epics(id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed,host,stored_base) VALUES('unit/later',?,'','','','','','','','done',1,1,'desk',?)`,
		later,
		newCode,
	)
	for _, id := range []string{"unit/print", "unit/later"} {
		exec(
			`INSERT INTO epic_gates(epic,position,name,argv,limit_seconds,needs,agent,must,must_not) VALUES(?,1,'test','["run-test"]',1,'[]','','[]','[]')`,
			id,
		)
	}
	return repo, code, installed, later
}

func TestFleetR9_DeploymentPublication(t *testing.T) {
	ctx := t.Context()
	h := inventorytest.New(t)
	repo, code, installed, later := publicationProjects(t, h)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h.Files["hosts.toml"] = strings.ReplaceAll(h.Files["hosts.toml"], "lab.invalid", "127.0.0.2")
	check(os.WriteFile(filepath.Join(h.Config, "hosts.toml"), []byte(h.Files["hosts.toml"]), 0600))
	machines, err := hosts.Load(h.Getenv)
	check(err)
	runtime, commit := installedArtifacts(t)
	accepted, err := runtime.Release(ctx)
	check(err)
	running := accepted.Output
	exe := func() (string, error) { return filepath.Join(running, "bin/orreryd"), nil }
	release := func(call context.Context) (fi.RuntimeRelease, error) {
		return fi.ReleaseOutput(call, accepted.Output, commit)
	}
	root := filepath.Join(h.State, "fleet-authority")
	worker := publicationHost{&productionOrigin{Host: hostexec.NewLocal(), machine: "lab", boot: "boot-lab"}, h}
	hostMap := hostexec.Map{
		"lab": worker,
		"desk": &productionOrigin{
			Host:    hostexec.NewLocal(),
			machine: h.Origin.Binding.Machine.MachineId,
			boot:    h.Origin.Binding.BootID,
		},
		"control": &productionOrigin{Host: hostexec.NewLocal(), machine: "control", boot: "controller-boot"},
	}
	state := ControllerState{
		Machines: machines,
		FleetInstallation: enginehost.FleetInstallation{
			Store:      h.Store,
			Controller: "control",
			Clock:      heldClock{at: h.At},
			StateDir:   h.State,
			Getenv:     h.Getenv,
			Hosts:      hostMap,
		},
	}
	connections := ProductionConnections{
		Release: release,
		Channel: func(_ context.Context, name string) (fleetinventory.Channel, error) {
			if name == "desk" {
				return h.Origin, nil
			}
			return nil, fi.ErrApprovalAbsent
		},
	}
	const secret = "synthetic-service-secret"
	publications, eligible, refused := 0, 0, 0
	var previous ControllerServices
	var prior fi.DeploymentID
	var old []byte
	for iteration := range 4 {
		if iteration == 3 {
			origin := policyFixture{repo: repo, host: hostexec.NewLocal()}
			origin.git(t, "update-ref", "-d", fleet.InstalledRef, installed)
		}
		live, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		who := new(publicationWho)
		relay, listenErr := hostrelay.Listen(
			live,
			hostrelay.Config{
				WhoIs:   who,
				Secret:  secret,
				Address: "127.0.0.1:0",
				Hosts:   machines.Hosts,
				Handler: http.NotFoundHandler(),
			},
		)
		check(listenErr)
		state.Relay = relay
		who.address = relay.Addr().String()
		stopped := make(chan error, 1)
		go func() { stopped <- relay.Serve(live) }()
		t.Cleanup(func() { cancel(); check(<-stopped) })
		out, openErr := productionController(live, state, connections, exe)
		check(openErr)
		out = awaitControllerSettled(t, out)
		if len(out.Fixed) == 0 {
			t.Fatalf("settled snapshot lacks the verified peer: unavailable=%v", out.Unavailable)
		}
		id, readErr := fi.Published(root, "policy.json")
		check(readErr)
		if id.DescriptorSHA256 != accepted.DescriptorSHA256 || (id.Generation == prior.Generation) != (iteration == 1) {
			t.Fatal("mixed installation")
		}
		publications++
		deployment, got, readErr := out.deployment(ctx)
		check(readErr)
		if iteration == 3 {
			if out.Unavailable["project/"+repo] == nil || len(deployment.Projects) != 1 {
				t.Fatalf("project isolation: %v", out.Unavailable)
			}
			if _, missingErr := deployment.Project(h.Origin.Binding, repo); missingErr == nil {
				t.Fatal("missing shipment authorized")
			}
			refused++
			surviving, projectErr := deployment.Project(h.Origin.Binding, later)
			check(projectErr)
			_, selectErr := surviving.Select([]string{"run-test"})
			check(selectErr)
			t.Logf(
				"missing installed ref refused for original, later project independently authorized at %s",
				surviving.DeclarationSHA256,
			)
			continue
		}
		if got != commit || len(deployment.Projects) != 2 || code == installed {
			t.Fatalf("projects=%d unavailable=%v", len(deployment.Projects), out.Unavailable)
		}
		for _, path := range []string{repo, later} {
			project, projectErr := deployment.Project(h.Origin.Binding, path)
			check(projectErr)
			_, selectErr := project.Select([]string{"run-test"})
			check(selectErr)
			if (path == repo) != (project.Release.Commit == installed) {
				t.Fatal("wrong declaration provenance")
			}
		}
		fixed, ok := out.Fixed["lab"]
		if !ok {
			t.Fatalf("missing fixed service %v", out.Unavailable)
		}
		if _, e := fixed.Peer.Current(ctx); e == nil {
			t.Fatal("work before acknowledgement")
		}
		refused++
		local, pairErr := relay.InstallationPair(ctx, "control", "lab")
		check(pairErr)
		verified, verifyErr := runtime.Verify(ctx, commit)
		check(verifyErr)
		dep := fi.FixedEquipment("lab", "worker", accepted, verified.Pins)
		local.Observe = func(call context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
			machine, e := dep.EquipmentBinding(call, h.Now, worker.Command)
			return machine, dep.Expected.ServiceIdentity, accepted, e
		}
		work, caps, pinErr := deployment.Pins()
		check(pinErr)
		publish := func(_ context.Context, b fi.FixedBinding, c hostrelay.InstallCommit) error {
			d := c.Commitment
			if d.Deployment != id || !b.Matches(fixed.Peer.Binding) || !proto.Equal(d.WorkPolicy, work) ||
				!proto.Equal(d.Capabilities, caps) ||
				work.Sha256 == id.PolicySHA256 {
				return fi.ErrApprovalStale
			}
			return nil
		}
		check(
			hostrelay.InstallFixed(
				live,
				hostrelay.ForwardConfig{Address: who.address, Secret: secret},
				who,
				hostrelay.InstallWorker{InstallLocal: local, Publish: publish},
			),
		)
		binding, currentErr := fixed.Peer.Current(ctx)
		check(currentErr)
		measured, measureErr := fixed.Reader.Deployment("lab")
		check(measureErr)
		if !measured.Eligible || len(measured.Tools) != 1 || measured.Tools[0].SHA256 != policyHash("nix") ||
			!proto.Equal(measured.Pins.Policy, work) {
			t.Fatal("fixed measurement or equipment changed")
		}
		if !binding.Valid() || binding.Controller.Worker {
			t.Fatal("invalid roles")
		}
		eligible++
		t.Logf(
			"authenticated fixed eligible=%t older code=%s installed=%s later project verified, accepted=%s measured=%s protected=%s work=%s catalog=%s",
			binding.Valid(),
			code,
			installed,
			accepted.DescriptorSHA256,
			id.DescriptorSHA256,
			id.PolicySHA256,
			work.Sha256,
			caps.Sha256,
		)
		seal := filepath.Join(root, "generation.json")
		if iteration == 0 {
			prior = id
			continue
		}
		if iteration == 1 {
			old, readErr = os.ReadFile(seal)
			check(readErr)
			check(os.WriteFile(seal, []byte("pending\n"), 0600))
		} else {
			if _, e := previous.Runtime.Release(ctx); e == nil {
				t.Fatal("stale reader accepted")
			}
			refused++
			check(os.WriteFile(seal, old, 0600))
		}
		if _, e := fixed.Peer.Current(ctx); e == nil {
			t.Fatal("mixed or interrupted generation accepted")
		}
		refused++
		previous, prior = out, id
	}
	conflict := connections
	conflict.Deployment = func(context.Context) (fi.DeploymentID, error) {
		changed := prior
		changed.PolicySHA256 = policyHash("other")
		return changed, nil
	}
	if _, e := productionController(ctx, state, conflict, exe); e == nil {
		t.Fatal("contradictory deployment accepted")
	}
	refused++
	running = t.TempDir()
	if _, e := productionController(ctx, state, connections, exe); e == nil {
		t.Fatal("running substitution accepted")
	}
	refused++
	running = accepted.Output
	connections.Release = func(context.Context) (fi.RuntimeRelease, error) { return fi.RuntimeRelease{}, fi.ErrApprovalAbsent }
	if _, e := productionController(ctx, state, connections, exe); e == nil {
		t.Fatal("missing release accepted")
	}
	refused++
	for name, want := range h.Files {
		data, e := os.ReadFile(filepath.Join(h.Config, name))
		check(e)
		if string(data) != want {
			t.Fatal("configuration changed")
		}
	}
	t.Logf(
		"empty startup, restart, interrupted rotation recovery publications=%d eligible=%d refusals=%d (pre-binding, mixed, stale, contradictory authority, running substitution, missing authority) configuration unchanged",
		publications,
		eligible,
		refused,
	)
}

// TestFleetR9_VerifiedPeerRegisteredBeforeSilentWorker checks that a verified fixed peer completes its installation
// handshake as soon as its own answer is published, while another worker in the same pass never answers. The silent
// worker must not hold back the registration of the verified peer.
func TestFleetR9_VerifiedPeerRegisteredBeforeSilentWorker(t *testing.T) {
	ctx := t.Context()
	h := inventorytest.New(t)
	publicationProjects(t, h)
	h.Files["hosts.toml"] = strings.ReplaceAll(h.Files["hosts.toml"], "lab.invalid", "127.0.0.2") +
		"\n[[hosts]]\nname=\"quiet\"\naddress=\"127.0.0.3:7443\"\n"
	h.Files["classes.toml"] = strings.ReplaceAll(h.Files["classes.toml"], `hosts=["lab"]`, `hosts=["lab","quiet"]`)
	for _, name := range []string{"hosts.toml", "classes.toml"} {
		if err := os.WriteFile(filepath.Join(h.Config, name), []byte(h.Files[name]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	machines, err := hosts.Load(h.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	runtime, commit := installedArtifacts(t)
	accepted, err := runtime.Release(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exe := func() (string, error) { return filepath.Join(accepted.Output, "bin/orreryd"), nil }
	release := func(call context.Context) (fi.RuntimeRelease, error) {
		return fi.ReleaseOutput(call, accepted.Output, commit)
	}
	worker := publicationHost{&productionOrigin{Host: hostexec.NewLocal(), machine: "lab", boot: "boot-lab"}, h}
	state := ControllerState{
		Machines: machines,
		FleetInstallation: enginehost.FleetInstallation{
			Store:      h.Store,
			Controller: "control",
			Clock:      heldClock{at: h.At},
			StateDir:   h.State,
			Getenv:     h.Getenv,
			Hosts: hostexec.Map{
				"lab": worker,
				"quiet": &productionOrigin{
					Host: silentHost{
						Host:    hostexec.NewLocal(),
						entered: make(chan struct{}, 16),
						ended:   make(chan struct{}, 16),
					},
					machine: "quiet",
					boot:    "quiet-boot",
				},
				"desk": &productionOrigin{
					Host:    hostexec.NewLocal(),
					machine: h.Origin.Binding.Machine.MachineId,
					boot:    h.Origin.Binding.BootID,
				},
				"control": &productionOrigin{Host: hostexec.NewLocal(), machine: "control", boot: "controller-boot"},
			},
		},
	}
	connections := ProductionConnections{
		Release: release,
		Channel: func(_ context.Context, name string) (fleetinventory.Channel, error) {
			if name == "desk" {
				return h.Origin, nil
			}
			return nil, fi.ErrApprovalAbsent
		},
	}
	const secret = "synthetic-service-secret"
	live, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	who := new(publicationWho)
	relay, err := hostrelay.Listen(live, hostrelay.Config{
		WhoIs:   who,
		Secret:  secret,
		Address: "127.0.0.1:0",
		Hosts:   machines.Hosts,
		Handler: http.NotFoundHandler(),
	})
	if err != nil {
		t.Fatal(err)
	}
	state.Relay = relay
	who.address = relay.Addr().String()
	go func() { _ = relay.Serve(live) }()

	out, err := productionController(live, state, connections, exe)
	if err != nil {
		t.Fatal(err)
	}
	// The verified peer's publication arrives while quiet still never answers.
	for {
		current, changed := out.Watch()
		if _, ok := current.Fixed["lab"]; ok {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("verified peer was never published")
		}
	}
	local, err := relay.InstallationPair(ctx, "control", "lab")
	if err != nil {
		t.Fatal(err)
	}
	verified, err := runtime.Verify(ctx, commit)
	if err != nil {
		t.Fatal(err)
	}
	dep := fi.FixedEquipment("lab", "worker", accepted, verified.Pins)
	local.Observe = func(call context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		machine, e := dep.EquipmentBinding(call, h.Now, worker.Command)
		return machine, dep.Expected.ServiceIdentity, accepted, e
	}
	publish := func(context.Context, fi.FixedBinding, hostrelay.InstallCommit) error { return nil }
	if err := hostrelay.InstallFixed(
		ctx,
		hostrelay.ForwardConfig{Address: who.address, Secret: secret},
		who,
		hostrelay.InstallWorker{InstallLocal: local, Publish: publish},
	); err != nil {
		t.Fatalf("verified peer not registered while quiet was silent: %v", err)
	}
	// quiet's probe fails fast here (its installation pair is not found), so it does answer, and the initial round may
	// complete at any point after the verified peer is registered. Discovery may settle only once quiet's answer is in
	// the snapshot it settles on.
	select {
	case <-out.Settled():
		if _, answered := out.Current().Unavailable["fixed/quiet"]; !answered {
			t.Fatal("discovery settled before quiet answered")
		}
	default:
	}
}

// A blocked peer must not hold back another peer's valid answer, and the
// blocked peer's answer must still arrive once the caller cancels.
func TestFleetPeerDiscovery_ValidAnswerNotHeldByBlockedPeer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan string, 1)
	probe := func(ctx context.Context, host hosts.Host) peerDiscovery {
		if host.Name == "silent" {
			entered <- host.Name
			<-ctx.Done()
			return peerDiscovery{name: host.Name, err: ctx.Err()}
		}
		return peerDiscovery{name: host.Name}
	}
	answers := discoverPeers(ctx, []hosts.Host{{Name: "silent"}, {Name: "valid"}}, probe)

	var valid peerDiscovery
	select {
	case valid = <-answers:
	case <-time.After(10 * time.Second):
		t.Fatal("valid answer held by a blocked peer")
	}
	if valid.name != "valid" || valid.index != 1 || valid.err != nil {
		t.Fatalf("valid answer = %+v", valid)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked peer never entered its probe")
	}
	select {
	case early := <-answers:
		t.Fatalf("blocked peer answered before cancellation: %+v", early)
	default:
	}

	cancel()
	var blocked peerDiscovery
	select {
	case blocked = <-answers:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked peer ignored cancellation")
	}
	if blocked.name != "silent" || blocked.index != 0 || !errors.Is(blocked.err, context.Canceled) {
		t.Fatalf("blocked answer = %+v", blocked)
	}
	if _, open := <-answers; open {
		t.Fatal("discovery did not close after every probe finished")
	}
}

// Assembly follows target order even when a later target answers first.
func TestFleetPeerDiscovery_AssemblyFollowsTargetOrder(t *testing.T) {
	second := make(chan struct{})
	probe := func(_ context.Context, host hosts.Host) peerDiscovery {
		if host.Name == "first" {
			<-second
		} else {
			close(second)
		}
		return peerDiscovery{name: host.Name}
	}
	answers := collectPeers(t.Context(), []hosts.Host{{Name: "first"}, {Name: "second"}}, probe)
	for i, want := range []string{"first", "second"} {
		if answers[i].name != want || answers[i].index != i {
			t.Fatalf("answer %d = %+v, want %s in target order", i, answers[i], want)
		}
	}
}

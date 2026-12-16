package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/store"

	"golang.org/x/crypto/ssh"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

type connectionLauncher struct {
	*spotBoundary
	mu   sync.Mutex
	root string
	pins int
}

func (l *connectionLauncher) Command(ctx context.Context, c hostexec.CommandCall) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(c.Argv) == 4 && slices.Equal(c.Argv[:3], []string{"orrery", "fleet", "launcher-pin"}) {
		var reply bytes.Buffer
		err := fi.ServeLauncherPin(func(k string) string {
			if k == "XDG_STATE_HOME" {
				return l.root
			}
			return ""
		}, c.Argv[3], &reply)
		if err == nil {
			l.pins++
		}
		return reply.Bytes(), err
	}
	return l.spotBoundary.Command(ctx, c)
}

func TestFleetR9_SpotConnections(t *testing.T) {
	t.Parallel()
	t.Run("both-origins", func(t *testing.T) {
		t.Parallel()
		for _, name := range []string{"vermissian", "gnomon"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				state, l, target, key, _ := connectionBoundary(t, name)
				connectionWork(t, state, l, target, key, name)
			})
		}
	})
	t.Run("pin-sequence", func(t *testing.T) {
		t.Parallel()
		state, l, target, original, write := connectionBoundary(t, "vermissian")
		b := l.spotBoundary
		ctx := t.Context()
		classes, err := hosts.LoadClasses(state.Getenv, state.Machines)
		if err != nil {
			t.Fatal(err)
		}

		read := func() (fi.LaunchPin, error) {
			c, e := state.discoverSpot(ctx, classes)
			if e != nil {
				return fi.LaunchPin{}, e
			}
			return c.pin(ctx, target, target.Region)
		}
		t.Run("discovery", func(t *testing.T) {
			pin, e := read()
			if e != nil || pin.Key != original || pin.Operation != target.LaunchID || l.pins != 1 {
				t.Fatal(pin, e, l.pins)
			}
		})
		t.Run("foreign", func(t *testing.T) {
			old := b.report.Boxes
			b.report.Boxes = append(
				slices.Clone(old),
				spotBox{Name: "manual", State: "running", Region: target.Region, Instance: "foreign", Market: "spot"},
			)
			defer func() { b.report.Boxes = old }()
			before := l.pins
			if _, e := read(); e == nil || l.pins != before {
				t.Fatal("overlap reached pin service")
			}
		})
		t.Run("replacement", func(t *testing.T) {
			write()
			if _, e := read(); e == nil {
				t.Fatal("replaced pin accepted")
			}
		})
	})
}

func connectionBoundary(
	t *testing.T,
	name string,
) (ControllerState, *connectionLauncher, fleet.CapacityIdentity, string, func()) {
	t.Helper()
	b := newSpotBoundary(t)
	_, initial := b.startReader()
	target := applyBinding(b.spotTest, initial, fleet.CapacityLaunch).Snapshot.Target
	install := providerInstallation(b.spotTest)
	getenv := install.Getenv
	home := t.TempDir()
	install.StateDir = filepath.Join(home, "orrery")
	// The daemon's state directory exists before fleet publication writes its private installation.
	if err := os.MkdirAll(install.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	install.Getenv = func(k string) string {
		if k == "XDG_STATE_HOME" {
			return home
		}
		return getenv(k)
	}
	l := &connectionLauncher{spotBoundary: b, root: t.TempDir()}
	install.Controller = "control"
	install.Hosts = hostexec.Map{classesWiringHost: l}
	dir := filepath.Join(b.config, "orrery")
	writeRoutingFile(t, filepath.Join(dir, "hosts.toml"), strings.Replace(`name="control"
[[hosts]]
name="lab"
address="127.0.0.3:7453"
[[hosts]]
name="ultraviolet"
address="localhost:7450"
[[hosts]]
name="vermissian"
address="localhost:7451"
[[hosts]]
name="gnomon"
address="localhost:7452"
`, "localhost:"+map[string]string{"vermissian": "7451", "gnomon": "7452"}[name], "127.0.0.2:7451", 1))
	writeRoutingFile(t, filepath.Join(dir, "classes.toml"), `[[classes]]
name="gates"
address="orrery@{name}"
reach=["vermissian","gnomon"]
launcher="ultraviolet"
launch=["adapter","launch","gates"]
retire=["adapter","retire"]
list=["adapter","list","gates"]
limit=900
most=1
[[classes]]
name="fixed"
address="{name}.invalid"
reach=["vermissian","gnomon"]
hosts=["lab"]
`)
	file, err := hosts.Load(install.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	state := ControllerState{FleetInstallation: install, Machines: file}
	_, err = hosts.LoadClasses(install.Getenv, file)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.root, "ec2-fleet")
	op := filepath.Join(path, "operations", target.LaunchID)
	if err = os.MkdirAll(op, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(b.records[target.LaunchID])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(op, "record"), data, 0600); err != nil {
		t.Fatal(err)
	}
	key := func() string {
		pub, _, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		k, e := ssh.NewPublicKey(pub)
		if e != nil {
			t.Fatal(e)
		}
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	}
	original := key()
	write := func(pin string) {
		if e := os.WriteFile(
			filepath.Join(path, "known_hosts"),
			[]byte("other "+key()+"\n"+target.Name+" "+pin+"\n"),
			0600,
		); e != nil {
			t.Fatal(e)
		}
	}
	write(original)
	return state, l, target, original, func() { write(key()) }
}

type connectionNode struct {
	hostexec.Host
	machine, boot, dir, ssh string
	who                     *connectionWho
}

func (n *connectionNode) ReadFile(ctx context.Context, path string) ([]byte, error) {
	switch path {
	case "/etc/machine-id":
		return []byte(n.machine), nil
	case "/proc/sys/kernel/random/boot_id":
		return []byte(n.boot), nil
	}
	if n.Host != nil {
		return n.Host.ReadFile(ctx, path)
	}
	return nil, fi.ErrApprovalPeer
}

const connectionSecret = "synthetic-spot-inbox"

func (n *connectionNode) Command(ctx context.Context, cmd hostexec.CommandCall) ([]byte, error) {
	if len(cmd.Argv) != 2 || cmd.Argv[0] != "orrery-spot-origin" {
		return n.Host.Command(ctx, cmd)
	}
	err := hostrelay.ServeSpotOrigin(
		ctx,
		hostrelay.ForwardConfig{Address: n.who.address, Secret: connectionSecret},
		n.who,
		cmd.Argv[1],
		n.dir,
		n.ssh,
	)
	return nil, err
}

type connectionChannel struct {
	*inventorytest.Channel
	mu sync.Mutex
}

func (ch *connectionChannel) Command(ctx context.Context, cmd hostexec.CommandCall) ([]byte, error) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.Channel.Command(ctx, cmd)
}

func connectionCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func connectionRelease(t *testing.T, guest *spotGuest) fi.RuntimeRelease {
	t.Helper()
	release := guest.record.Release
	dir := filepath.Join(release.Output, "share/orrery")
	connectionCheck(t, os.Chmod(dir, 0700))
	desc, err := os.ReadFile(filepath.Join(dir, "fleet-runtime"))
	connectionCheck(t, err)
	const root = "/nix/store/bash"
	inputs := fi.BuildInputs{
		Nix:                root,
		Devenv:             root,
		Bash:               root,
		Coreutils:          root,
		Store:              map[string]string{root: policyHash("nar")},
		NixSHA256:          policyHash("nix"),
		RegistrationSHA256: policyHash("reg"),
	}
	fields := strings.Fields(string(desc))
	record := map[string]any{"System": fields[1], "Lock": policyHash("locked"), "Entry": "devenv", "Inputs": inputs}
	bootstrap, err := json.Marshal(record)
	connectionCheck(t, err)
	delete(record, "Inputs")
	members := (&installedHome{}).buildEvidence(
		&fv.FleetRequest{
			Pins: &fv.FleetPins{CodeRevision: &fv.FleetRevision{Commit: guest.job.Binding.Selection.CodeCommit}},
		},
	).Members
	record["Members"] = members
	for i := range members {
		members[i].Commit = ""
	}
	disclosure, err := json.Marshal(record)
	connectionCheck(t, err)
	desc = fmt.Appendf(desc, "%s %s\n", policyHash(string(bootstrap)), policyHash(string(disclosure)))
	for name, data := range map[string][]byte{"fleet-runtime": desc, "fleet-disclosure": disclosure, "fleet-bootstrap": bootstrap} {
		path := filepath.Join(dir, name)
		if name == "fleet-runtime" {
			connectionCheck(t, os.Remove(path))
		}
		connectionCheck(t, os.WriteFile(path, data, 0555))
	}
	connectionCheck(t, os.Chmod(dir, 0555))
	release.DescriptorSHA256 = policyHash(string(desc))
	return release
}

func connectionWork(
	t *testing.T,
	state ControllerState,
	l *connectionLauncher,
	target fleet.CapacityIdentity,
	key, name string,
) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	origin := fleet.Authority{
		Name:     name,
		OriginPC: true,
		Machine:  &fv.FleetMachine{MachineId: name, Incarnation: "worker"},
		Mapping:  "private",
		BootID:   "origin",
	}
	controller := fleet.Authority{
		Name:       state.Controller,
		Controller: true,
		Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "controller"},
		Mapping:    "control",
		BootID:     "controller-boot",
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
	}
	binding := ft.SpotBinding{
		Controller: controller,
		Worker:     fleet.Authority{Name: target.Name, Machine: target.Machine, Worker: true, LaunchedClass: "gates"},
		Host:       "orrery@route",
		HostKey:    key,
		Route:      fleet.Route{Name: "route", Class: "gates"},
		Origin:     origin.Machine,
		DestinationService: ft.ServiceIdentity{
			Principal: "guest",
			Process:   "owner",
			Revision:  "release",
		},
		ControlService: ft.ServiceIdentity{Principal: "controller", Process: "orreryd", Revision: "release"},
	}
	guest := newSpotGuest(t, state, binding, origin)
	guest.record.Launch = fi.LaunchPin{
		Operation: target.LaunchID,
		Name:      target.Name,
		Instance:  target.ProviderID,
		Region:    target.Region,
		Key:       key,
	}
	repo := policyFixture{repo: guest.job.Binding.Selection.Repository, host: hostexec.NewLocal()}
	decl := strings.Replace(installedDeclaration, `routes=[`, `routes=[{class="gates",name="route"},`, 1)
	commit := repo.commit(t, fleet.DeclarationPath, decl)
	guest.policy.Projects[1].DeclarationSHA256 = policyHash(decl)
	guest.job.Binding.Selection.CodeCommit = commit
	guest.job.Binding.Checkout.Comparison = commit
	pins, catalog, pinErr := guest.policy.Pins()
	connectionCheck(t, pinErr)
	guest.record.Deployment.Pins.Policy = pins
	guest.record.Deployment.Pins.Capabilities = catalog
	grant := guest.grant(t, fence)
	release := connectionRelease(t, guest)
	job := guest.job.Binding
	policyDelivery(
		t,
		state.Store,
		l.path,
		store.FleetRelease{
			Contract:   "unit",
			Change:     "unit/print",
			Repository: job.Selection.Repository,
			Commit:     job.Selection.CodeCommit,
		},
	)
	db, err := sql.Open("sqlite3", l.path)
	connectionCheck(t, err)
	_, err = db.ExecContext(
		ctx,
		"UPDATE epics SET host=?,stored_base=? WHERE id='unit/print'",
		name,
		job.Selection.CodeCommit,
	)
	connectionCheck(t, err)
	_, err = db.ExecContext(
		ctx,
		`INSERT INTO epic_gates(epic,position,name,argv,limit_seconds,needs,agent,must,must_not) VALUES('unit/print',1,'test','["run-test"]',1,'[]','','[]','[]')`,
	)
	connectionCheck(t, err)
	connectionCheck(t, db.Close())
	who := new(connectionWho)
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			Address: "127.0.0.1:0",
			Hosts:   state.Machines.Hosts,
			WhoIs:   who,
			Secret:  connectionSecret,
			Handler: http.NotFoundHandler(),
		},
	)
	connectionCheck(t, err)
	who.address = relay.Addr().String()
	state.Relay = relay
	done := make(chan error, 1)
	go func() { done <- relay.Serve(ctx) }()
	defer func() { cancel(); connectionCheck(t, <-done) }()
	data, err := os.ReadFile(guest.ssh)
	connectionCheck(t, err)
	script := strings.Replace(string(data), "ssh-ed25519 original", key, 1)
	script = relayFramed(script)
	connectionCheck(t, os.WriteFile(guest.ssh, []byte(script), 0700))
	node := &connectionNode{
		Host:    hostexec.NewLocal(),
		machine: name,
		boot:    origin.BootID,
		who:     who,
		ssh:     guest.ssh,
		dir:     t.TempDir(),
	}
	state.Hosts = hostexec.Map{
		"lab": publicationHost{
			&productionOrigin{Host: hostexec.NewLocal(), machine: "lab", boot: "boot-lab"},
			&inventorytest.Home{At: state.Clock.Now()},
		},
		state.Controller:  &connectionNode{machine: "control", boot: "controller-boot"},
		name:              node,
		classesWiringHost: l,
	}
	channel := &connectionChannel{
		Channel: &inventorytest.Channel{Binding: origin, Observed: state.Clock.Now(), Tool: policyHash("nix")},
	}
	conns := ProductionConnections{
		Release: func(context.Context) (fi.RuntimeRelease, error) { return release, nil },
		Channel: func(_ context.Context, host string) (fleetinventory.Channel, error) {
			if host == name {
				return channel, nil
			}
			return nil, fi.ErrApprovalAbsent
		},
	}
	out, err := productionController(
		ctx,
		state,
		conns,
		func() (string, error) { return filepath.Join(release.Output, "bin/orreryd"), nil },
	)
	connectionCheck(t, err)
	out = awaitControllerSettled(t, out)
	c := out.connection
	if c == nil || out.Spot == nil {
		t.Fatalf("no discovery: %v", out.Unavailable)
	}
	policy, err := c.readers.policy(ctx, release.Commit)
	connectionCheck(t, err)
	if len(policy.Paths) != 2 || len(policy.Projects) != 1 ||
		!proto.Equal(policy.Paths[0].Reach.Destination, target.Machine) {
		t.Fatal("spot topology", policy.Paths, out.Unavailable)
	}
	t.Logf("discovery %s measured worker=%s SSH probes=%d", name, c.worker.Name, guest.contacts(t))
	t.Run("installed", func(t *testing.T) { connectionInstalled(t, out, state, job) })
	connectionSession(t, c, guest, grant)
}

func connectionSession(t *testing.T, c *spotConnection, guest *spotGuest, g *grantedSpot) {
	t.Helper()
	ctx := t.Context()
	policy, err := c.readers.policy(ctx, c.readers.accepted.Runtime.Commit)
	connectionCheck(t, err)
	pins, catalog, err := policy.Pins()
	connectionCheck(t, err)
	w := g.approval.Work
	w.Request.Pins.Policy, w.Request.Pins.Capabilities = pins, catalog
	w.Binding.Policy, w.Binding.Capabilities = pins, catalog
	w.Profile = g.access.Candidate.Profile
	w.Rule = policy.Projects[0].Rules[0]
	g.intent.Plan.Fence.ManifestSha256, err = ft.ManifestSHA256(g.intent.Plan.Manifest)
	connectionCheck(t, err)
	g.access.Candidate.Inventory.Policy = pins
	g.access.Candidate.Inventory.Hosts[1] = c.worker
	g.access.Endpoint.Worker = c.worker
	g.access.Endpoint.Observation.Mapping = c.worker.Mapping
	s := c.readers.spot
	t.Run("missing-authority", func(t *testing.T) {
		before := guest.contacts(t)
		if s.Bootstrap(t.Context(), c.worker) == nil || guest.contacts(t) != before {
			t.Fatal("missing grant contacted destination")
		}
		t.Log("installed occurrence lacks live grant and managed intent, unauthorized contacts=0")
	})
	c.attempt = func(context.Context) (ft.Intent, fi.Work, fi.ApprovalPorts, error) {
		return g.intent, w, g.approval.Ports, nil
	}
	c.bind(func(call context.Context, signer *ft.SpotSigner, session ft.SpotSession) error {
		err := signer.ServeSession(call, g.controller, session)
		if err == nil {
			g.reads.Add(1)
		}
		return err
	})
	route, err := s.Current(ctx, c.worker)
	connectionCheck(t, err)
	first, err := route.Binding(ctx)
	connectionCheck(t, err)
	g.signer = c.signer
	if !first.SignedApproval() {
		t.Fatal("unsigned session")
	}
	t.Run("reconnect", func(t *testing.T) {
		before := guest.contacts(t)
		g.exercise(t, guest, func() SpotInstallation { return s })
		after := guest.contacts(t)
		if after <= before || g.reads.Load() < 4 {
			t.Fatal("no authenticated reads")
		}
		t.Logf("connections=%d journal reads=%d", after-before, g.reads.Load())
	})
}

func connectionInstalled(t *testing.T, out ControllerServices, state ControllerState, b fleet.Binding) {
	t.Helper()
	ctx := t.Context()
	cfg := enginehost.FleetCutoverConfig{Getenv: state.Getenv, StateDir: state.StateDir}
	cfg.Controller.Broker.Store = state.Store
	cfg.Controller.Broker.Clock = state.Clock
	connectionCheck(t, out.Configure(ctx, &cfg))
	install := state.FleetInstallation
	authority, err := cfg.Factories.Work(ctx, install, nil)
	connectionCheck(t, err)
	site, err := cfg.Factories.Inventory(ctx, install, enginehost.FleetProvider{})
	connectionCheck(t, err)
	connectionCheck(t, os.MkdirAll(out.PrivateRoot, 0700))
	_, err = cfg.Factories.Transport(
		ctx,
		enginehost.FleetAdapters{
			FleetInstallation: install,
			Site:              site,
			Work:              authority,
			Owner:             cfg.Owner,
			Hooks:             ft.Hooks{Clock: state.Clock},
		},
		new(grants.Broker),
	)
	connectionCheck(t, err)
	if out.connection.serve == nil {
		t.Fatal("managed controller journal missing")
	}
	repo := b.Selection.Repository
	id := "unit/print"
	row := store.NodeCheck{
		ID:       "spot-check",
		Epic:     id,
		Gate:     "test",
		Revision: b.Selection.CodeCommit,
		Argv:     b.Argv,
		Limit:    1,
	}
	connectionCheck(t, state.Store.AddNodeCheck(ctx, row, state.Clock.Now()))
	inv := enginehost.FleetInvocation{
		Kind:       grants.KindNodeCheck,
		ID:         row.ID,
		Epic:       id,
		Host:       b.Checkout.Host,
		Gate:       row.Gate,
		Revision:   row.Revision,
		Repository: repo,
		Workspace:  repo,
		Argv:       b.Argv,
		Launch:     b.Argv,
		Limit:      time.Second,
	}
	source, err := authority.Resolve(ctx, inv)
	connectionCheck(t, err)
	input := source.Inputs
	b.RequestID, b.Arrived = input.RequestID, source.Arrived
	b.Keys = []*fv.FleetWorkKey{{Repository: repo, WorkId: row.ID, Kind: fv.FleetWorkKind_FLEET_WORK_KIND_GATE}}
	b.Selection, b.Checkout = input.Selection, input.Checkout
	b.Policy, b.Capabilities, b.Runner = input.Policy, input.Capabilities, input.Runner
	b.Submitted, b.Prior, b.Provenance = input.Submitted, input.Prior, input.Provenance
	req, err := authority.Bind(ctx, b)
	connectionCheck(t, err)
	if source.Publish == nil {
		t.Fatal("missing authenticated producer")
	}
	connectionCheck(t, source.Publish(ctx, &b, req))

	connectionCheck(t, state.Store.SaveFleetRequest(ctx, req))
	approval, err := out.Records.Approval(ctx, req)
	connectionCheck(t, err)
	digest, err := fi.RequestSHA256(req)
	connectionCheck(t, err)
	if approval.RequestSHA256 != digest {
		t.Fatal("installed occurrence mismatch")
	}
	t.Log("ordinary installed occurrence verified and managed controller journal bound")
}

type connectionWho struct{ publicationWho }

func (w *connectionWho) WhoIs(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
	r, err := w.publicationWho.WhoIs(ctx, addr)
	if err == nil && addr == "127.0.0.3:7453" {
		r.Node.Name = "127.0.0.3"
		r.Node.StableID = "lab"
	}
	return r, err
}

// A launched guest is measured before its slot is owned. The measuring
// connection takes the journal's one slot, the verified class and launcher, and
// the launcher's budget, but never ownership. It has no worker, attempt or serve,
// so it can measure and can never transfer.
func TestFleetSpotPremeasureBeforeOwnership(t *testing.T) {
	t.Parallel()
	state, _, _, _, _ := connectionBoundary(t, "vermissian")
	// The relay is the one simulated edge: it is non-nil and is never opened here.
	state.Relay = &hostrelay.Relay{}
	ctx := t.Context()
	classes, err := hosts.LoadClasses(state.Getenv, state.Machines)
	if err != nil {
		t.Fatal(err)
	}
	pre, err := state.measuringSpot(ctx, classes, nil, fi.LocalPolicy{})
	if err != nil {
		t.Fatalf("measuring connection refused without ownership: %v", err)
	}
	t.Run("transfer-refused", func(t *testing.T) {
		t.Parallel()
		if _, _, _, err := pre.attempt(ctx); !errors.Is(err, fi.ErrApprovalAbsent) {
			t.Fatalf("attempt = %v, want approval absent", err)
		}
		if _, err := pre.journal(ctx, ft.SpotBinding{}); err == nil {
			t.Fatal("measuring connection opened a journal session")
		}
		if _, _, err := pre.deployment(ctx, fleet.Authority{}); err == nil {
			t.Fatal("measuring connection issued a deployment")
		}
	})
	t.Run("reach-resolved-on-use", func(t *testing.T) {
		t.Parallel()
		// No origin is published yet, so the startup snapshot is empty. The
		// measurement must still exist and resolve its origin when it is used.
		if premeasure := pre.premeasure(state); premeasure == nil || premeasure.Measure == nil {
			t.Fatal("premeasure is nil before any origin is published")
		}
	})
	t.Run("installed-when-ownership-refuses", func(t *testing.T) {
		t.Parallel()
		readers := &productionReaders{measuring: pre}
		if connections := withServiceDefaults(readers, ProductionConnections{}); connections.Spot == nil {
			t.Fatal("refused ownership left the guest without a premeasure installation")
		}
	})
}

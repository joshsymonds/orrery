package fleetinstall_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type fixedSite struct {
	*inventorytest.Home
	ft.State[ft.Intent]
	ft.ResultStore
	ft.Linker
	fleet.Binder
	intent  ft.Intent
	access  ft.Access
	revoked atomic.Bool
}

func (s *fixedSite) After(time.Duration) <-chan time.Time        { return nil }
func (s *fixedSite) AfterFunc(time.Duration, func()) func() bool { panic("unexpected timer") }
func (s *fixedSite) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	if s.revoked.Load() {
		return ft.Access{}, ft.ErrLinkLost
	}
	return s.access, nil
}
func (s *fixedSite) Load(_ context.Context, key ft.Key) (ft.Intent, uint64, error) {
	if key.RequestID != "one" || key.AttemptID != "attempt" {
		return ft.Intent{}, 0, ft.ErrLinkLost
	}
	return s.intent, 1, nil
}
func (s *fixedSite) Installed(context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
	return s.Worker.Binding, s.Home.Installed.Pins, nil
}
func (s *fixedSite) Sample(context.Context) (ft.WorkerIdentity, error) {
	pins := s.Home.Installed.Pins
	return ft.WorkerIdentity{
		Observation: s.access.Endpoint.Observation,
		Helper:      pins.Helper,
		Runner:      pins.Runner,
		AsOf:        s.Now(),
	}, nil
}
func fixedJournal(t *testing.T) (*fixedSite, *ft.JournalController) {
	t.Helper()
	h := inventorytest.New(t)
	s := &fixedSite{Home: h}
	inst := h.Installed
	req := inst.Request
	req.Pins.CodeRevision.Tree = "tree"
	req.Pins.CodeRevision.Blob = "declaration"
	req.Pins.CodeRevision.Sha256 = req.Pins.LockSha256
	req.Arrived = timestamppb.New(h.Now())
	req.Keys = []*fv.FleetWorkKey{
		{Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, Repository: "paper", WorkId: "occurrence"},
	}
	if err := h.Store.SaveFleetRequest(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	m := h.Worker.Binding.Machine
	g := ft.Grant{
		Request: req,
		Board: &fv.FleetRecord{
			RecordId: "board",
			Body:     &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{"one"}}},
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
				Lease: &fv.FleetLease{RulingId: "ruling", GrantId: "grant", HolderId: "holder", Machine: m},
			},
		},
		Attempt: &fv.FleetRecord{
			RecordId: "attempt",
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{LeaseId: "lease", GrantId: "grant", HolderId: "holder", Machine: m},
			},
		},
	}
	records := []*fv.FleetRecord{g.Board, g.Ruling, g.Lease, g.Attempt}
	for _, record := range records {
		record.RequestId = "one"
		record.Recorded = req.Arrived
	}
	if err := h.Store.AppendFleetRecords(t.Context(), fleet.Append{RequestID: "one", Records: records}); err != nil {
		t.Fatal(err)
	}
	reach := inst.Paths[0].Reach
	profile := inst.Resolution.Manifest.Profiles["test"]
	policy := inst.Endpoints[1].Policy
	policy.Tool.Project, policy.Tool.TrustDomain = "paper", "fixed"
	observation := func(c *inventorytest.Channel) fleet.Observation {
		a := c.Binding
		return fleet.Observation{
			Host:       a.Name,
			Machine:    a.Machine,
			BootID:     a.BootID,
			Mapping:    a.Mapping,
			Freshness:  c.Status.Peer.Freshness,
			Platform:   "linux-amd64",
			Toolchains: []fleet.Toolchain{profile.Toolchain},
			Tools:      []string{"nix"},
		}
	}
	worker := observation(h.Worker)
	inv := fleet.Inventory{
		Hosts:     []fleet.Authority{h.Worker.Binding, h.Origin.Binding},
		Routes:    []fleet.Reach{reach},
		Policy:    inst.Pins.Policy,
		Known:     inst.Catalog,
		OutputCap: inst.Outputs,
		Classes:   []fleet.Class{{Name: "fixed", Hosts: []string{"lab"}, Reach: []string{"desk"}}},
		Facts:     fleet.Facts{Origin: observation(h.Origin), Machines: []fleet.Observation{worker}, AsOf: h.Now()},
	}
	s.access = ft.Access{
		Policy: policy,
		Candidate: fleet.Candidate{
			Inventory:   inv,
			Origin:      req.Origin,
			Destination: m,
			Route:       reach.Route,
			Profile:     profile,
		},
		Endpoint: ft.Endpoint{
			Local:       true,
			Worker:      h.Worker.Binding,
			Reach:       reach,
			Observation: worker,
			Helper:      inst.Pins.Helper,
		},
	}
	manifest := &wire.Manifest{
		Pins:                req.Pins,
		Origin:              req.Origin,
		Tree:                profile.Tree,
		Argv:                req.Argv,
		InstalledTreeSha256: req.Pins.LockSha256,
		Tool:                &wire.Tool{Cache: wire.Cache_CACHE_ATTEMPT, ClosureSha256: policy.Tool.ClosureSHA256},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(0),
			Files:    wire.Delivery_DELIVERY_DENY,
			Dumps:    wire.Delivery_DELIVERY_DENY,
		},
	}
	digest, err := ft.ManifestSHA256(manifest)
	if err != nil {
		t.Fatal(err)
	}
	fence := &wire.Fence{
		Machine:         m,
		RequestId:       "one",
		AttemptId:       "attempt",
		BoardId:         "board",
		BoardGeneration: proto.Uint64(1),
		RulingId:        "ruling",
		LeaseId:         "lease",
		GrantId:         "grant",
		HolderId:        "holder",
		ManifestSha256:  digest,
	}
	s.intent = ft.Intent{Grant: g, Plan: ft.Plan{Manifest: manifest, Fence: fence}, Route: reach.Route}
	return s, ft.NewController(
		ft.ControllerConfig{
			Hooks:     ft.Hooks{Clock: s},
			Journal:   h.Store,
			Checker:   fleet.Constraints{},
			Authority: s,
			State:     s,
			Binder:    s,
			Links:     s,
			Returns:   s,
		},
	)
}

type fixedWho struct {
	addr                   string
	changed, wrong, tagged atomic.Bool
}

func (w *fixedWho) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	n := &tailcfg.Node{Name: "lab.invalid", StableID: "owner"}
	if w.addr == "" || w.addr == addr {
		n = &tailcfg.Node{Name: "127.0.0.1", StableID: "journal"}
	} else {
		if w.changed.Load() {
			n.StableID = "replacement"
		}
		if w.wrong.Load() {
			n.Name = "other.invalid"
		}
		if w.tagged.Load() {
			n.Tags = []string{"tag:other"}
		}
	}
	return &apitype.WhoIsResponse{Node: n, UserProfile: &tailcfg.UserProfile{LoginName: "login"}}, nil
}

type registration struct {
	context.Context
	ready chan struct{}
	once  sync.Once
}

func (r *registration) Done() <-chan struct{} {
	r.once.Do(func() { close(r.ready) })
	return r.Context.Done()
}

// Intercept only the fixed-size worker proof after the challenge. The
// replay attempt has its own admitted socket and a valid fleet secret.
type replaySocket struct {
	net.Conn
	proof      *[32]byte
	challenges int
	replay     bool
}

func (s *replaySocket) Write(data []byte) (int, error) {
	if len(data) == len(s.proof) {
		s.challenges++
		if s.challenges == 2 {
			if s.replay {
				data = s.proof[:]
			} else {
				copy(s.proof[:], data)
			}
		}
	}
	return s.Conn.Write(data)
}

func projectForward(ctx context.Context, t *testing.T, cfg hostrelay.ForwardConfig) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "session")
	ln, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var dialed atomic.Bool
	cfg.Dial = func(context.Context, string, string) (net.Conn, error) {
		dialed.Store(true)
		return nil, ft.ErrLinkLost
	}
	lifetime, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- hostrelay.Forward(lifetime, ln, cfg) }()
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	// Use the runner's separate network and user namespaces. Even grant
	// this child access to the generic session socket, which the ordinary
	// empty mount namespace would also remove.
	child := exec.CommandContext(
		ctx,
		"/proc/self/exe",
		"-test.run=^TestFleetR9_FixedService$",
		"-test.v",
		"--",
		"project-read",
		cfg.Address,
		socket,
	)
	child.Env = []string{}
	child.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWUSER | unix.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}}
	out, childErr := child.CombinedOutput()
	if childErr != nil || dialed.Load() || !bytes.Contains(out, []byte("project denied both paths")) {
		t.Fatalf("project isolation: %v %s", childErr, out)
	}
}

func projectRead(t *testing.T, address, socket string) {
	t.Helper()
	ctx := t.Context()
	if conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address); err == nil {
		if e := conn.Close(); e != nil {
			t.Error(e)
		}
		t.Fatal("project could dial the relay")
	}
	client := &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	defer client.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://session/private/fleet/owner", nil)
	if e != nil {
		t.Fatal(e)
	}
	res, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	if res.Body.Close() != nil || res.StatusCode != http.StatusForbidden {
		t.Fatal("private request reached relay")
	}
	t.Log("project denied both paths")
}

type shiftedSocket struct{ net.Conn }

func (s shiftedSocket) LocalAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0} }

func TestFleetR9_FixedService(t *testing.T) {
	if args := flag.Args(); len(args) == 3 && args[0] == "project-read" {
		projectRead(t, args[1], args[2])
		return
	}
	site, journal := fixedJournal(t)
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
	if out, e := build.CombinedOutput(); e != nil {
		t.Fatalf("build worker: %v %s", e, out)
	}
	image, e := os.ReadFile(helper)
	if e != nil {
		t.Fatal(e)
	}
	site.access.Endpoint.Helper.Sha256 = fmt.Sprintf("%x", sha256.Sum256(image))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	who := new(fixedWho)
	const secret = "synthetic-fleet-secret"
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			Address: "127.0.0.1:0",
			WhoIs:   who,
			Secret:  secret,
			Hosts:   []hosts.Host{{Name: "lab", Address: "lab.invalid:7443"}},
			Handler: http.NotFoundHandler(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	who.addr = relay.Addr().String()
	controller := site.Origin.Binding.Snapshot()
	controller.Controller = true
	binding := fleetinstall.FixedBinding{
		Worker:     site.Worker.Binding,
		Controller: controller,
		Owner: fleetinstall.ServiceIdentity{
			Principal: "owner",
			Protocol:  fleetinstall.FixedOwner,
			Revision:  "release",
		},
		Journal: fleetinstall.ServiceIdentity{
			Principal: "journal",
			Protocol:  fleetinstall.FixedJournal,
			Revision:  "release",
		},
	}
	pin := func(b fleetinstall.FixedBinding) hostrelay.FixedPeer {
		return hostrelay.FixedPeer{
			Binding: b,
			Current: func(context.Context) (fleetinstall.FixedBinding, error) { return b, nil },
		}
	}
	stopped := make(chan error, 2)
	reg := &registration{Context: ctx, ready: make(chan struct{})}
	go func() { stopped <- relay.Serve(ctx) }()
	go func() { stopped <- relay.ServeExchanges(pin(binding))(reg, binding.Owner, journal.ServeOwnerRead) }()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if e := <-stopped; e != nil {
				t.Error(e)
			}
		}
	})
	select {
	case <-reg.ready:
	case e := <-stopped:
		stopped <- e
		t.Fatal(e)
	}
	cfg := hostrelay.ForwardConfig{Address: who.addr, Secret: secret}
	open := hostrelay.OpenController(cfg, who, pin(binding))
	var refusals, exchanges, launches, reattach int
	refuse := func(t *testing.T, e error) {
		t.Helper()
		if e == nil {
			t.Fatal("unexpected admission")
		}
		refusals++
	}
	for name, bad := range map[string]*atomic.Bool{"changed-peer": &who.changed, "wrong-peer": &who.wrong, "tagged-peer": &who.tagged} {
		t.Run(name, func(t *testing.T) {
			bad.Store(true)
			defer bad.Store(false)
			_, e := open(ctx, binding.Journal)
			refuse(t, e)
		})
	}
	for name, edit := range map[string]func(*fleetinstall.FixedBinding){
		"absent-service":        func(b *fleetinstall.FixedBinding) { b.Owner.Revision = "" },
		"changed-service":       func(b *fleetinstall.FixedBinding) { b.Journal.Revision = "other" },
		"incompatible-protocol": func(b *fleetinstall.FixedBinding) { b.Owner.Protocol = "orrery-owner/2" },
		"controller-exclusion":  func(b *fleetinstall.FixedBinding) { b.Worker.Controller = true },
	} {
		t.Run(name, func(t *testing.T) {
			b := binding
			edit(&b)
			_, e := hostrelay.OpenController(cfg, who, pin(b))(ctx, b.Journal)
			refuse(t, e)
		})
	}
	t.Run("unauthorized", func(t *testing.T) {
		wrong := cfg
		wrong.Secret = "other"
		_, e := hostrelay.OpenController(wrong, who, pin(binding))(ctx, binding.Journal)
		refuse(t, e)
	})
	t.Run("wrong-socket", func(t *testing.T) {
		wrong := cfg
		wrong.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, e := (&net.Dialer{}).DialContext(ctx, network, addr)
			if e != nil {
				return nil, e
			}
			return shiftedSocket{c}, nil
		}
		_, e := hostrelay.OpenController(wrong, who, pin(binding))(ctx, binding.Journal)
		refuse(t, e)
	})
	t.Run("isolated-project-session-exclusion", func(t *testing.T) { projectForward(ctx, t, cfg); refusals++ })
	t.Run("replay", func(t *testing.T) {
		var saved [32]byte
		for _, replay := range []bool{false, true} {
			attempt := cfg
			attempt.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, e := (&net.Dialer{}).DialContext(ctx, network, addr)
				if e != nil {
					return nil, e
				}
				return &replaySocket{Conn: conn, proof: &saved, replay: replay}, nil
			}
			_, e := hostrelay.OpenController(attempt, who, pin(binding))(ctx, binding.Journal)
			if replay {
				refuse(t, e)
			} else if e != nil || saved == [32]byte{} {
				t.Fatal("missing original transcript", e)
			}
		}
	})
	t.Run("forwarded-request", func(t *testing.T) {
		req, e := http.NewRequestWithContext(ctx, "ORRERY", "http://"+who.addr+"/private/fleet/owner", nil)
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Upgrade", "orrery-owner")
		req.Header.Set(protocol.HeaderSession, "forwarded")
		req.Header.Set(protocol.HeaderSecret, secret)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		if res.Body.Close() != nil || res.StatusCode != http.StatusForbidden {
			t.Fatal(res.Status)
		}
		refusals++
	})
	life, stop := context.WithCancel(ctx)
	defer stop()
	link, err := open(life, binding.Journal)
	if err != nil {
		t.Fatal(err)
	}
	key := ft.Key{RequestID: "one", AttemptID: "attempt"}
	read := ft.ControllerSource(controller, link.Exchange)
	t.Run("authenticated-fenced-read", func(t *testing.T) {
		ev, e := read(ctx, key)
		if e != nil || ev.Binding == "" || !proto.Equal(ev.Intent.Plan.Fence, site.intent.Plan.Fence) {
			t.Fatal("journal", e)
		}
		exchanges++
		_, e = read(ctx, ft.Key{RequestID: "one", AttemptID: "other"})
		refuse(t, e)
	})
	root := privateRoot(t)
	install := func(c fleetinstall.ControllerLink) fleetinstall.Destination {
		local := fleetinstall.LocalServices{
			Root:       root,
			Site:       site,
			Measure:    site,
			Clock:      site,
			Probe:      site.Worker,
			Controller: c,
		}
		worker, e := local.Worker()
		if e != nil {
			t.Fatal(e)
		}
		d, e := worker.Recover(life)
		if e != nil {
			t.Fatal(e)
		}
		return d
	}
	dest := install(link)
	call := ft.OwnerConnection{Endpoint: site.access.Endpoint, Fence: site.intent.Plan.Fence, Grant: site.intent.Grant}
	handoff := func(t *testing.T) {
		t.Helper()
		config, e := dest.BindOwner(ctx, ft.ExecutorConfig{})
		if e != nil {
			t.Fatal(e)
		}
		routes := ft.NewLinker(
			ft.LinkConfig{
				Hooks:            ft.Hooks{Clock: site},
				Authority:        site,
				Bootstrap:        ft.SessionBootstrap{Busy: config.BootstrapBusy},
				HelperExecutable: helper,
			},
		)
		routes.Owner = config.Owner
		session, e := routes.Connect(ctx, call.Grant, site.intent.Route, site.intent.Plan)
		if e != nil {
			t.Fatal("launch sealed session", e)
		}
		defer func() {
			if e := session.Close(); e != nil {
				t.Error(e)
			}
		}()
		if e = session.Send(
			ctx,
			&wire.Frame{
				Version:   ft.ProtocolVersion,
				Fence:     call.Fence,
				Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}},
			},
		); e != nil {
			t.Fatal(e)
		}
		frame, e := session.Receive(ctx)
		if e != nil || frame.GetStatus().GetPhase() != wire.Phase_PHASE_NOT_STARTED ||
			!proto.Equal(frame.Fence, call.Fence) {
			t.Fatal("handoff", e)
		}
		launches++
	}
	launch := &wire.Frame{
		Version:   ft.ProtocolVersion,
		Fence:     call.Fence,
		Operation: &wire.Frame_Launch{Launch: &wire.Launch{}},
	}
	t.Run("fixed-handoff", func(t *testing.T) {
		handoff(t)
		if _, e := dest.Authority.Authorize(ctx, launch); e != nil {
			t.Fatal("launch authorization", e)
		}
	})
	t.Run("revoked-site", func(t *testing.T) {
		site.revoked.Store(true)
		defer site.revoked.Store(false)
		_, e := dest.Authority.Authorize(ctx, launch)
		refuse(t, e)
	})
	stop()
	t.Run("probe-withdrawal", func(t *testing.T) {
		before := site.Worker.Reads
		_, e := dest.Owner.Command(ctx, hostexec.CommandCall{Dir: "/", Argv: []string{"inventory"}})
		if site.Worker.Reads != before {
			t.Fatal("contacted a detached worker")
		}
		refuse(t, e)
	})
	t.Run("heartbeat-withdrawal", func(t *testing.T) {
		_, _, status, e := dest.Status(ctx)
		if status.Recovered {
			t.Fatal("still advertised")
		}
		refuse(t, e)
	})
	lock, err := os.Open(filepath.Join(root, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	life, stop = context.WithCancel(ctx)
	defer stop()
	link, err = open(life, binding.Journal)
	if err != nil {
		t.Fatal(err)
	}
	dest = install(link)
	t.Run("restart-reconnect", func(t *testing.T) { handoff(t); reattach++ })
	t.Run("revoked-grant", func(t *testing.T) {
		next := proto.CloneOf(site.intent.Grant.Attempt)
		next.SupersedesRecordId = next.RecordId
		next.RecordId = "replacement"
		if e := site.Store.AppendFleetRecords(
			ctx,
			fleet.Append{RequestID: key.RequestID, ExpectedSequence: 4, Records: []*fv.FleetRecord{next}},
		); e != nil {
			t.Fatal(e)
		}
		_, e := dest.Authority.Authorize(ctx, launch)
		refuse(t, e)
		_, e = ft.ControllerSource(controller, link.Exchange)(ctx, key)
		refuse(t, e)
	})
	if exchanges != 1 || launches != 2 || refusals != 18 || reattach != 1 {
		t.Fatalf("counts %d %d %d %d", exchanges, launches, refusals, reattach)
	}
	t.Logf(
		"checked fenced exchanges=%d sealed helper launches=%d refusals=%d reattachments=%d",
		exchanges,
		launches,
		refusals,
		reattach,
	)
}

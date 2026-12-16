package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

func pinInstallation(t *testing.T) (fleetinstall.RuntimeReader, string) {
	t.Helper()
	raw, err := os.ReadFile("../../nix/deployment.json")
	stagingCheck(t, err)
	var packaged map[string]json.RawMessage
	stagingCheck(t, json.Unmarshal(raw, &packaged))
	if len(packaged) != 1 || packaged["Step"] == nil {
		t.Fatal("packaged deployment metadata carries more than the reviewed Step")
	}
	disclosure, err := json.Marshal(map[string]any{"Deployment": json.RawMessage(raw)})
	stagingCheck(t, err)
	r, commit := installedArtifacts(t)
	root, err := r.Deployment(t.Context())
	stagingCheck(t, err)
	dir := filepath.Join(root, "share/orrery")
	file := filepath.Join(dir, "fleet-runtime")
	descriptor, err := os.ReadFile(file)
	stagingCheck(t, err)
	stagingCheck(t, os.Chmod(dir, 0700))
	stagingCheck(t, os.Remove(file))
	stagingCheck(t, os.WriteFile(filepath.Join(dir, "fleet-disclosure"), disclosure, 0555))
	stagingCheck(t, os.WriteFile(filepath.Join(dir, "fleet-bootstrap"), []byte("{}"), 0555))
	descriptor = append(descriptor, policyHash("{}")+" "+policyHash(string(disclosure))+"\n"...)
	stagingCheck(t, os.WriteFile(file, descriptor, 0555))
	stagingCheck(t, os.Chmod(dir, 0555))
	r.Release = func(ctx context.Context) (fleetinstall.RuntimeRelease, error) {
		return fleetinstall.ReleaseOutput(ctx, root, commit)
	}
	return r, commit
}

func TestFleetR9_DaemonIngress(t *testing.T) {
	t.Run("client", testClientOrigin)
	t.Run("release", func(t *testing.T) {
		ctx := t.Context()
		f := newPolicyFixture(t, false)
		data, err := os.ReadFile("../../.orrery/project.toml")
		stagingCheck(t, err)
		code := f.commit(t, ".orrery/project.toml", string(data))
		steps, _, found, err := enginehost.ProjectReleaseSteps(ctx, f.host, f.repo, code)
		stagingCheck(t, err)
		if !found || len(steps) < 3 {
			t.Fatal("missing release pin")
		}
		step := steps[2]
		project := f.d.Projects[0]
		runtime, commit := pinInstallation(t)
		file := filepath.Join(t.TempDir(), "controller.db")
		st := openPaneStore(t, file)
		at := time.Unix(100, 0)
		epic := store.ChangeRow{
			ID:           "ship",
			Host:         project.Origin.Name,
			Repository:   f.repo,
			Created:      at,
			Changed:      at,
			Phase:        store.PhaseReleasing,
			Candidate:    code,
			ReleaseSteps: steps,
		}
		stagingCheck(t, st.CreateEpic(ctx, epic))
		run := store.NodeRun{ID: "release", Path: "ship", Kind: "release", Attempt: 1}
		stagingCheck(t, st.StartNodes(ctx, epic.ID, []store.NodeRun{run}, nil, at))
		stagingCheck(
			t,
			st.RecordCandidate(ctx, epic.ID, store.ReleaseRun{Attempt: 1, Head: code, Passed: true, At: at}),
		)
		check := store.NodeCheck{
			ID:       store.ReleaseStepWorkID(run, nil, 3),
			Epic:     epic.ID,
			Path:     run.Path,
			Revision: code,
			Limit:    step.Params.Limit,
			Argv:     releasestep.Argv(step.Kind, step.Params, code, ""),
		}
		stagingCheck(t, st.AddNodeCheck(ctx, check, at))
		host := installedOrigin{f.host}
		reader := releaseReader{ReleasePolicy: ReleasePolicy{
			Store:      st,
			operation:  runtime.DeploymentOperation,
			Deployment: func(context.Context) (fleetinstall.PolicyDeployment, string, error) { return f.d, commit, nil },
			Origin: func(context.Context, string) (fleet.Authority, hostexec.Host, error) {
				return project.Origin, host, nil
			},
		},
			runtime: func(ctx context.Context, c string) (fleetinstall.Runtime, error) {
				r, e := runtime.Verify(ctx, c)
				r.Pins.Policy, r.Pins.Capabilities = f.runtime.Pins.Policy, f.runtime.Pins.Capabilities
				return r, e
			}}
		origins := func(ctx context.Context, name, repo string) (enginehost.FleetOrigin, error) {
			o, e := reader.read(ctx, name, repo)
			return o.FleetOrigin, e
		}
		auth, err := enginehost.FleetWorkFactory(
			origins,
		)(
			ctx,
			enginehost.FleetInstallation{Store: st, Controller: "control", Hosts: hostexec.Map{epic.Host: host}},
			nil,
		)
		stagingCheck(t, err)
		inv := enginehost.FleetInvocation{
			Kind:       grants.KindNodeCheck,
			Host:       epic.Host,
			Repository: f.repo,
			Workspace:  f.repo,
			Revision:   code,
			ID:         check.ID,
			Epic:       epic.ID,
			Argv:       step.Params.Run,
			Launch:     check.Argv,
			Limit:      time.Duration(check.Limit) * time.Second,
			Release:    &step,
		}
		unshipped, err := origins(ctx, epic.Host, f.repo)
		stagingCheck(t, err)
		if unshipped.Privileged(step) {
			t.Fatal("installation alone conferred deployment authority")
		}
		policyDelivery(
			t,
			st,
			file,
			store.FleetRelease{
				Contract:   "unit",
				Change:     "unit/print",
				Repository: f.repo,
				Commit:     commit,
				Command:    "Install",
				Position:   1,
				Version:    1,
				Plan:       1,
			},
		)
		stagingCheck(t, st.AdoptHost(ctx, project.Origin.Name))
		other := project
		other.Origin.Name = "another-origin"
		if reader.shipped(ctx, other, commit) {
			t.Fatal("shipment authorized another origin")
		}
		other = project
		other.Repository = t.TempDir()
		if reader.shipped(ctx, other, commit) || reader.shipped(ctx, project, code) {
			t.Fatal("shipment authorized another repository or commit")
		}
		source, err := auth.Resolve(ctx, inv)
		stagingCheck(t, err)
		if !source.Privileged || source.Verified.Release == nil || source.Verified.Release.Position != 3 {
			t.Fatal("verified pin not recognized")
		}
		origin, err := origins(ctx, epic.Host, f.repo)
		stagingCheck(t, err)
		for _, mutate := range []func(*store.EpicReleaseStep){
			func(s *store.EpicReleaseStep) { s.Params.Run = []string{"build"} },
			func(s *store.EpicReleaseStep) { s.Params.Check = []string{"true"} },
			func(s *store.EpicReleaseStep) { s.Params.On = "controller" },
			func(s *store.EpicReleaseStep) { s.Params.Limit++ },
			func(s *store.EpicReleaseStep) { s.Target = "other" },
		} {
			altered := step
			mutate(&altered)
			inv.Release = &altered
			if origin.Privileged(altered) {
				t.Fatal("changed approval")
			}
			if _, err = auth.Resolve(ctx, inv); err == nil {
				t.Fatal("accepted substituted release")
			}
		}
		t.Logf(
			"verified stored release position=%d limit=%d, refused run, postcondition, location, limit and target substitutions",
			source.Verified.Release.Position,
			check.Limit,
		)
	})
}

func testClientOrigin(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := productionFixture(t)
	_, msg := clientFixture(t, h, "legacy")
	msg.ClientPid = int32(os.Getpid())
	read := func(path string) string {
		data, err := os.ReadFile(path)
		stagingCheck(t, err)
		return strings.TrimSpace(string(data))
	}
	old := h.origin
	h.origin = old.Snapshot()
	h.origin.Machine.MachineId = read("/etc/machine-id")
	h.origin.Machine.Incarnation = "worker"
	h.origin.BootID = read("/proc/sys/kernel/random/boot_id")
	h.originHost.machine, h.originHost.boot = h.origin.Machine.MachineId, h.origin.BootID
	h.Origin.Binding, h.Origin.Status.Authority = h.origin, h.origin
	var policy servicePolicy
	_, err := protectedRecord(h.root, "policy.json", &policy)
	stagingCheck(t, err)
	for i := range policy.Sites {
		if policy.Sites[i].Endpoint.Host.Name == h.origin.Name {
			policy.Sites[i].Endpoint.Host = h.origin
		}
	}
	for i := range policy.Projects {
		policy.Projects[i].Origin = h.origin
	}
	for i := range policy.Paths {
		policy.Paths[i].Reach.Origin = h.origin.Machine
	}
	h.accepted.PolicySHA256 = h.publish(t, "policy.json", policy)
	h.publish(t, "release.json", h.accepted)
	stagingCheck(t, os.Mkdir(filepath.Join(h.State, "fleet"), 0700))
	who := new(publicationWho)
	mux := http.NewServeMux()
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  "synthetic",
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: "desk", Address: "127.0.0.2:7443"}},
			Handler: mux,
		},
	)
	stagingCheck(t, err)
	who.address = relay.Addr().String()
	h.state.Relay = relay
	h.connections.Clients, err = installedClients(h.state, nil)
	stagingCheck(t, err)
	ready := h.connections.Clients.Lifecycle.Ready
	var mu sync.Mutex
	var saved hostrelay.ClientRecord
	observer, err := hostrelay.NewClientObserver(hostrelay.ClientObserverEdges{
		Peer: func(_ context.Context, c net.Conn) (fleet.ClientProcess, string, string, error) {
			peer, _, config, e := hostrelay.ReadClientPeer(c, filepath.Dir(h.Config), hostrelay.MeasureMachine)
			return peer, msg.Project, config, e
		},
		Save: func(_ context.Context, r hostrelay.ClientRecord) error {
			mu.Lock()
			defer mu.Unlock()
			saved = r
			return nil
		},
		Inspect: func(context.Context, hostrelay.ClientAttempt) (hostrelay.ClientRecord, error) {
			mu.Lock()
			defer mu.Unlock()
			return saved, nil
		},
		Watch: func(context.Context, hostrelay.ClientAttempt, hostrelay.ClientHandoff) (<-chan hostrelay.ClientRecord, error) {
			return nil, fleet.ErrStaleRuling
		},
		Stop:        func(context.Context, hostrelay.ClientRecord) error { return fleet.ErrStaleRuling },
		Acknowledge: func(context.Context, hostrelay.ClientAttempt, string) error { return fleet.ErrStaleRuling },
	})
	stagingCheck(t, err)
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}}
	fwd := hostrelay.ForwardConfig{
		Address:     who.address,
		Secret:      "synthetic",
		Dial:        dialer.DialContext,
		Observer:    observer,
		ClientLocal: observer,
		After:       h.state.Clock.After,
	}
	observe, err := hostrelay.ObserveClients(&fwd, "desk", who)
	stagingCheck(t, err)
	ended := make(chan error, 3)
	go func() { ended <- relay.Serve(ctx) }()
	go func() { observe(ctx); ended <- nil }()
	n := 2
	defer func() {
		cancel()
		for range n {
			if e := <-ended; e != nil {
				t.Error(e)
			}
		}
	}()
	<-ready
	services, err := productionController(ctx, h.state, h.connections, h.executable)
	services = awaitControllerSettled(t, services)
	stagingCheck(t, err)
	cfg := enginehost.FleetCutoverConfig{StateDir: h.State, Getenv: h.Getenv}
	cfg.Controller.Broker = grants.Config{
		Store: h.Store,
		Host:  h.state.Controller,
		Clock: h.state.Clock,
		Hosts: map[string]grants.HostProcesses{"desk": new(custodyNode)},
	}
	boards := make(chan fleet.BoardPage)
	grant := make(chan fleet.Action)
	cfg.Controller.Driver.Rulings = &enginehost.FleetRulingConfig{
		Judge: func(call context.Context, page fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
			b := fleet.Batch{Snapshot: page.Snapshot}
			for _, reason := range page.Reasons {
				if !reason.Due.After(page.AsOf) {
					b.Ack = append(b.Ack, reason.ID)
				}
			}
			if len(page.Waiting) > 0 {
				select {
				case boards <- page:
				case <-call.Done():
					return fleet.Batch{}, call.Err()
				}
				select {
				case action := <-grant:
					b.Actions = append(b.Actions, action)
				case <-call.Done():
					return fleet.Batch{}, call.Err()
				}
			}
			return b, nil
		},
	}
	stagingCheck(t, services.Configure(ctx, &cfg))
	daemon := newSessionHost(slog.New(slog.DiscardHandler))
	daemon.controllerHosts = h.state.Hosts
	c, err := daemon.OpenFleetRuntime(ctx, cfg)
	stagingCheck(t, err)
	defer c.Close()
	defer cancel()
	mux.Handle(
		"/",
		enginehost.NewRelayHandler(enginehost.ServeConfig{Pools: daemon.shellPools(), CallerHost: h.state.Controller}),
	)
	path := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", path)
	stagingCheck(t, err)
	n++
	go func() { ended <- hostrelay.Forward(ctx, ln, fwd) }()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	defer tr.CloseIdleConnections()
	rpc := enginev1connect.NewPoolsClient(&http.Client{Transport: tr}, "http://local")
	stream, err := rpc.Acquire(ctx, connect.NewRequest(msg))
	stagingCheck(t, err)
	if !stream.Receive() || stream.Msg().GetQueued() == nil {
		t.Fatal("missing queue", stream.Err())
	}
	page := <-boards
	if len(page.Waiting) != 1 || len(page.Waiting[0].Eligible) == 0 {
		t.Fatal("no origin placement", page.Waiting)
	}
	item := page.Waiting[0]
	mu.Lock()
	before := saved.State
	mu.Unlock()
	if before != "" {
		t.Fatal("premature custody")
	}
	grant <- fleet.Action{Kind: fleet.Admit, Target: &item.Version, Placement: &item.Eligible[len(item.Eligible)-1].Placement, Reason: "grant authenticated client"}
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	id := stream.Msg().GetGranted().GetGrantId()
	mu.Lock()
	defer mu.Unlock()
	if id == "" || saved.State != hostrelay.ClientStarted || saved.Attempt.Use.Attempt.GrantID != id ||
		saved.Attempt.Lease.Process.Host != "desk" ||
		h.origin.Worker {
		t.Fatal("missing confirmed origin custody")
	}
	t.Logf(
		"kindless Acquire on %s worker=%v withheld then confirmed grant=%s",
		saved.Attempt.Lease.Process.Host,
		h.origin.Worker,
		id,
	)
}

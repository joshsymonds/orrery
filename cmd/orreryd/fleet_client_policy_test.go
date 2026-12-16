package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

func clientFixture(t *testing.T, home *productionHome, name string) (enginehost.FleetClientPorts, *v1.AcquireRequest) {
	t.Helper()
	ctx := t.Context()
	var policy servicePolicy
	if _, err := protectedRecord(home.root, "policy.json", &policy); err != nil {
		t.Fatal(err)
	}
	project := &policy.Projects[0]
	repo := project.Repository
	if name == "legacy" {
		fixture := policyFixture{repo: t.TempDir(), host: hostexec.NewLocal()}
		fixture.git(t, "init", "-q", "-b", "main")
		fixture.commit(t, "README", "unconfigured")
		repo = fixture.repo
	}
	if name == "missing-profile" {
		project.Rules[0].Profile = "removed"
	}
	if name != "remote" && name != "legacy" {
		policy.Paths[0].Reach.Destination = home.origin.Machine
		classes := strings.Replace(home.Files["classes.toml"], `hosts=["lab"]`, `hosts=["lab","desk"]`, 1)
		if err := os.WriteFile(filepath.Join(home.Config, "classes.toml"), []byte(classes), 0600); err != nil {
			t.Fatal(err)
		}
	}
	home.accepted.PolicySHA256 = home.publish(t, "policy.json", policy)
	home.publish(t, "release.json", home.accepted)
	msg := &v1.AcquireRequest{Project: repo, ClientPid: 17, Command: []string{"run-test"},
		Pools: []*v1.PoolDefinition{{Name: "kit", Host: "desk", Cap: 1, Members: []string{"part1", "part2"},
			Wake: []string{"never-run"}, Admit: []string{"never-run"}, Status: []string{"never-run"},
			WakeLimitSeconds: 1, AdmitLimitSeconds: 1, StatusLimitSeconds: 1}},
		Needs: []*v1.PoolNeed{{Pool: "kit", Count: 1}}}
	selector, err := hostrelay.SelectClient(msg, false)
	if err != nil {
		t.Fatal(err)
	}
	host := home.origin
	assertion := hostrelay.ClientAssertion{
		Connection: "connection",
		ID:         "one",
		Request:    selector,
		Peer: fleet.ClientProcess{
			Host:        host.Name,
			PID:         17,
			Start:       22,
			BootID:      host.BootID,
			MachineID:   host.Machine.MachineId,
			Incarnation: host.Machine.Incarnation,
		},
	}
	observe := func(context.Context, grants.ClientGrant) (grants.ClientObservation, error) {
		return grants.ClientObservation{}, fleet.ErrStaleRuling
	}
	home.connections.Clients = ClientConnections{
		Consume: func(context.Context) (hostrelay.ClientAssertion, error) { return assertion, nil },
		Current: func(_ context.Context, actual hostrelay.ClientAssertion) (string, string, error) {
			if actual != assertion {
				return "", "", fleet.ErrStaleRuling
			}
			return repo, filepath.Dir(home.Config), nil
		},
		Custody: grants.ClientCustody{
			Reclaim:   func(context.Context, fleet.ClientAdmission, grants.ClientGrant) error { return fleet.ErrStaleRuling },
			Stop:      observe,
			Terminal:  observe,
			Reconcile: observe,
		},
	}
	out, err := productionController(ctx, home.state, home.connections, home.executable)
	out = awaitControllerSettled(t, out)
	if err != nil {
		t.Fatal(err)
	}
	cfg := enginehost.FleetCutoverConfig{Getenv: home.Getenv, StateDir: home.State}
	cfg.Controller.Broker.Store = home.Store
	cfg.Controller.Broker.Clock = home.state.Clock
	if err = out.Configure(ctx, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Clients, msg
}

func TestFleetR9_ClientPolicy(t *testing.T) {
	for _, name := range []string{"authorized", "legacy", "substituted", "missing-profile", "stale", "controller", "remote", "no-producer"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			home := productionFixture(t)
			ports, msg := clientFixture(t, home, name)
			host := home.origin.Name
			if name == "controller" {
				host = home.state.Controller
			}

			admission, in, err := ports.Admit(ctx, host, msg, false)
			switch name {
			case "missing-profile", "controller":
				if err == nil {
					t.Fatal("unexpected admission")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			binding, err := in.ClientBinding(msg, "client", home.At)
			if err != nil {
				t.Fatal(err)
			}
			if name == "substituted" {
				altered := binding
				altered.Argv = []string{"different"}
				if _, readErr := ports.Authority.Bind(ctx, admission, altered); readErr == nil {
					t.Fatal("substituted command")
				}
				msg.Needs[0].Count++
				body, marshalErr := proto.Marshal(msg)
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				admission.Body = string(body)
				if _, readErr := ports.Authority.Bind(ctx, admission, binding); readErr == nil {
					t.Fatal("substituted need")
				}
				return
			}
			binder, err := ports.Authority.Bind(ctx, admission, binding)
			if err != nil {
				t.Fatal(err)
			}
			req, err := binder.Bind(ctx, binding)
			if err != nil {
				t.Fatal(err)
			}
			if name == "stale" {
				changed := admission
				changed.Connection = "reconnected"
				if _, readErr := ports.Authority.Inventory(ctx, changed, binding, home.At); readErr == nil {
					t.Fatal("reused admission after reconnect")
				}
				home.Origin.Revoked = true
				if binder.Revalidate(ctx, binding, req) == nil {
					t.Fatal("stale connection accepted")
				}
				return
			}
			version, err := ports.Authority.Inventory(ctx, admission, binding, home.At)
			if err != nil {
				t.Fatal(err)
			}
			if name == "remote" {
				if len(version.Routes) != 0 || len(version.Findings) == 0 {
					t.Fatal("remote route exposed or silent")
				}
				return
			}
			if len(version.Routes) != 1 {
				t.Fatalf("expected local route: %+v", version.Findings)
			}
			for _, candidate := range version.Routes {
				if !proto.Equal(candidate.Destination, binding.Origin) || len(candidate.DeviceIDs) != 0 {
					t.Fatal("wrong placement")
				}
			}
			if name == "legacy" && (!req.OriginOnly || req.Pins.Profile != "") {
				t.Fatal("legacy escaped origin")
			}
			if name == "authorized" &&
				(req.Pins.Profile != "test" || req.Pins.Declaration.GetCommit() != home.jobs["original"].Binding.Selection.InstalledCommit) {
				t.Fatal("missing installed pins")
			}
			if name == "no-producer" {
				if home.reads != 0 || home.proofs != 0 || home.Worker.Owners != 0 {
					t.Fatal("used managed producer")
				}
				if err = ports.Authority.BeforeUse(ctx, admission, binding, fleet.Use{}); err == nil {
					t.Fatal("uncommitted use")
				}
			}
		})
	}
}

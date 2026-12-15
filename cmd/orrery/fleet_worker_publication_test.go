package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"tailscale.com/client/tailscale/apitype"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

type workerPublicationWho struct{ remoteWho }

func (w *workerPublicationWho) WhoIs(ctx context.Context, address string) (*apitype.WhoIsResponse, error) {
	resp, err := w.remoteWho.WhoIs(ctx, address)
	if err == nil && resp.Node.Name == "lab.invalid" {
		resp.Node.Name = "127.0.0.2"
	}
	return resp, err
}

func TestFleetR9_WorkerPublication(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &remoteJournal{Home: inventorytest.New(t)}
	external := t.TempDir()
	remoteOK(t, os.Chmod(external, 0700))
	exe, runtime := remoteRuntime(t, external)
	accepted, err := fi.ReleaseOutput(ctx, filepath.Dir(filepath.Dir(exe)), runtime.Commit)
	remoteOK(t, err)
	root := filepath.Join(s.Home.State, "fleet-worker")
	id := fi.DeploymentID{
		Commit:           runtime.Commit,
		DescriptorSHA256: accepted.DescriptorSHA256,
		Generation:       "first",
		PolicySHA256:     remoteHash("protected service policy"),
	}
	who := new(workerPublicationWho)
	const secret = "synthetic-fleet-secret"
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  secret,
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: "127.0.0.2", Address: "127.0.0.2:7443"}},
			Handler: http.NotFoundHandler(),
		},
	)
	remoteOK(t, err)
	who.addr = relay.Addr().String()
	local := hostrelay.InstallLocal{
		Worker:     hostrelay.InstallEndpoint{Name: "127.0.0.2", Address: "127.0.0.2:7443", Principal: "owner"},
		Controller: hostrelay.InstallEndpoint{Name: "desk", Address: who.addr, Principal: "journal"},
	}
	control := s.Origin.Binding.Snapshot()
	control.Controller = true
	journal := fi.ServiceIdentity{Principal: "journal", Revision: "first", Protocol: fi.FixedJournal}
	controllerRelease := accepted
	local.Observe = func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		return control, journal, controllerRelease, nil
	}
	policy := fi.PolicyDeployment{
		Projects: []fi.Project{
			{Repository: "/private/unrelated", Rules: []fi.Rule{{Limits: fi.Limits{Code: []string{"secret-path"}}}}},
		},
		Catalog: s.Installed.Catalog,
	}
	work, caps, err := policy.Pins()
	remoteOK(t, err)
	current := func(_ context.Context, b fi.FixedBinding) (fi.DeploymentCommitment, error) {
		return fi.DeploymentCommitment{
			Protocol:     fi.DeploymentProtocol,
			Deployment:   id,
			Destination:  b.Worker.Machine,
			WorkPolicy:   work,
			Capabilities: caps,
		}, nil
	}
	complete := func(_ context.Context, _ fi.FixedBinding, c hostrelay.InstallCommit, a hostrelay.InstallAck) error {
		if a.Challenge != c.Measurement.Challenge || a.Challenge.Deployment != id {
			return errWorkerRecord
		}
		return nil
	}
	remoteOK(
		t,
		relay.RegisterInstallation(
			ctx,
			hostrelay.InstallController{InstallLocal: local, Current: current, Complete: complete},
		),
	)
	stopped := make(chan error, 1)
	go func() { stopped <- relay.Serve(ctx) }()
	t.Cleanup(func() { cancel(); remoteOK(t, <-stopped) })
	secretFile := filepath.Join(s.Home.State, "secret")
	remoteOK(t, os.WriteFile(secretFile, []byte(secret), 0600))
	host := workerHost{
		who: who, clock: s, getenv: s.Getenv,
		command:    s.command,
		executable: func() (string, error) { return exe, nil },
		release:    func(context.Context) (fi.RuntimeRelease, error) { return accepted, nil },
	}
	publications, eligible, refused := 0, 0, 0
	start := func() *fixedServices {
		cfg := nodeConfig{controller: "desk", relay: who.addr, secretFile: secretFile, worker: host}
		initializeWorker(ctx, &cfg, local.Worker.Name, s.Home.State, slog.New(slog.DiscardHandler))
		return cfg.fixed
	}
	var measuredRelease fi.RuntimeRelease
	for range 2 {
		fixed := start()
		if fixed == nil {
			t.Fatal("worker startup unavailable")
		}
		peer := fixed.peer
		actual, readErr := fi.Published(root, "fixed.json")
		remoteOK(t, readErr)
		data, readErr := os.ReadFile(filepath.Join(root, "fixed.json"))
		remoteOK(t, readErr)
		var record workerRecord
		remoteOK(t, readWorkerRecord(root, "fixed.json", &record))
		remoteOK(t, readWorkerRecord(root, "release.json", &measuredRelease))
		if measuredRelease != accepted || actual != id || bytes.Contains(data, []byte("unrelated")) ||
			bytes.Contains(data, []byte("secret-path")) ||
			!record.MatchesCommitment(
				actual,
			) || record.Local.Limits.Outputs.Return != fleet.DeliveryDeny || record.Local.Limits.Outputs.Dump != fleet.DeliveryDeny || len(record.Deployment.RenderNodes) != 0 {
			t.Fatal("worker commitment or disclosure")
		}
		publications++
		if _, ok := fixed.local.Probe.Peer(); !ok {
			t.Fatal("missing worker")
		}
		eligible++
		originalRelease := accepted
		accepted.Output = external
		if _, readErr = peer.Current(ctx); readErr == nil {
			t.Fatal("changed profile accepted by live reader")
		}
		refused++
		accepted = originalRelease
		remoteOK(t, os.WriteFile(filepath.Join(root, "generation.json"), []byte("pending\n"), 0600))
		if _, readErr = peer.Current(ctx); readErr == nil {
			t.Fatal("interrupted generation accepted")
		}
		refused++
	}
	refuse := func() {
		if start() != nil {
			t.Fatal("accepted substituted worker")
		}
		refused++
	}
	who.changed.Store(true)
	refuse()
	who.changed.Store(false)
	exe = filepath.Join(t.TempDir(), "bin/orrery")
	refuse()
	exe = filepath.Join(accepted.Output, "bin/orrery")
	host.release = func(context.Context) (fi.RuntimeRelease, error) { return fi.RuntimeRelease{}, fi.ErrApprovalAbsent }
	refuse()
	for name, want := range s.Files {
		data, readErr := os.ReadFile(filepath.Join(s.Config, name))
		remoteOK(t, readErr)
		if string(data) != want {
			t.Fatal("settings changed")
		}
	}
	t.Logf(
		"empty authenticated installation and restart publications=%d eligible=%d refusals=%d (authentication, changed profile, interrupted generation, running substitution, missing authority) unchanged settings, no unrelated controller records, accepted descriptor=%s worker descriptor=%s protected=%s work=%s catalog=%s",
		publications,
		eligible,
		refused,
		accepted.DescriptorSHA256,
		measuredRelease.DescriptorSHA256,
		id.PolicySHA256,
		work.Sha256,
		caps.Sha256,
	)
}

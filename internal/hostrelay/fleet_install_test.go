package hostrelay

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"tailscale.com/client/tailscale/apitype"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

type installIdentity struct {
	fixedObservations
	other atomic.Bool
}

func (i *installIdentity) WhoIs(ctx context.Context, address string) (*apitype.WhoIsResponse, error) {
	resp, err := i.fixedObservations.WhoIs(ctx, address)
	if err == nil && i.other.Load() && address == i.address {
		resp.UserProfile.LoginName = "other"
	}
	return resp, err
}

type installFixture struct {
	identity                   installIdentity
	cfg                        ForwardConfig
	worker                     InstallWorker
	binding                    fi.FixedBinding
	release                    fi.RuntimeRelease
	deployment                 fi.DeploymentID
	published, completed, work atomic.Int32
	rotate, interrupt          atomic.Bool
	reads                      atomic.Int32
	receipt                    []byte
	previous                   atomic.Pointer[InstallAck]
}

func (f *installFixture) current(_ context.Context, b fi.FixedBinding) (fi.DeploymentCommitment, error) {
	if !f.binding.Matches(b) {
		return fi.DeploymentCommitment{}, errFixed
	}
	id := f.deployment
	if f.rotate.Load() && f.reads.Add(1) > 1 {
		id.Generation = "rotated"
	}
	digest := strings.Repeat("a", 64)
	return fi.DeploymentCommitment{Protocol: fi.DeploymentProtocol, Deployment: id, Destination: b.Worker.Machine,
		WorkPolicy:   &fv.FleetComponent{Version: "work-policy-v1", Sha256: digest},
		Capabilities: &fv.FleetComponent{Version: "capabilities-v1", Sha256: digest}}, nil
}

func (f *installFixture) complete(_ context.Context, b fi.FixedBinding, c InstallCommit, ack InstallAck) error {
	prev := f.previous.Swap(&ack)
	if !f.binding.Matches(b) || ack.Challenge != c.Measurement.Challenge || ack.Challenge.Deployment != f.deployment ||
		len(ack.TranscriptSHA256) != 64 || ack.Challenge.WorkerNonce == "" || ack.Challenge.ControllerNonce == "" ||
		(prev != nil && (prev.Challenge.WorkerNonce == ack.Challenge.WorkerNonce ||
			prev.Challenge.ControllerNonce == ack.Challenge.ControllerNonce)) {
		return errFixed
	}
	f.completed.Add(1)
	return nil
}

func (f *installFixture) publish(_ context.Context, b fi.FixedBinding, c InstallCommit) error {
	if !f.binding.Matches(b) || c.Journal != b.Journal || c.Measurement.Owner != b.Owner ||
		c.Commitment.Deployment != f.deployment || len(c.Measurement.MeasurementSHA256) != 64 {
		return errFixed
	}
	f.published.Add(1)
	return nil
}

func newInstallation(t *testing.T) *installFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	f := &installFixture{}
	f.release = fi.RuntimeRelease{
		Output:           "/private/output",
		Commit:           strings.Repeat("b", 40),
		DescriptorSHA256: strings.Repeat("c", 64),
	}
	f.deployment = fi.DeploymentID{Commit: f.release.Commit, DescriptorSHA256: f.release.DescriptorSHA256,
		PolicySHA256: strings.Repeat("d", 64), Generation: "first"}
	f.binding = fi.FixedBinding{Worker: fixedAuthority("a"), Controller: fixedAuthority("central"),
		Owner:   fi.ServiceIdentity{Principal: "worker", Protocol: fi.FixedOwner, Revision: "1"},
		Journal: fi.ServiceIdentity{Principal: "controller", Protocol: fi.FixedJournal, Revision: "2"}}
	f.binding.Worker.DeviceIDs = []string{"gpu"}
	relay, err := Listen(
		ctx,
		Config{Address: "127.0.0.1:0", Hosts: testAgents(), WhoIs: &f.identity, Secret: testSecret,
			Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { f.work.Add(1) })},
	)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	f.identity.address = relay.Addr().String()
	f.cfg = ForwardConfig{Address: f.identity.address, Secret: testSecret}
	local := InstallLocal{Worker: InstallEndpoint{"a", testAgents()[0].Address, "worker"},
		Controller: InstallEndpoint{"central", f.cfg.Address, "controller"}}
	local.Observe = func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		return f.binding.Worker, f.binding.Owner, f.release, nil
	}
	f.worker = InstallWorker{InstallLocal: local, Publish: f.publish}
	local.Observe = func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		return f.binding.Controller, f.binding.Journal, f.release, nil
	}
	stopped := make(chan error, 1)
	go func() { stopped <- relay.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-stopped; serveErr != nil {
			t.Error(serveErr)
		}
	})
	err = relay.RegisterInstallation(ctx, InstallController{InstallLocal: local, Current: f.current,
		Complete: f.complete})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *installFixture) try(t *testing.T, success bool) {
	t.Helper()
	err := InstallFixed(t.Context(), f.cfg, &f.identity, f.worker)
	if (err == nil) != success {
		t.Fatalf("want success=%v, got %v", success, err)
	}
}

type receiptConn struct {
	net.Conn
	fixture *installFixture
}

func (c receiptConn) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte("TranscriptSHA256")) {
		if c.fixture.receipt != nil {
			data = c.fixture.receipt
		} else {
			c.fixture.receipt = bytes.Clone(data)
		}
	}
	return c.Conn.Write(data)
}

func (f *installFixture) replay(t *testing.T) {
	t.Helper()
	f.cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, errFixed
		}
		return receiptConn{conn, f}, nil
	}
	f.try(t, true)
	if len(f.receipt) == 0 {
		t.Fatal("missing captured acknowledgement")
	}
	f.try(t, false)
}

func (f *installFixture) forwarding(t *testing.T) {
	t.Helper()
	cfg := f.cfg
	cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		f.work.Add(1)
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, errFixed
		}
		return conn, nil
	}
	sock := startForwardWith(t, cfg)
	req, err := http.NewRequestWithContext(
		t.Context(),
		fixedMethod,
		"http://localhost"+fixedPath+"?"+installPurpose,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Upgrade", "orrery-owner")
	req.Header.Set("Connection", "Upgrade")
	resp, err := unixClient(t, sock).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = resp.Body.Close(); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("forward %d %v", resp.StatusCode, err)
	}
}

func TestFleetR9_InitialBinding(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		published, completed int32
	}{
		{"empty-state", 1, 1}, {"reconnect", 2, 2}, {"changed-peer", 1, 1}, {"wrong-login", 0, 0}, {"tagged", 0, 0},
		{"wrong-secret", 0, 0}, {"replay", 2, 1}, {"incompatible", 0, 0}, {"forwarding", 0, 0}, {"no-work", 1, 1},
		{"interrupted", 0, 0}, {"rotation", 0, 0}, {"changed-equipment", 0, 0}, {"wrong-socket", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstallation(t)
			f.exercise(t, tc.name)
			if f.completed.Load() != tc.completed || f.published.Load() != tc.published || f.work.Load() != 0 {
				t.Fatalf("published=%d handoffs=%d work=%d", f.published.Load(), f.completed.Load(), f.work.Load())
			}
			t.Logf("checked verified handoffs=%d pre-binding work=%d", f.completed.Load(), f.work.Load())
		})
	}
}

func (f *installFixture) exercise(t *testing.T, name string) {
	t.Helper()
	switch name {
	case "empty-state":
		f.try(t, true)
		return
	case "reconnect":
		f.try(t, true)
		f.try(t, true)
		return
	case "changed-peer":
		f.try(t, true)
		f.identity.changed.Store(true)
	case "wrong-login":
		f.identity.other.Store(true)
	case "tagged":
		f.identity.tagged.Store(true)
	case "wrong-secret":
		f.cfg.Secret = "different"
	case "incompatible":
		f.worker.Observe = func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
			svc := f.binding.Owner
			svc.Protocol = "owner/old"
			return f.binding.Worker, svc, f.release, nil
		}
	case "rotation":
		f.rotate.Store(true)
	case "replay":
		f.replay(t)
		return
	case "forwarding":
		f.forwarding(t)
		return
	case "no-work":
		f.try(t, true)
		open := OpenController(f.cfg, &f.identity, f.identity.pin(f.binding))
		if _, err := open(t.Context(), f.binding.Journal); err == nil {
			t.Fatal("opened unpublished service")
		}
		return
	case "wrong-socket":
		f.cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if err != nil {
				return nil, errFixed
			}
			return differentSocket{conn, true}, nil
		}
	case "changed-equipment":
		f.worker.Observe = func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
			host := f.binding.Worker.Snapshot()
			if f.reads.Add(1) > 1 {
				host.DeviceIDs = nil
			}
			return host, f.binding.Owner, f.release, nil
		}
	case "interrupted":
		f.cancelExchange(t)
		return
	}
	f.try(t, false)
}

func (f *installFixture) cancelExchange(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observe := f.worker.Observe
	f.worker.Observe = func(ctx context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		if f.interrupt.Swap(true) {
			cancel()
		}
		return observe(ctx)
	}
	if err := InstallFixed(ctx, f.cfg, &f.identity, f.worker); err == nil || ctx.Err() == nil {
		t.Fatal("missing cancellation")
	}
}

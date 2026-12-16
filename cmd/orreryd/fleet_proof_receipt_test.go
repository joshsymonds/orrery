package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

type viewWho struct{ address string }

func (w *viewWho) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	n := &tailcfg.Node{Name: "vermissian.test.ts.net", StableID: "worker"}
	if addr == w.address || w.address == "" {
		n = &tailcfg.Node{Name: "127.0.0.1", StableID: "controller"}
	}
	return &apitype.WhoIsResponse{Node: n, UserProfile: &tailcfg.UserProfile{LoginName: "owner@example.test"}}, nil
}

type viewRegistration struct {
	context.Context
	once  sync.Once
	ready chan struct{}
}

func (r *viewRegistration) Done() <-chan struct{} {
	r.once.Do(func() { close(r.ready) })
	return r.Context.Done()
}

func viewRelay(t *testing.T, svc hostrelay.WorkerService) (*hostrelay.Relay, hostrelay.FixedPeer, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	who := new(viewWho)
	const secret = "invented-service-secret"
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: "vermissian", Address: "vermissian.test.ts.net:7443"}},
			WhoIs:   who,
			Secret:  secret,
			Handler: http.NotFoundHandler(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	who.address = relay.Addr().String()
	authority := func(name string, worker bool) fleet.Authority {
		return fleet.Authority{
			Name:       name,
			Worker:     worker,
			Controller: !worker,
			BootID:     "boot",
			Mapping:    "mapping",
			Machine:    &fv.FleetMachine{MachineId: name, Incarnation: "fixed"},
		}
	}
	b := fleetinstall.FixedBinding{
		Worker:     authority("vermissian", true),
		Controller: authority("central", false),
		Owner:      fleetinstall.ServiceIdentity{Principal: "worker", Protocol: fleetinstall.FixedOwner, Revision: "1"},
		Journal: fleetinstall.ServiceIdentity{
			Principal: "controller",
			Protocol:  fleetinstall.FixedJournal,
			Revision:  "2",
		},
	}
	pin := hostrelay.FixedPeer{
		Binding: b,
		Current: func(context.Context) (fleetinstall.FixedBinding, error) { return b, nil },
	}
	reg := &viewRegistration{Context: ctx, ready: make(chan struct{})}
	stopped := make(chan error, 2)
	go func() { stopped <- relay.Serve(ctx) }()
	go func() {
		stopped <- relay.ServeExchanges(pin)(reg, b.Owner, func(context.Context, fleettransport.EvidenceStream) error { return fleetproof.ErrUnavailable })
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if stopErr := <-stopped; stopErr != nil {
				t.Error(stopErr)
			}
		}
	})
	select {
	case <-reg.ready:
	case err = <-stopped:
		stopped <- err
		t.Fatal(err)
	}
	open := svc.Open(hostrelay.ForwardConfig{Address: who.address, Secret: secret}, who, pin)
	return relay, pin, func() {
		if _, openErr := open(ctx, b.Journal); openErr != nil {
			t.Fatal(openErr)
		}
	}
}

type viewDeployment struct{ pins *v1.ProofTuple }

func (d *viewDeployment) Current(context.Context, *v1.FleetScenarioRef) (*v1.ProofTuple, error) {
	return proto.CloneOf(d.pins), nil
}

func viewHome(t *testing.T, xdg bool) string {
	t.Helper()
	home := t.TempDir()
	path, err := store.Path(func(key string) string {
		if xdg && key == "XDG_STATE_HOME" {
			return filepath.Join(home, "state")
		}
		if key == "HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.Dir(path), "fleet-proof")
}

func TestFleetR12_ProofReceiptView(t *testing.T) {
	isolateTempRoot(t)
	ctx := t.Context()
	writer := fleetproof.ReceiptWriter{
		StateDir: viewHome(t, false),
		AliasKey: sha256.Sum256([]byte("private alias key")),
	}
	local := fleetproof.ReceiptReader{StateDir: viewHome(t, true)}
	var denied atomic.Bool
	relay, pin, open := viewRelay(
		t,
		hostrelay.WorkerService{Receipts: func(b fleetinstall.FixedBinding) *fleetproof.ReceiptReceiver {
			if denied.Load() || b.Owner.Principal != "worker" {
				return nil
			}
			return &fleetproof.ReceiptReceiver{StateDir: local.StateDir}
		}},
	)
	x := prooftest.FourSlots(t)
	x.Provenance = v1.ProofProvenance_PROOF_PROVENANCE_LIVE
	for _, o := range x.Observations {
		o.Provenance = x.Provenance
	}
	const private = "/private/repository/customer"
	x.Exercised.Profiles[0].ProjectId = private
	d := &viewDeployment{proto.CloneOf(x.Exercised)}
	client := relay.Worker(pin)
	state := ControllerState{Relay: relay}
	state.StateDir = filepath.Dir(writer.StateDir)
	state.Getenv = func(k string) string {
		if k == "XDG_STATE_HOME" {
			return filepath.Dir(state.StateDir)
		}
		return ""
	}
	services := InstalledServices{Fixed: map[string]FixedService{"vermissian": {Peer: pin}}}
	root := filepath.Join(state.StateDir, "fleet-authority")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "verification-host.json"), []byte(`"vermissian"`), 0600); err != nil {
		t.Fatal(err)
	}
	restart := func() *receiptPublisher {
		ports := ProofServicePorts{
			Deployment: d,
			AliasKey:   writer.AliasKey,
			Plans:      []enginehost.ProofPlan{{Scenario: fleetproof.Scenario{Ref: x.Scenario}}},
		}
		if err := bindReceiptView(&ports, state, services); err != nil {
			t.Fatal(err)
		}
		publisher, ok := ports.Deployment.(*receiptPublisher)
		if !ok {
			t.Fatal("missing controller publication adapter")
		}
		return publisher
	}
	publisher := restart()
	connected := make(chan error, 1)
	connectView := func(active *receiptPublisher) {
		client.OnReceiptConnect(func(c context.Context) error {
			err := active.recoverView(c)
			connected <- err
			return err
		})
		open()
		if err := <-connected; err != nil {
			t.Fatal(err)
		}
	}
	connectView(publisher)
	if _, err := local.Latest(ctx); !errors.Is(err, fleetproof.ErrAbsent) {
		t.Fatal("absence", err)
	}
	t.Log("absence before first seal, authenticated two-home transfer")
	sealed, err := publisher.Seal(ctx, x)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want fleetproof.Receipt) {
		t.Helper()
		got, readErr := local.Latest(ctx)
		if readErr != nil || !proto.Equal(got.Ref, want.Ref) || !bytes.Equal(got.Bytes, want.Bytes) ||
			fmt.Sprintf("%x", sha256.Sum256(got.Bytes)) != want.Ref.Sha256 ||
			bytes.Contains(got.Bytes, []byte(private)) ||
			bytes.Contains(got.Bytes, writer.AliasKey[:]) {
			t.Fatal("redacted latest", readErr)
		}
		t.Logf("controller and local read-only receipt ID=%s sha256=%s", got.Ref.ReceiptId, got.Ref.Sha256)
	}
	check(sealed)
	checkViewPages(t, writer.StateDir, sealed)
	mounts, err := fleettransport.ReceiptMounts(ctx, local.StateDir)
	if err != nil ||
		!strings.Contains(strings.Join(mounts, " "), "/verification/orrery/fleet-proof/fleet-receipts/latest") {
		t.Fatal(mounts, err)
	}
	for _, arg := range mounts {
		if arg == "--bind" || strings.Contains(arg, ".db") || strings.Contains(arg, ".sock") ||
			strings.Contains(arg, writer.StateDir) ||
			arg == local.StateDir {
			t.Fatal("unsafe mount", arg)
		}
	}
	t.Log("redaction and isolated read-only mount list checked")
	denied.Store(true)
	if err = client.Invalidate(ctx, 10, x.Scenario); err == nil {
		t.Fatal("denied service")
	}
	denied.Store(false)
	g, err := writer.Retire(ctx, x.Scenario, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = local.Current(ctx, x.Scenario); err == nil {
		t.Fatal("invalidation retained deployed pins")
	}
	if _, err = (fleetproof.ReceiptReader{StateDir: writer.StateDir}).Current(ctx, x.Scenario); err == nil {
		t.Fatal("controller retained deployed pins")
	}
	if _, err = local.Latest(ctx); err == nil || errors.Is(err, fleetproof.ErrAbsent) {
		t.Fatal("pending view accepted")
	}
	if client.Invalidate(ctx, g-1, x.Scenario) == nil || client.Publish(ctx, g, 2, sealed) == nil {
		t.Fatal("stale or reordered publication")
	}
	bad := fleetproof.Receipt{Ref: proto.CloneOf(sealed.Ref), Bytes: sealed.Bytes}
	bad.Ref.Sha256 = prooftest.Digest("substitution")
	if client.Publish(ctx, g, 1, bad) == nil {
		t.Fatal("substitution")
	}
	t.Log("denied access, incomplete, stale, reordered and substituted publications refused")
	publisher = restart()
	d.pins.ScenarioSha256 = prooftest.Digest("rotated")
	connectView(publisher)
	current, err := local.Current(ctx, x.Scenario)
	projected, projectErr := writer.RedactTuple(d.pins)
	if err != nil || projectErr != nil || !proto.Equal(current, projected) ||
		current.ScenarioSha256 == x.Exercised.ScenarioSha256 {
		t.Fatal("independent rotation", err)
	}
	check(sealed)
	if err = fleetproof.ReceiptReceiver(local).Disconnect(ctx, g); err != nil {
		t.Fatal(err)
	}
	check(sealed)
	if err = fleetproof.ReceiptReceiver(local).Disconnect(ctx, g+1); err != nil {
		t.Fatal(err)
	}
	if _, err = local.Current(ctx, x.Scenario); err == nil {
		t.Fatal("disconnected view remained current")
	}
	connectView(publisher)
	if pins, currentErr := publisher.Current(ctx, x.Scenario); currentErr != nil || !proto.Equal(pins, d.pins) {
		t.Fatal("reconnected deployment", currentErr)
	}
	x.Exercised = d.pins
	x.ExerciseId = "second"
	x.ReceiptId = "second"
	next, err := publisher.Seal(ctx, x)
	if err != nil {
		t.Fatal(err)
	}
	check(next)
	old, err := local.ByID(ctx, sealed.Ref.ReceiptId)
	if err != nil || !bytes.Equal(old.Bytes, sealed.Bytes) {
		t.Fatal("historical lookup", err)
	}
	t.Log("rotation, reconnect and restart from durable state retained historical ID and exact bytes")
	path := filepath.Join(local.StateDir, "fleet-receipts", "second.pb")
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = local.Latest(ctx); err == nil {
		t.Fatal("unsafe permissions")
	}
	if err = os.WriteFile(path, sealed.Bytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err = local.Latest(ctx); err == nil || errors.Is(err, fleetproof.ErrAbsent) {
		t.Fatal("tamper fallback")
	}
	t.Log("unsafe permissions and tamper refused without fallback")
	// Withdraw through the authenticated connection before tearing down the two homes.
	if _, err = writer.Retire(ctx, x.Scenario, client); err != nil {
		t.Fatal(err)
	}
}

func checkViewPages(t *testing.T, dir string, sealed fleetproof.Receipt) {
	t.Helper()
	svc := enginehost.FleetReceiptService{Reader: fleetproof.ReceiptReader{StateDir: dir}}
	req := &v1.GetFleetReceiptRequest{ReceiptId: sealed.Ref.ReceiptId}
	if _, err := svc.GetFleetReceipt(
		t.Context(),
		connect.NewRequest(req),
	); connect.CodeOf(
		err,
	) != connect.CodePermissionDenied {
		t.Fatal("unprivileged page read", err)
	}
	svc.Authorize = func(_ context.Context, id string) bool { return id == sealed.Ref.ReceiptId }
	var data []byte
	for {
		response, err := svc.GetFleetReceipt(t.Context(), connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		page := response.Msg
		if !proto.Equal(page.Receipt, sealed.Ref) || page.OffsetBytes != uint64(len(data)) || len(page.Page) == 0 {
			t.Fatal("page identity")
		}
		data = append(data, page.Page...)
		if page.NextOffsetBytes == nil {
			break
		}
		req.OffsetBytes = page.GetNextOffsetBytes()
	}
	if !bytes.Equal(data, sealed.Bytes) || fmt.Sprintf("%x", sha256.Sum256(data)) != sealed.Ref.Sha256 {
		t.Fatal("page digest")
	}
	t.Logf("authorized receipt pages ID=%s sha256=%s", sealed.Ref.ReceiptId, sealed.Ref.Sha256)
}

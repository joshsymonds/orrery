package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// retireWait bounds the wait for a session's teardown to retire its pins. The
// wait ends at the first refused read, so it is not a sleep for a fixed time.
const retireWait = 10 * time.Second

// retirementSession starts one worker session on a fresh relay. The session
// ends when end is called, not when the test ends, so a test can end it while
// its state directory still exists. The relay is shut down at test cleanup.
func retirementSession(t *testing.T, service hostrelay.WorkerService) (hostrelay.WorkerClient, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	who := new(viewWho)
	const secret = "retirement-service-secret"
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
	proofCheck(t, err)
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
	done := make(chan error, 2)
	go func() { done <- relay.Serve(ctx) }()
	go func() {
		done <- relay.ServeExchanges(pin)(reg, b.Owner, func(context.Context, fleettransport.EvidenceStream) error { return fleetproof.ErrUnavailable })
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if stopErr := <-done; stopErr != nil {
				t.Error(stopErr)
			}
		}
	})
	select {
	case <-reg.ready:
	case err = <-done:
		// The cleanup waits for both completions, so the one received here goes back.
		done <- err
		t.Fatal(err)
	}
	sessionCtx, end := context.WithCancel(ctx)
	t.Cleanup(end)
	link, err := service.Open(
		hostrelay.ForwardConfig{Address: who.address, Secret: secret},
		who,
		pin,
	)(
		sessionCtx,
		b.Journal,
	)
	proofCheck(t, err)
	if _, live := link.Peer(); !live {
		t.Fatal("worker session not live after open")
	}
	return relay.Worker(pin), end
}

// awaitLivePinsRetired waits until a session's teardown has retired the pins it
// published. Retirement clears the pins and then removes each published
// projection, and nothing joins that teardown, so the removed projections are
// the observable effect. A state with no published projection needs no wait.
func awaitLivePinsRetired(stateDir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), retireWait)
	defer cancel()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		published, err := publishedProjections(stateDir)
		if err != nil {
			return err
		}
		if len(published) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("verification pins still published after session end %v: %w", published, ctx.Err())
		case <-ticker.C:
		}
	}
}

// publishedProjections lists the projections in stateDir that match the
// published pattern. An absent directory holds none. Any other listing failure
// is returned, so the wait never reads a failed listing as a retired state.
func publishedProjections(stateDir string) ([]string, error) {
	entries, err := os.ReadDir(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list published projections: %w", err)
	}
	var published []string
	for _, e := range entries {
		ok, matchErr := filepath.Match("deployed-*.pb", e.Name())
		if matchErr != nil {
			return nil, fmt.Errorf("match published projection pattern: %w", matchErr)
		}
		if ok {
			published = append(published, filepath.Join(stateDir, e.Name()))
		}
	}
	return published, nil
}

// Live pins are served while the session is up. After the session ends, with
// the state still present, the pins are refused and the immutable receipt stays.
func TestFleetR12_SessionEndRetiresLivePins(t *testing.T) {
	isolateTempRoot(t)
	ctx := t.Context()
	writer := fleetproof.ReceiptWriter{
		StateDir: viewHome(t, false),
		AliasKey: sha256.Sum256([]byte("retirement alias key")),
	}
	local := fleetproof.ReceiptReader{StateDir: viewHome(t, true)}
	client, end := retirementSession(
		t,
		hostrelay.WorkerService{Receipts: func(fleetinstall.FixedBinding) *fleetproof.ReceiptReceiver {
			return &fleetproof.ReceiptReceiver{StateDir: local.StateDir}
		}},
	)
	x := prooftest.FourSlots(t)
	x.Provenance = v1.ProofProvenance_PROOF_PROVENANCE_LIVE
	for _, o := range x.Observations {
		o.Provenance = x.Provenance
	}
	current := &viewDeployment{proto.CloneOf(x.Exercised)}
	generation, err := writer.Retire(ctx, x.Scenario, client)
	if err != nil {
		t.Fatal("retire", err)
	}
	sealed, err := writer.Seal(ctx, x)
	if err != nil {
		t.Fatal("seal", err)
	}
	if err = writer.Deliver(ctx, generation, x.Scenario, current, client); err != nil {
		t.Fatal("deliver", err)
	}
	live, err := local.Latest(ctx)
	if err != nil || !proto.Equal(live.Ref, sealed.Ref) {
		t.Fatal("live publication not served before session end", err)
	}
	if _, err = local.Current(ctx, x.Scenario); err != nil {
		t.Fatal("live pins not served before session end", err)
	}
	end()
	if err = awaitLivePinsRetired(local.StateDir); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(local.StateDir); err != nil {
		t.Fatal("state removed before the stale-pin check", err)
	}
	if _, err = local.Current(ctx, x.Scenario); err == nil {
		t.Fatal("stale pins served after session end")
	}
	if _, err = local.Latest(ctx); err == nil || errors.Is(err, fleetproof.ErrAbsent) {
		t.Fatal("stale latest served after session end", err)
	}
	if _, err = local.ByID(ctx, sealed.Ref.ReceiptId); err != nil {
		t.Fatal("immutable receipt lost with its pins", err)
	}
}
